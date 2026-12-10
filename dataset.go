package godicom

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Dataset represents a DICOM Dataset - a collection of DataElements keyed by Tag.
//
// A Dataset is not safe for concurrent use. Get loads a deferred value on first
// access and writes it into the element, so concurrent reads of the same tag
// race; see the package documentation.
type Dataset struct {
	elements                      map[Tag]*Element
	privateBlocks                 map[privateBlockKey]*PrivateBlock
	originalEnc                   EncodingInfo
	originalCharsets              []string      // SpecificCharacterSet at read time; nil if unset/new
	writeEnc                      *EncodingInfo // nil = same as originalEnc for IsOriginalEncoding
	parent                        *Sequence
	IsUndefinedLengthSequenceItem bool
	// ItemOffset is the file offset of this dataset's Item tag when it was
	// read as a sequence item. DICOMDIR directory records point at each other
	// with these offsets. It is 0 for a dataset that was not read as an item.
	ItemOffset int64
	readCtx    *readContext
}

// readContext holds the source used for deferred element loading and the
// call-scoped logger context for this parse.
type readContext struct {
	// data is the in-memory source (ReadBytes / non-seekable Read). Deferred
	// element offsets are relative to it, so for a Deflated transfer syntax it
	// holds the inflated dataset rather than the file's bytes -- and is then the
	// only source that can serve a deferred load, since filename and src still
	// hold compressed bytes.
	data     []byte
	filename string // reopen path for streaming ReadFile
	modTime  int64
	size     int64 // file size when filename is used without data
	// owned says data is a buffer this read allocated and the dataset keeps,
	// so a converted value may keep its RawValue pointing into it rather than
	// holding a copy. Read's io.ReadAll, ReadFile's resident parse, and the
	// inflated bytes of a Deflated transfer syntax qualify. ReadBytes parses a
	// slice the caller handed over and leaves this false: a dataset that pins
	// that slice for the sake of one small value would keep the caller's whole
	// array alive.
	owned bool
	// src is the random-access source a seekable Read parsed from, kept so
	// deferred values remain loadable when there is no path to reopen (for
	// example an io.ReadSeeker that is not an *os.File). When it is the
	// seekerReaderAt wrapper, reading through it moves the underlying reader's
	// position and is not safe for concurrent use; a reader that was already an
	// io.ReaderAt is held as-is and keeps whatever guarantees it makes.
	src io.ReaderAt
	ctx context.Context

	// onDiag is ReadOptions.OnDiagnostic, kept so deferred loads can report
	// through the same hook after the read has returned.
	onDiag func(Diagnostic) error
	// dict is ReadOptions.Dictionary, nil for PS3.6. It lives here rather than on
	// codecContext -- where the rest of the per-element decoding state lives --
	// because it has to outlive the parse. A deferred load reruns the header
	// decode after the read returned, and a private element's VR has to resolve
	// the same way it did the first time or the reload is rejected as a mismatch.
	// readContext is the only piece of parse state that survives, as
	// Dataset.readCtx.
	dict Dictionary
	// seqPath is the sequences currently being descended into, and the item of
	// each, used to stamp Diagnostic.Path.
	seqPath []PathStep
	// baseOffset shifts diagnostic offsets back into source coordinates when a
	// parser is handed a buffer copied out of the middle of the source.
	baseOffset int64

	// invalidCharLimit caps the per-element DiagnosticInvalidCharacterData this
	// dataset reports, straight from ReadOptions: zero means the default cap,
	// negative means no cap. The counters that follow are what a summary is
	// assembled from at the end of the parse, and they are why this state lives
	// here rather than in codecContext -- codecContext is per nesting level, and
	// the cap is per dataset.
	invalidCharLimit      int
	invalidCharReported   int
	invalidCharSuppressed int
	invalidCharFirst      Diagnostic

	// reportDefaultCharset is ReadOptions.ReportNonASCIIUnderDefaultCharset, and
	// misdeclaredReported makes the diagnostic it enables fire once per dataset
	// rather than once per element.
	reportDefaultCharset bool
	misdeclaredReported  bool

	// hooks is ReadOptions.Hooks, kept beside onDiag and dict because a
	// deferred load reruns the header decode and the value conversion after
	// the read returned. It is read through the method below rather than
	// directly, and the deferred path passes nil to the conversion anyway, so
	// a reload never runs a caller's hook.
	hooks *Hooks

	// valueValidation is ReadOptions.ValueValidation. It lives here for the
	// same reason hooks does -- the conversion it governs is rerun by a
	// deferred load -- and a reload, whose readContext is nil, keeps the
	// historical fallback.
	valueValidation ValidationMode
}

