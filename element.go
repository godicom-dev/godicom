package godicom

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"strings"
)

// Element holds a single DICOM data element.
type Element struct {
	Tag               Tag
	VR                VR
	Value             any
	RawValue          []byte // original value bytes from read; written verbatim when set
	ValueTell         int64  // value offset in source; used for deferred reads
	ValueLength       uint32 // byte length when deferred
	Deferred          bool   // value not yet loaded from source
	IsImplicitVR      bool   // encoding at read time; for deferred load
	IsLittleEndian    bool
	readCharsets      []string // charset active when element was read (deferred decode)
	FileTell          int64
	IsUndefinedLength bool
	PrivateCreator    string
}

func NewElement(tag Tag, vr VR, value any) *Element {
	return &Element{
		Tag:   tag,
		VR:    vr,
		Value: value,
	}
}

func (e *Element) String() string {
	name := e.Name()
	val := e.DisplayValue()
	return fmt.Sprintf("%s %-35s %s: %s", e.Tag, name, e.VR, val)
}

// DisplayValue renders the value the way the dump prints it: one line,
// truncated, with a sequence counted rather than expanded and a multi-valued
// element shown as its values. It is for display only; the value a caller
// reads comes from GetString, Get, or the typed getters.
func (e *Element) DisplayValue() string {
	if e.Value == nil {
		return ""
	}
	switch v := e.Value.(type) {
	case UID:
		return v.Name()
	case *Sequence:
		return fmt.Sprintf("Sequence of %d items", v.Len())
	case []byte:
		if len(v) > 16 {
			return fmt.Sprintf("Array of %d bytes", len(v))
		}
		return fmt.Sprintf("%v", v)
	case string:
		if e.VR == VRUI {
			return UID(v).Name()
		}
		return truncateDisplay(v)
	case PersonName:
		return truncateDisplay(v.String())
	}
	// A MultiValue[T] and a plain slice land here together, so the two read the
	// same way. Only MultiValue[any] was answered explicitly before; every typed
	// container fell through to fmt, which prints a pointer to a struct -- a
	// three-valued US came out as "&{[256 0 16]}" in every dump that showed it.
	if items, ok := valueItems(e.Value); ok {
		return displayValues(items)
	}
	return truncateDisplay(fmt.Sprintf("%v", e.Value))
}

