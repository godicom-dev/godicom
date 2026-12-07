package godicom

import (
	"strings"
	"testing"
)

// The value encoders used to know a MultiValue[T] only by enumerating the T
// values they had seen: encodeInts listed MultiValue[int], [int64] and [uint64],
// so a US element holding the MultiValue[uint16] a caller would naturally build
// was refused with "cannot encode *godicom.MultiValue[uint16] value as US",
// while the same 512 unwrapped encoded fine. The decoder produces
// MultiValue[uint64], so the hole only showed on values built by hand -- but a
// handle built by hand is exactly what SetInt, SetFloats and NewMultiValue are
// for.
//
// These tests pin the rule that replaced the enumeration: one MultiValue[T] is
// the same element whatever T is, and each value is rendered by the same rule
// that renders it when unwrapped.

// binaryElement encodes a one-element dataset and returns the encoded value,
// without the 8-byte explicit-VR header (tag, VR, 16-bit length). Every VR used
// below is short form, so the header is always 8 bytes.
func binaryElement(t *testing.T, tag Tag, vr VR, value any) []byte {
	t.Helper()
	ds := NewDataset()
	ds.Set(NewElement(tag, vr, value))
	b, err := ds.Encode(ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("Encode(%s %T) error = %v", vr, value, err)
	}
	if len(b) < 8 {
		t.Fatalf("encoded = % x, want at least an 8-byte header", b)
	}
	return b[8:]
}

// numericMultiValueCases are read back through DecodeDataset and compared value
// by value, because the point is that the bytes mean the numbers and not merely
// that the encoder stopped complaining.
func TestWriteEncodesMultiValueOfAnyNumber(t *testing.T) {
	cases := []struct {
		name  string
		vr    VR
		value any
		// want is what the decoder produces for these bytes: a multi-valued
		// element decodes to MultiValue[uint64] for the unsigned VRs,
		// MultiValue[int64] for the signed ones and MultiValue[float64] for FL
		// and FD, whatever Go type the value was written from.
		want any
	}{
		{"US from MultiValue[uint16]", VRUS, NewMultiValue([]uint16{1, 2}), NewMultiValue([]uint64{1, 2})},
		{"UL from MultiValue[uint32]", VRUL, NewMultiValue([]uint32{7, 8}), NewMultiValue([]uint64{7, 8})},
		{"US from MultiValue[any]", VRUS, NewMultiValue([]any{uint16(1), int32(2)}), NewMultiValue([]uint64{1, 2})},
		{"SS from MultiValue[int16]", VRSS, NewMultiValue([]int16{-1, 2}), NewMultiValue([]int64{-1, 2})},
		{"SL from MultiValue[int32]", VRSL, NewMultiValue([]int32{-3, 4}), NewMultiValue([]int64{-3, 4})},
		{"FL from MultiValue[float32]", VRFL, NewMultiValue([]float32{1.5, 2.5}), NewMultiValue([]float64{1.5, 2.5})},
		{"FD from MultiValue[float64]", VRFD, NewMultiValue([]float64{1.5, 2.5}), NewMultiValue([]float64{1.5, 2.5})},
		{"AT from MultiValue[Tag]", VRAT, NewMultiValue([]Tag{MustTag(0x00100010), MustTag(0x00100020)}), NewMultiValue([]Tag{MustTag(0x00100010), MustTag(0x00100020)})},
	}
	tag := MustTag(0x00091001)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := NewDataset()
			ds.Set(NewElement(tag, tc.vr, tc.value))
			b, err := ds.Encode(ExplicitVRLittleEndian)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			got, err := DecodeDataset(b, ExplicitVRLittleEndian)
			if err != nil {
				t.Fatalf("DecodeDataset() error = %v", err)
			}
			elem, ok := got.Get(tag)
			if !ok {
				t.Fatal("decoded dataset does not hold the element")
			}
			vm := vmOf(tc.want)
			if elem.VM() != vm {
				t.Fatalf("decoded VM = %d, want %d", elem.VM(), vm)
			}
			if want := NewElement(tag, tc.vr, tc.want); !elem.Equal(want) {
				t.Fatalf("decoded value = %v, want %v", elem.ReprValue(), want.ReprValue())
			}
		})
	}
}