// hooksFrom returns the ReadOptions.Hooks this parse carries, or nil. Nil-safe,
// because a decoder handed no readContext at all has no hooks to run.
func (rc *readContext) hooksFrom() *Hooks {
	if rc == nil {
		return nil
	}
	return rc.hooks
}

// dictionary returns the data dictionary this parse resolves against: the one
// ReadOptions.Dictionary supplied, or PS3.6. Nil-safe, because a decoder handed
// no readContext at all still has to resolve VRs.
func (rc *readContext) dictionary() Dictionary {
	if rc == nil {
		return Standard()
	}
	return dictionaryOrStandard(rc.dict)
}

func (rc *readContext) logCtx() context.Context {
	if rc != nil && rc.ctx != nil {
		return rc.ctx
	}
	return context.Background()
}

// EncodingInfo describes the DICOM encoding used when reading/writing.
type EncodingInfo struct {
	IsImplicitVR   bool
	IsLittleEndian bool
}

// FileMetaDataset holds DICOM File Meta Information (group 0x0002).
type FileMetaDataset struct {
	*Dataset
}

// FileDataset extends Dataset with file-specific info.
type FileDataset struct {
	*Dataset
	Filename  string
	Preamble  []byte
	FileMeta  *FileMetaDataset
	Timestamp string // file modification time as Unix seconds; recorded on read, not yet compared before a deferred load
}

// NewDataset returns an empty dataset ready for Set, with little-endian
// explicit VR as the encoding it records having been read under.
func NewDataset() *Dataset {
	return &Dataset{
		elements:      make(map[Tag]*Element),
		privateBlocks: make(map[privateBlockKey]*PrivateBlock),
		originalEnc:   EncodingInfo{IsImplicitVR: false, IsLittleEndian: true},
	}
}

// NewFileMetaDataset returns an empty File Meta Information dataset (group
// 0x0002), the part a Part 10 file carries ahead of the main dataset.
func NewFileMetaDataset() *FileMetaDataset {
	return &FileMetaDataset{Dataset: NewDataset()}
}

// --- Element access ---

// Get returns the element for tag, and false when the dataset has none.
//
// The element is the dataset's own: setting a field on it, or calling Set on a
// MultiValue or *Sequence it holds, changes this dataset. Clone the dataset, or
// copy the value, to change one without touching the original.
//
// The first call for a tag whose value was left on the source by the reader
// loads that value here, which is why this cannot run against the same dataset
// from two goroutines.
func (d *Dataset) Get(tag Tag) (*Element, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return nil, false
	}
	e, ok := d.elements[tag]
	if !ok {
		return nil, false
	}
	if IsAmbiguousVR(e.VR) && e.IsRaw() {
		_ = correctAmbiguousVRElement(e, d, d.originalEnc.IsLittleEndian, d.ambiguousVRAncestors())
	}
	return e, true
}

// LoadDeferred reads a deferred element's value from the source file/buffer.
// Mirrors pydicom deferred read triggered by Dataset.__getitem__.
func (d *Dataset) LoadDeferred(tag Tag) error {
	return d.loadDeferred(tag)
}

func (d *Dataset) loadDeferred(tag Tag) error {
	elem, ok := d.elements[tag]
	if !ok || !elem.Deferred {
		return nil
	}
	if d.readCtx == nil {
		return d.deferredFailed(elem, fmt.Errorf("godicom: deferred read requires source data"))
	}
	if err := loadDeferredElement(d.readCtx, d, elem); err != nil {
		return d.deferredFailed(elem, err)
	}
	return nil
}

// deferredFailed reports a deferred value that could not be loaded. Get turns
// the error into a plain "absent", so without this the tag stays listed by
// SortedTags while every read of it silently returns nothing.
func (d *Dataset) deferredFailed(elem *Element, cause error) error {
	if err := d.readCtx.report(Diagnostic{
		Kind:   DiagnosticDeferredValueUnreadable,
		Tag:    elem.Tag,
		VR:     elem.VR,
		Offset: elem.ValueTell,
		Need:   int64(elem.ValueLength),
		Err:    cause,
	}); err != nil {
		return err
	}
	return cause
}