func displayValues(items []any) string {
	if len(items) > 16 {
		return fmt.Sprintf("Array of %d elements", len(items))
	}
	parts := make([]string, len(items))
	for i, item := range items {
		if pn, ok := item.(PersonName); ok {
			parts[i] = pn.String()
			continue
		}
		parts[i] = truncateDisplay(fmt.Sprintf("%v", item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func truncateDisplay(s string) string {
	if len(s) > 64 {
		return s[:61] + "..."
	}
	return s
}

func (e *Element) Name() string {
	if e.Tag.IsPrivate() {
		if e.PrivateCreator != "" {
			if name, ok := privateDictLookup(e.Tag, e.PrivateCreator); ok {
				return "[" + name + "]"
			}
		}
		if e.Tag.Element()>>8 == 0 {
			return "Private Creator"
		}
		return "Private tag data"
	}
	if name, ok := dictionaryDescription(e.Tag); ok {
		return name
	}
	if e.Tag.Element() == 0 {
		return "Group Length"
	}
	return ""
}

func (e *Element) Keyword() string {
	if kw, ok := keywordForTag(e.Tag); ok {
		return kw
	}
	return ""
}

// VM returns the value multiplicity, mirroring pydicom Element.VM.
//
// The multi-valued cases go through the multiValue interface rather than one
// case per MultiValue[T], because that enumeration had already gone stale: the
// decoder produces MultiValue[uint64] for a multi-valued US, while the cases
// here listed uint16 and uint32, so a three-valued LUT Descriptor (0028,3002)
// reported VM 1 where pydicom reports 3.
func (e *Element) VM() int {
	if e.VR == VRSQ {
		if seq, ok := e.Value.(*Sequence); ok {
			return seq.Len()
		}
		return 0
	}
	if e.Value == nil {
		return 0
	}
	if mv, ok := e.Value.(multiValue); ok {
		return mv.Len()
	}
	switch v := e.Value.(type) {
	case string:
		if len(v) == 0 {
			return 0
		}
		return 1
	case []byte:
		if len(v) == 0 {
			return 0
		}
		return 1
	case PersonName:
		if v.Alphabetic == "" && v.Ideographic == "" && v.Phonetic == "" {
			return 0
		}
		return 1
	case *Sequence:
		return v.Len()
	}
	// A plain slice used as a value holds one DICOM value per element, as
	// pydicom's VM counts any list-like value. Counting it with reflect keeps
	// this from becoming another []T list that has to be extended whenever the
	// writer learns a new shape.
	if n, ok := sliceLen(e.Value); ok {
		return n
	}
	return 1
}

// sliceLen returns the length of v when it is a slice, and false otherwise.
// []byte never reaches it: binary VRs count as one value, whatever their length.
func sliceLen(v any) (int, bool) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice {
		return 0, false
	}
	return rv.Len(), true
}

func (e *Element) IsEmpty() bool {
	return e.VM() == 0
}

func (e *Element) IsPrivate() bool {
	return e.Tag.IsPrivate()
}

func (e *Element) Equal(other *Element) bool {
	if e == other {
		return true
	}
	if e == nil || other == nil {
		return false
	}
	if e.Tag != other.Tag || e.VR != other.VR {
		return false
	}
	return elementValuesEqual(e.Value, other.Value)
}

// elementValuesEqual compares two element values the way pydicom's __eq__ does:
// by DICOM value, not by Go type and never by formatted output.
//
// It used to end with fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b). That made the
// answer depend on fmt's printing of the container instead of the values in it:
// MultiValue[string]{"A","B"} printed "&{[A B]}" and []string{"A","B"} printed
// "[A B]", so two equal values compared unequal, and changing MultiValue's
// struct layout would have silently changed element equality.
//
// Two shapes are compared as themselves -- a sequence item by item, raw bytes
// byte by byte -- and everything else is flattened to its values and compared
// one at a time. A container is only ever equal to another container: VM 1 is a
// scalar, and pydicom agrees (MultiValue(["A"]) != "A").
func elementValuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch av := a.(type) {
	case *Sequence:
		bv, ok := b.(*Sequence)
		if !ok || av.Len() != bv.Len() {
			return false
		}
		for i := 0; i < av.Len(); i++ {
			if !av.Get(i).Equal(bv.Get(i)) {
				return false
			}
		}
		return true
	case []byte:
		bv, ok := b.([]byte)
		return ok && bytes.Equal(av, bv)
	}

	ai, aMulti := valueItems(a)
	bi, bMulti := valueItems(b)
	if aMulti || bMulti {
		if !aMulti || !bMulti || len(ai) != len(bi) {
			return false
		}
		for i := range ai {
			if !scalarEqual(ai[i], bi[i]) {
				return false
			}
		}
		return true
	}
	return scalarEqual(a, b)
}

// valueItems flattens a multi-valued container into its values. The bool is
// false for a single value: scalars, sequences and raw bytes are not containers.
func valueItems(v any) ([]any, bool) {
	if mv, ok := v.(multiValue); ok {
		return mv.items(), true
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice {
		return nil, false
	}
	if _, isBytes := v.([]byte); isBytes {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

// scalar is one DICOM value reduced to a comparable form. The kinds are the
// value families pydicom's types fall into: text (str subclasses UID, DA, TM,
// DT, PersonName), signed and unsigned integers, floats (DS is a float), and
// AT, which pydicom compares as a tag.
type scalar struct {
	kind byte
	s    string
	i    int64
	u    uint64
	f    float64
}

const (
	scalarText    = 's'
	scalarInt     = 'i'
	scalarUint    = 'u'
	scalarFloat   = 'f'
	scalarTagKind = 't'
)

// scalarOf reduces one value, reporting false for a Go type that has no DICOM
// value semantics -- a struct, a map, a pointer to something unknown. Such a
// value compares unequal to everything, including itself, rather than comparing
// equal by accident of its printed form.
func scalarOf(v any) (scalar, bool) {
	switch x := v.(type) {
	case string:
		return scalar{kind: scalarText, s: x}, true
	case UID:
		return scalar{kind: scalarText, s: string(x)}, true
	case PersonName:
		return scalar{kind: scalarText, s: x.String()}, true
	case DA:
		return scalar{kind: scalarText, s: x.String()}, true
	case TM:
		return scalar{kind: scalarText, s: x.String()}, true
	case DT:
		return scalar{kind: scalarText, s: x.String()}, true
	case DS:
		return scalar{kind: scalarFloat, f: x.Value}, true
	case IS:
		return scalar{kind: scalarInt, i: x.Value}, true
	case int:
		return scalar{kind: scalarInt, i: int64(x)}, true
	case int8:
		return scalar{kind: scalarInt, i: int64(x)}, true
	case int16:
		return scalar{kind: scalarInt, i: int64(x)}, true
	case int32:
		return scalar{kind: scalarInt, i: int64(x)}, true
	case int64:
		return scalar{kind: scalarInt, i: x}, true
	case uint:
		return scalar{kind: scalarUint, u: uint64(x)}, true
	case uint8:
		return scalar{kind: scalarUint, u: uint64(x)}, true
	case uint16:
		return scalar{kind: scalarUint, u: uint64(x)}, true
	case uint32:
		return scalar{kind: scalarUint, u: uint64(x)}, true
	case uint64:
		return scalar{kind: scalarUint, u: x}, true
	case float32:
		return scalar{kind: scalarFloat, f: float64(x)}, true
	case float64:
		return scalar{kind: scalarFloat, f: x}, true
	case Tag:
		return scalar{kind: scalarTagKind, u: uint64(x)}, true
	}
	return scalar{}, false
}

func scalarEqual(a, b any) bool {
	ak, aok := scalarOf(a)
	bk, bok := scalarOf(b)
	if !aok || !bok || ak.kind != bk.kind {
		return aok && bok && isNumericKind(ak.kind) && isNumericKind(bk.kind) && numericEqual(ak, bk)
	}
	switch ak.kind {
	case scalarText:
		return ak.s == bk.s
	case scalarInt:
		return ak.i == bk.i
	case scalarUint, scalarTagKind:
		return ak.u == bk.u
	case scalarFloat:
		return ak.f == bk.f
	}
	return false
}

func isNumericKind(k byte) bool {
	return k == scalarInt || k == scalarUint || k == scalarFloat
}

// numericEqual compares across the integer and float kinds, as pydicom does:
// an IS value of 3 equals a float 3.0, and a US of 512 equals a plain int 512.
// Integers are compared exactly, and an integer against a float only when both
// can represent the other, so 2^53+1 does not equal itself rounded to a float.
func numericEqual(a, b scalar) bool {
	switch {
	case a.kind == scalarFloat && b.kind == scalarFloat:
		return a.f == b.f
	case a.kind == scalarFloat:
		return intFloatEqual(b, a.f)
	case b.kind == scalarFloat:
		return intFloatEqual(a, b.f)
	case a.kind == scalarInt && b.kind == scalarInt:
		return a.i == b.i
	case a.kind == scalarUint && b.kind == scalarUint:
		return a.u == b.u
	case a.kind == scalarInt:
		return a.i >= 0 && uint64(a.i) == b.u
	default:
		return b.i >= 0 && uint64(b.i) == a.u
	}
}

// intFloatEqual reports whether the integer equals the float exactly. A float
// outside int64's range, or one with a fractional part, is never equal to an
// integer; inside the range the round trip through int64 catches the values
// float64 cannot represent.
func intFloatEqual(v scalar, f float64) bool {
	if math.IsNaN(f) || f != math.Trunc(f) || f < -9223372036854775808.0 || f >= 9223372036854775808.0 {
		return false
	}
	n := int64(f)
	if v.kind == scalarUint {
		return n >= 0 && uint64(n) == v.u && v.u <= math.MaxInt64 && f == float64(v.u)
	}
	return n == v.i && f == float64(v.i)
}

func (e *Element) IsRaw() bool {
	return len(e.RawValue) > 0
}

// RawDataElement holds raw (undecoded) element data from a file.
type RawDataElement struct {
	Tag            Tag
	VR             VR
	Length         uint32
	Value          []byte
	ValueTell      int64
	IsImplicitVR   bool
	IsLittleEndian bool
	IsRaw          bool
}