// vmOf reports the value count of a MultiValue[T] without naming T.
func vmOf(v any) int {
	if mv, ok := v.(multiValue); ok {
		return mv.Len()
	}
	return 1
}

// Text VRs take the same route: one value per item, joined with the backslash
// PS3.5 6.2 separates them with. A UI element holding MultiValue[UID] and a PN
// element holding MultiValue[string] used to be refused outright.
func TestWriteEncodesMultiValueOfAnyText(t *testing.T) {
	cases := []struct {
		name  string
		vr    VR
		value any
		want  string
	}{
		{"LO from MultiValue[string]", VRLO, NewMultiValue([]string{"AA", "BB", "CC"}), `AA\BB\CC`},
		{"PN from MultiValue[string]", VRPN, NewMultiValue([]string{"A^", "B^", "C^"}), `A^\B^\C^`},
		{"PN from MultiValue[PersonName]", VRPN, NewMultiValue([]PersonName{{Alphabetic: "A^"}, {Alphabetic: "B^"}, {Alphabetic: "C^"}}), `A^\B^\C^`},
		{"UI from MultiValue[UID]", VRUI, NewMultiValue([]UID{"12", "34", "56"}), `12\34\56`},
		{"DA from MultiValue[string]", VRDA, NewMultiValue([]string{"20240101", "20240201", "20240301"}), `20240101\20240201\20240301`},
	}
	tag := MustTag(0x00091002)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := binaryElement(t, tag, tc.vr, tc.value)
			if string(got) != tc.want {
				t.Fatalf("encoded value = %q, want %q", got, tc.want)
			}
		})
	}
}

// The rule is "render each value by the rule that renders it unwrapped", not
// "accept anything": a MultiValue whose items have no encoding for the VR is
// still refused, and the message names the item type.
func TestWriteRefusesMultiValueWithNoEncoding(t *testing.T) {
	cases := []struct {
		name  string
		vr    VR
		value any
	}{
		{"US holding bools", VRUS, NewMultiValue([]bool{true, false})},
		{"FL holding strings", VRFL, NewMultiValue([]string{"1.5"})},
		{"LO holding ints", VRLO, NewMultiValue([]int{1, 2})},
	}
	tag := MustTag(0x00091003)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := NewDataset()
			ds.Set(NewElement(tag, tc.vr, tc.value))
			_, err := ds.Encode(ExplicitVRLittleEndian)
			if err == nil {
				t.Fatalf("%s with a %T value encoded without error", tc.vr, tc.value)
			}
			if !strings.Contains(err.Error(), "cannot encode") {
				t.Fatalf("error = %q, want it to say the value cannot be encoded", err)
			}
		})
	}
}

// Every value of a multi-valued element is validated, not just the ones the
// validator knew how to split. stringValueParts used to list MultiValue[string],
// [PersonName] and [DA]/[TM]/[DT]; anything else reported "no string form this
// package can validate" instead of the actual fault.
func TestWriteValidatesEveryValueOfAMultiValue(t *testing.T) {
	long := UID(strings.Repeat("1", 70))
	ds := NewDataset()
	ds.Set(NewElement(MustTag("SOPInstanceUID"), VRUI, NewMultiValue([]UID{"1.2.3", long})))

	if _, err := EncodeFile(&FileDataset{Dataset: ds}, &WriteOptions{ValueValidation: ValidationRaise}); err == nil {
		t.Fatal("ValidationRaise wrote a 70-byte UID inside a multi-valued element")
	} else if !strings.Contains(err.Error(), "not a valid UI value") {
		t.Fatalf("error = %q, want it to be about the UID value", err)
	}
}