// Set stores element under its tag, replacing any element already there.
//
// It takes ownership of element: the dataset keeps the pointer, does not copy
// the value, and keeps using it for every later Get. A caller that keeps a
// reference and edits it afterwards is editing this dataset. Use SetCopy when
// the element belongs to someone else.
//
// Setting a sequence element points its items back at this dataset, which is
// what resolves an ambiguous VR in an item against its parent's context.
func (d *Dataset) Set(element *Element) {
	if element.VR == VRSQ {
		if seq, ok := element.Value.(*Sequence); ok && seq != nil {
			seq.owner = d
			for i := 0; i < seq.Len(); i++ {
				if item := seq.Get(i); item != nil {
					item.parent = seq
				}
			}
		}
	}
	// Replacing an element clears any prior raw bytes; caller-owned elements
	// created via NewElement do not carry RawValue unless set explicitly.
	d.elements[element.Tag] = element
	// Overwriting a Private Creator reassigns its block to a different vendor, so
	// any block cached under the old name now points into the new vendor's
	// elements. Drop the cache rather than let it answer for a name the dataset no
	// longer holds.
	if len(d.privateBlocks) > 0 && element.Tag.IsPrivateCreator() {
		d.invalidatePrivateBlocks()
	}
}

// SetCopy stores a deep copy of element under its tag.
//
// The copy shares no value with element: its raw bytes, sequence items and
// multi-values are copied, so editing element afterwards does not change what
// this dataset holds. Set is the cheaper call and the one to use when the
// element was built for this dataset; this one is for storing an element that
// belongs to a caller, another dataset, or a template.
func (d *Dataset) SetCopy(element *Element) {
	if element == nil {
		return
	}
	d.Set(cloneElement(element))
}

func (d *Dataset) ambiguousVRAncestors() []*Dataset {
	ancestors := []*Dataset{d}
	cur := d
	for cur.parent != nil {
		owner := cur.parent.owner
		if owner == nil {
			break
		}
		ancestors = append(ancestors, owner)
		cur = owner
	}
	return ancestors
}

// Delete removes the element for tag, and does nothing if it was not there.
//
// Deleting a Private Creator element drops the private-block cache: the blocks
// that element reserved no longer resolve, and a cached PrivateBlock still
// answering for one would write elements no reader can attribute to a vendor.
func (d *Dataset) Delete(tag Tag) {
	delete(d.elements, tag)
	if len(d.privateBlocks) > 0 && tag.IsPrivateCreator() {
		d.invalidatePrivateBlocks()
	}
}

func (d *Dataset) Has(tag Tag) bool {
	_, ok := d.elements[tag]
	return ok
}

// SortedTags returns all tags in ascending order.
func (d *Dataset) SortedTags() []Tag {
	tags := make([]Tag, 0, len(d.elements))
	for t := range d.elements {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i] < tags[j] })
	return tags
}

// Iter returns all elements sorted by tag.
func (d *Dataset) Iter() []*Element {
	tags := d.SortedTags()
	elems := make([]*Element, len(tags))
	for i, t := range tags {
		elems[i] = d.elements[t]
	}
	return elems
}

// --- Convenience getters ---

// GetString returns the element's value as a string, and false when the value
// has no single string form this method can report honestly.
//
// It accepts the text VRs' Go types, and renders a single numeric or boolean
// value in its DICOM spelling ("512" for a US, not the address of a struct).
// Everything else is refused: a multi-valued element, raw bytes, a sequence and
// any other composite have no single string, and the method this replaced
// formatted them with %v -- a US element holding three values came back as
// "&{[1 2 3]}", which is a Go print format, not DICOM data.
//
// A multi-valued element is not an error, it is just not one value: use
// GetStrings to read all of them, or Get for the value's own type.
func (d *Dataset) GetString(tag Tag) (string, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return "", false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return "", false
	}
	return stringFromValue(e.Value)
}

// GetStrings returns every value of a multi-valued element in its string form,
// and false when any of them has no string form this method can report
// honestly.
//
// It is the plural of GetString, which is what a caller reading ImageType
// (CS, VM 2) needs: that element holds "ORIGINAL" and "PRIMARY", and GetString
// correctly refuses to invent a single string out of them. A single-valued
// element comes back as a one-element slice, so callers that do not want to
// branch on VM can use this everywhere GetString was used for reading text.
//
// Raw bytes and sequences are refused rather than rendered: they have no string
// form, and GetBytes/GetSequence are the methods for them.
func (d *Dataset) GetStrings(tag Tag) ([]string, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return nil, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return nil, false
	}
	// The decoder's own container. Asking the interface avoids both a type
	// switch over every T and the reflect fallback below.
	if mv, ok := e.Value.(multiValue); ok {
		items := mv.items()
		out := make([]string, len(items))
		for i, item := range items {
			s, ok := stringFromValue(item)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	}
	// A plain []string is what the writer accepts and what tests build by hand.
	// Handled before the single-value path so it does not read as one value.
	if parts, ok := e.Value.([]string); ok {
		out := make([]string, len(parts))
		copy(out, parts)
		return out, true
	}
	s, ok := stringFromValue(e.Value)
	if !ok {
		return nil, false
	}
	return []string{s}, true
}

// stringFromValue renders one DICOM value in its string form. It is the single
// place that knows which Go types have one, so GetString and GetStrings cannot
// disagree about what is readable.
func stringFromValue(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case PersonName:
		return v.String(), true
	case DA:
		return v.String(), true
	case TM:
		return v.String(), true
	case DT:
		return v.String(), true
	case DS:
		return v.String(), true
	case IS:
		return v.String(), true
	case UID:
		return string(v), true
	}
	return stringFromScalar(value)
}

// stringFromScalar renders one scalar value in its DICOM spelling: an integer
// and a float have a defined string form in this format, so Rows (US) 512 is
// "512". A composite does not, which is the whole point of refusing it.
func stringFromScalar(value any) (string, bool) {
	switch v := value.(type) {
	case int:
		return strconv.Itoa(v), true
	case int8:
		return strconv.FormatInt(int64(v), 10), true
	case int16:
		return strconv.FormatInt(int64(v), 10), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint8:
		return strconv.FormatUint(uint64(v), 10), true
	case uint16:
		return strconv.FormatUint(uint64(v), 10), true
	case uint32:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case float32:
		return strconv.FormatFloat(float64(v), 'g', -1, 32), true
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

func (d *Dataset) GetInt(tag Tag) (int, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return 0, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return 0, false
	}
	switch v := e.Value.(type) {
	case int:
		return v, true
	case int16:
		return int(v), true
	case uint16:
		return int(v), true
	case int32:
		return int(v), true
	case uint32:
		return int(v), true
	case int64:
		return int(v), true
	case uint64:
		return int(v), true
	case IS:
		return int(v.Value), true
	case string:
		is, err := ParseIS(v)
		if err != nil {
			return 0, false
		}
		return int(is.Value), true
	}
	return 0, false
}

func (d *Dataset) GetDA(tag Tag) (DA, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return DA{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return DA{}, false
	}
	switch v := e.Value.(type) {
	case DA:
		return v, true
	case string:
		da, err := ParseDA(v)
		if err != nil {
			return DA{}, false
		}
		return da, true
	}
	return DA{}, false
}

func (d *Dataset) GetTM(tag Tag) (TM, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return TM{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return TM{}, false
	}
	switch v := e.Value.(type) {
	case TM:
		return v, true
	case string:
		tm, err := ParseTM(v)
		if err != nil {
			return TM{}, false
		}
		return tm, true
	}
	return TM{}, false
}

func (d *Dataset) GetDT(tag Tag) (DT, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return DT{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return DT{}, false
	}
	switch v := e.Value.(type) {
	case DT:
		return v, true
	case string:
		dt, err := ParseDT(v)
		if err != nil {
			return DT{}, false
		}
		return dt, true
	}
	return DT{}, false
}

func (d *Dataset) GetPN(tag Tag) (PersonName, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return PersonName{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return PersonName{}, false
	}
	switch v := e.Value.(type) {
	case PersonName:
		return v, true
	case string:
		return ParsePersonName(v), true
	}
	return PersonName{}, false
}

func (d *Dataset) GetDS(tag Tag) (DS, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return DS{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return DS{}, false
	}
	switch v := e.Value.(type) {
	case DS:
		return v, true
	case float64:
		return DS{Value: v, Original: strconv.FormatFloat(v, 'g', -1, 64)}, true
	case string:
		ds, err := ParseDS(v)
		if err != nil {
			return DS{}, false
		}
		return ds, true
	}
	return DS{}, false
}

func (d *Dataset) GetIS(tag Tag) (IS, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return IS{}, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return IS{}, false
	}
	switch v := e.Value.(type) {
	case IS:
		return v, true
	case int:
		return IS{Value: int64(v), Original: strconv.FormatInt(int64(v), 10)}, true
	case int64:
		return IS{Value: v, Original: strconv.FormatInt(v, 10)}, true
	case string:
		is, err := ParseIS(v)
		if err != nil {
			return IS{}, false
		}
		return is, true
	}
	return IS{}, false
}

func (d *Dataset) GetFloat(tag Tag) (float64, bool) {
	vals, ok := d.GetFloats(tag)
	if !ok || len(vals) == 0 {
		return 0, false
	}
	return vals[0], true
}

// GetFloats returns all floating values for a DS/FD/FL multi-valued element.
//
// A multi-valued element is walked through the multiValue interface, so every
// MultiValue[T] the decoder can produce is covered -- including
// MultiValue[uint64], which the per-type cases here did not list.
func (d *Dataset) GetFloats(tag Tag) ([]float64, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return nil, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return nil, false
	}
	if mv, ok := e.Value.(multiValue); ok {
		items := mv.items()
		out := make([]float64, 0, len(items))
		for _, item := range items {
			f, ok := floatFromValue(item)
			if !ok {
				return nil, false
			}
			out = append(out, f)
		}
		return out, true
	}
	switch v := e.Value.(type) {
	case float64:
		return []float64{v}, true
	case float32:
		return []float64{float64(v)}, true
	case DS:
		return []float64{v.Value}, true
	case string:
		ds, err := ParseDS(v)
		if err != nil {
			return nil, false
		}
		return []float64{ds.Value}, true
	}
	return nil, false
}

// floatFromValue reduces one numeric value to a float, reporting false for a
// value that is not a number. Every integer width the decoder can produce is
// here for the same reason GetFloats walks multiValue: a US element decodes to
// uint64, and a table that stops at int64 refuses it.
func floatFromValue(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case DS:
		return x.Value, true
	case IS:
		return float64(x.Value), true
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case string:
		ds, err := ParseDS(x)
		if err != nil {
			return 0, false
		}
		return ds.Value, true
	default:
		return 0, false
	}
}

func (d *Dataset) GetBytes(tag Tag) ([]byte, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return nil, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return nil, false
	}
	b, ok := e.Value.([]byte)
	return b, ok
}

func (d *Dataset) GetSequence(tag Tag) (*Sequence, bool) {
	if err := d.loadDeferred(tag); err != nil {
		return nil, false
	}
	e, ok := d.elements[tag]
	if !ok || e.Value == nil {
		return nil, false
	}
	s, ok := e.Value.(*Sequence)
	return s, ok
}

func (d *Dataset) StringValue(tag Tag) (string, bool) {
	return d.GetString(tag)
}

func (d *Dataset) IntValue(tag Tag) (int, bool) {
	return d.GetInt(tag)
}

func (d *Dataset) FloatValue(tag Tag) (float64, bool) {
	return d.GetFloat(tag)
}

func (d *Dataset) BytesValue(tag Tag) ([]byte, bool) {
	return d.GetBytes(tag)
}

func (d *Dataset) SequenceValue(tag Tag) (*Sequence, bool) {
	return d.GetSequence(tag)
}

func (d *Dataset) GetDataElement(tag Tag) *Element {
	if err := d.loadDeferred(tag); err != nil {
		return nil
	}
	return d.elements[tag]
}

// --- Convenience setters ---
//
// Each setter mirrors the getter of the same name: the VR comes from the data
// dictionary, so callers do not repeat it. Tags outside the dictionary (private
// tags in particular) have no dictionary VR and return an error; pass the VR
// explicitly with Set(NewDataElement(tag, vr, value)) for those.
//
// The typed setters also reject value kinds the tag's VR cannot hold, which
// turns a silently mis-encoded element into an error at the call site.

// SetValue stores value under tag using the VR from the data dictionary.
// The value type is not checked against the VR; the typed setters below do that.
func (d *Dataset) SetValue(tag Tag, value any) error {
	return d.setDictionary(tag, value, "", nil)
}

// setDictionary resolves tag's dictionary VR, checks it admits kind, and stores
// value. A nil allow skips the kind check.
func (d *Dataset) setDictionary(tag Tag, value any, kind string, allow func(VR) bool) error {
	vr, err := dictionaryVR(tag)
	if err != nil {
		return fmt.Errorf("%w; pass the VR explicitly with Set(NewDataElement(tag, vr, value))", err)
	}
	if allow != nil && !allow(vr) {
		return fmt.Errorf("godicom: tag %s has VR %s, which does not hold %s values", tag, vr, kind)
	}
	if err := checkRepresentable(tag, vr, value); err != nil {
		return err
	}
	d.Set(NewDataElement(tag, vr, value))
	return nil
}

// checkRepresentable rejects values that pass the VR kind check but that the VR
// still cannot spell, so the caller hears about it here rather than getting a
// silently corrupt element -- or, since the write path now refuses these, an
// error from a later Save.
//
// Only DS is affected today. DS is a float VR, so setsFloat admits NaN and ±Inf
// for it, but a decimal string has no spelling for either. FD and FL are float
// VRs too and do represent them exactly, per IEEE 754, so they are left alone.
//
// A multi-valued value is read through the container interface, so every
// MultiValue[T] is checked: the cases here named float64 and MultiValue[float64]
// alone, and SetValue -- which takes any shape -- could store a MultiValue[DS]
// or MultiValue[any] holding a NaN that only failed at Save.
func checkRepresentable(tag Tag, vr VR, value any) error {
	if vr != VRDS {
		return nil
	}
	bad := func(f float64) bool { return math.IsNaN(f) || math.IsInf(f, 0) }
	if mv, ok := asMultiValue(value); ok {
		for i := 0; i < mv.Len(); i++ {
			f, ok := floatOf(mv.item(i))
			if ok && bad(f) {
				return fmt.Errorf("godicom: tag %s has VR DS, which cannot represent %g (value %d)", tag, f, i)
			}
		}
		return nil
	}
	if f, ok := floatOf(value); ok && bad(f) {
		return fmt.Errorf("godicom: tag %s has VR DS, which cannot represent %g", tag, f)
	}
	return nil
}

// Value kinds admitted by each typed setter. The ambiguous VRs are included
// where any of their candidate VRs admits the kind; the write path resolves
// them via CorrectAmbiguousVR.
func setsString(vr VR) bool { return IsStringVR(vr) }
func setsInt(vr VR) bool {
	return IsIntVR(vr) || vr == VRUsSS || vr == VRUsOw || vr == VRUsSsOw
}
func setsFloat(vr VR) bool { return IsFloatVR(vr) }
func setsBytes(vr VR) bool {
	return IsBinaryVR(vr) || vr == VRObOw || vr == VRUsOw || vr == VRUsSsOw
}

func (d *Dataset) SetString(tag Tag, value string) error {
	return d.setDictionary(tag, value, "string", setsString)
}

// SetStrings stores a multi-valued string element (backslash-separated on write).
func (d *Dataset) SetStrings(tag Tag, values ...string) error {
	return d.setDictionary(tag, NewMultiValue(values), "string", setsString)
}

func (d *Dataset) SetInt(tag Tag, value int) error {
	return d.setDictionary(tag, value, "integer", setsInt)
}

// SetInts stores a multi-valued integer element.
func (d *Dataset) SetInts(tag Tag, values ...int) error {
	return d.setDictionary(tag, NewMultiValue(values), "integer", setsInt)
}

func (d *Dataset) SetFloat(tag Tag, value float64) error {
	return d.setDictionary(tag, value, "floating-point", setsFloat)
}

// SetFloats stores a multi-valued floating-point element.
func (d *Dataset) SetFloats(tag Tag, values ...float64) error {
	return d.setDictionary(tag, NewMultiValue(values), "floating-point", setsFloat)
}

func (d *Dataset) SetBytes(tag Tag, value []byte) error {
	return d.setDictionary(tag, value, "binary", setsBytes)
}

func (d *Dataset) SetSequence(tag Tag, seq *Sequence) error {
	return d.setDictionary(tag, seq, "sequence", func(vr VR) bool { return vr == VRSQ })
}

func (d *Dataset) SetDA(tag Tag, value DA) error {
	return d.setDictionary(tag, value, "date", func(vr VR) bool { return vr == VRDA })
}

func (d *Dataset) SetTM(tag Tag, value TM) error {
	return d.setDictionary(tag, value, "time", func(vr VR) bool { return vr == VRTM })
}

func (d *Dataset) SetDT(tag Tag, value DT) error {
	return d.setDictionary(tag, value, "date-time", func(vr VR) bool { return vr == VRDT })
}

func (d *Dataset) SetPN(tag Tag, value PersonName) error {
	return d.setDictionary(tag, value, "person name", func(vr VR) bool { return vr == VRPN })
}

func (d *Dataset) SetDS(tag Tag, value DS) error {
	return d.setDictionary(tag, value, "decimal string", func(vr VR) bool { return vr == VRDS })
}

func (d *Dataset) SetIS(tag Tag, value IS) error {
	return d.setDictionary(tag, value, "integer string", func(vr VR) bool { return vr == VRIS })
}

// --- Private blocks ---
//
// PrivateBlock, NewPrivateBlock and PrivateCreators live in private_block.go,
// with the PS3.5 block-allocation rules they implement.

// --- String ---

const (
	// DefaultElementFormat matches pydicom Dataset.default_element_format.
	DefaultElementFormat = "%(tag)s %(name)-35.35s %(VR)s: %(repval)s"
	// DefaultSequenceElementFormat matches pydicom Dataset.default_sequence_element_format.
	DefaultSequenceElementFormat = "%(tag)s %(name)-35.35s %(VR)s: %(repval)s"

	datasetIndentChars = "   "
)

// FormatLinesOptions controls Dataset.FormattedLines output.
type FormatLinesOptions struct {
	ElementFormat         string
	SequenceElementFormat string
}

func (d *Dataset) String() string {
	return d.prettyString(0, false)
}

// Top returns a string representation of only top-level elements.
// Mirrors pydicom Dataset.top, whose body is
// `return self._pretty_str(top_level_only=True)` -- a string, not a dataset.
func (d *Dataset) Top() string {
	return d.prettyString(0, true)
}

// FormattedLines returns formatted lines for every element, recursing into sequences.
// Mirrors pydicom Dataset.formatted_lines.
func (d *Dataset) FormattedLines(opts *FormatLinesOptions) []string {
	elemFmt := DefaultElementFormat
	seqFmt := DefaultSequenceElementFormat
	if opts != nil {
		if opts.ElementFormat != "" {
			elemFmt = opts.ElementFormat
		}
		if opts.SequenceElementFormat != "" {
			seqFmt = opts.SequenceElementFormat
		}
	}
	var out []string
	for _, elem := range d.IterAll() {
		if elem.VR == VRSQ {
			out = append(out, formatElementLine(elem, seqFmt))
		} else {
			out = append(out, formatElementLine(elem, elemFmt))
		}
	}
	return out
}

func (d *Dataset) prettyString(indent int, topLevelOnly bool) string {
	var lines []string
	indentStr := strings.Repeat(datasetIndentChars, indent)
	nextIndentStr := strings.Repeat(datasetIndentChars, indent+1)

	for _, elem := range d.Iter() {
		if elem.VR == VRSQ {
			n := 0
			seq, ok := elem.Value.(*Sequence)
			if ok {
				n = seq.Len()
			}
			lines = append(lines, fmt.Sprintf("%s%s  %s  %d item(s) ---- ", indentStr, elem.Tag, elem.Name(), n))
			if topLevelOnly || !ok {
				continue
			}
			for idx := 0; idx < seq.Len(); idx++ {
				item := seq.Get(idx)
				if item == nil {
					lines = append(lines, nextIndentStr+"---------")
					continue
				}
				nested := item.prettyString(indent+1, false)
				if nested != "" {
					lines = append(lines, nested)
				}
				lines = append(lines, nextIndentStr+"---------")
			}
			continue
		}
		lines = append(lines, indentStr+elem.String())
	}
	return strings.Join(lines, "\n")
}

func formatElementLine(elem *Element, format string) string {
	tag := elem.Tag.String()
	name := elem.Name()
	vr := string(elem.VR)
	repval := elem.ReprValue()

	out := format
	out = strings.ReplaceAll(out, "%(tag)s", tag)
	out = strings.ReplaceAll(out, "%(VR)s", vr)
	out = strings.ReplaceAll(out, "%(repval)s", repval)
	if strings.Contains(out, "%(name)-35.35s") {
		out = strings.ReplaceAll(out, "%(name)-35.35s", padTruncateRunes(name, 35))
	}
	out = strings.ReplaceAll(out, "%(name)s", name)
	return out
}

func padTruncateRunes(s string, width int) string {
	runes := []rune(s)
	if len(runes) > width {
		runes = runes[:width]
	}
	padded := string(runes)
	if n := width - len([]rune(padded)); n > 0 {
		padded += strings.Repeat(" ", n)
	}
	return padded
}

// WalkFunc is called for each element in a Dataset during Walk.
type WalkFunc func(ds *Dataset, elem *Element)

// Walk visits each element in tag order, optionally recursing into sequences.
// Mirrors pydicom Dataset.walk.
func (d *Dataset) Walk(fn WalkFunc, recursive bool) {
	d.walk(fn, recursive)
}

func (d *Dataset) walk(fn WalkFunc, recursive bool) {
	for _, tag := range d.SortedTags() {
		elem, ok := d.Get(tag)
		if !ok {
			continue
		}
		fn(d, elem)
		if !recursive || elem.VR != VRSQ {
			continue
		}
		seq, ok := elem.Value.(*Sequence)
		if !ok {
			continue
		}
		for idx := 0; idx < seq.Len(); idx++ {
			item := seq.Get(idx)
			item.walk(fn, recursive)
		}
	}
}

// IterAll returns all elements in tag order, recursing into sequences.
// Mirrors pydicom Dataset.iterall.
func (d *Dataset) IterAll() []*Element {
	var out []*Element
	d.Walk(func(_ *Dataset, elem *Element) {
		out = append(out, elem)
	}, true)
	return out
}

// Clear removes all elements from the dataset.
// Mirrors pydicom Dataset.clear.
func (d *Dataset) Clear() {
	d.elements = make(map[Tag]*Element)
	d.invalidatePrivateBlocks()
}

// Pop removes and returns the element for tag.
// Mirrors pydicom Dataset.pop for tag keys.
func (d *Dataset) Pop(tag Tag) (*Element, bool) {
	elem, ok := d.Get(tag)
	if !ok {
		return nil, false
	}
	d.Delete(tag)
	return elem, true
}

// Update copies elements from other into d (overwriting matching tags).
// Mirrors pydicom Dataset.update for Dataset sources.
func (d *Dataset) Update(other *Dataset) {
	if other == nil {
		return
	}
	for _, elem := range other.Iter() {
		d.Set(cloneElement(elem))
	}
}

// GroupDataset returns a new dataset containing only elements of the given group.
// Mirrors pydicom Dataset.group_dataset.
func (d *Dataset) GroupDataset(group int) *Dataset {
	out := NewDataset()
	for _, elem := range d.Iter() {
		if int(elem.Tag.Group()) == group {
			out.Set(cloneElement(elem))
		}
	}
	return out
}

// RemovePrivateTags deletes all private elements, including nested sequences.
// Mirrors pydicom Dataset.remove_private_tags.
func (d *Dataset) RemovePrivateTags() {
	d.Walk(func(ds *Dataset, elem *Element) {
		if elem.IsPrivate() {
			ds.Delete(elem.Tag)
		}
	}, true)
}

// ElementByKeyword returns the element for a DICOM keyword, if present.
// Mirrors pydicom Dataset.data_element.
func (d *Dataset) ElementByKeyword(keyword string) (*Element, bool) {
	tag, err := TagFromKeyword(keyword)
	if err != nil {
		return nil, false
	}
	return d.Get(tag)
}

// Equal reports whether d and other contain the same tags, VRs, and values.
// Mirrors pydicom Dataset.__eq__ for Dataset values.
func (d *Dataset) Equal(other *Dataset) bool {
	if d == other {
		return true
	}
	if d == nil || other == nil {
		return false
	}
	if d.Len() != other.Len() {
		return false
	}
	for _, tag := range d.SortedTags() {
		a, okA := d.Get(tag)
		b, okB := other.Get(tag)
		if !okA || !okB || !a.Equal(b) {
			return false
		}
	}
	return true
}

// SetOriginalEncoding records the encoding used when the dataset was decoded.
// Mirrors pydicom Dataset.set_original_encoding.
func (d *Dataset) SetOriginalEncoding(isImplicit, isLittleEndian bool, charsets []string) {
	d.originalEnc = EncodingInfo{IsImplicitVR: isImplicit, IsLittleEndian: isLittleEndian}
	if charsets == nil {
		d.originalCharsets = []string{DefaultCharacterSet}
	} else {
		d.originalCharsets = ConvertCharacterSets(charsets)
	}
	enc := d.originalEnc
	d.writeEnc = &enc
}

// SetWriteEncoding sets the VR/endianness that would be used for writing.
// Used with IsOriginalEncoding; nil write encoding means "same as original".
func (d *Dataset) SetWriteEncoding(isImplicit, isLittleEndian bool) {
	d.writeEnc = &EncodingInfo{IsImplicitVR: isImplicit, IsLittleEndian: isLittleEndian}
}

// IsOriginalEncoding reports whether the current write encoding and
// SpecificCharacterSet match those captured when the dataset was read.
// Mirrors pydicom Dataset.is_original_encoding.
func (d *Dataset) IsOriginalEncoding() bool {
	if d == nil || d.originalCharsets == nil {
		return false
	}
	if charsetChanged(d) {
		return false
	}
	if d.writeEnc == nil {
		return true
	}
	return d.writeEnc.IsImplicitVR == d.originalEnc.IsImplicitVR &&
		d.writeEnc.IsLittleEndian == d.originalEnc.IsLittleEndian
}

// Clone returns a deep copy of the dataset, including sequence items.
func (d *Dataset) Clone() *Dataset {
	return cloneDataset(d)
}

// --- Save / Encode ---

func (d *Dataset) SaveAs(filename string, opts *WriteOptions) error {
	return WriteFileContext(context.Background(), filename, d, opts)
}

func (fd *FileDataset) SaveAs(filename string, opts *WriteOptions) error {
	return writeFile(context.Background(), filename, writeSource{
		dataset:  fd.Dataset,
		fileMeta: fd.FileMeta,
		preamble: fd.Preamble,
	}, opts)
}

// EncodeFile returns Part 10 DICOM file bytes for fd.
func (fd *FileDataset) EncodeFile(opts *WriteOptions) ([]byte, error) {
	return EncodeFile(fd, opts)
}

// Write encodes fd as a Part 10 DICOM file to w.
func (fd *FileDataset) Write(w io.Writer, opts *WriteOptions) error {
	return WriteContext(context.Background(), w, fd, opts)
}

// Encode returns the dataset bytes (no preamble / File Meta) for transfer syntax ts.
func (d *Dataset) Encode(ts UID) ([]byte, error) {
	return EncodeDataset(d, ts)
}

// EncodeEncoding returns the dataset bytes using explicit VR/endian flags.
func (d *Dataset) EncodeEncoding(isImplicitVR, isLittleEndian bool) ([]byte, error) {
	return EncodeDatasetEncoding(d, isImplicitVR, isLittleEndian)
}

// --- Element count ---

func (d *Dataset) Len() int { return len(d.elements) }
