package godicom

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// The value encoders used to answer a Go type they had no rendering for with
// fmt.Sprintf("%v", value). A LO element holding []int{1,2} reached the file as
// "[1 2]", a PN holding 42 reached it as "42", and the validator downstream said
// nothing either -- stringValueParts classified neither type, so it skipped them.
// The result was a file that opened cleanly and meant something the caller never
// wrote, which is the one failure mode a DICOM writer must not have.

// writeStringer is a caller-defined type that declares its own string form. It
// is the one value the string encoder still accepts without knowing how to check
// it, so the writer has to say so.
type writeStringer struct{ text string }

func (w writeStringer) String() string { return w.text }

func TestWriteRefusesValueWithNoStringForm(t *testing.T) {
	cases := []struct {
		name  string
		vr    VR
		value interface{}
		type_ string
	}{
		{"LO holding a slice", VRLO, []int{1, 2}, "[]int"},
		{"SH holding a struct", VRSH, struct{ X int }{1}, "struct { X int }"},
		{"PN holding an integer", VRPN, 42, "int"},
		{"DS holding a struct", VRDS, struct{}{}, "struct {}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := NewDataset()
			ds.Set(NewDataElement(MustTag(0x00091001), tc.vr, tc.value))
			_, err := ds.Encode(ExplicitVRLittleEndian)
			if err == nil {
				t.Fatalf("%s with a %T value encoded without error", tc.vr, tc.value)
			}
			if !strings.Contains(err.Error(), "cannot encode "+tc.type_) {
				t.Fatalf("error = %q, want it to name %s", err, tc.type_)
			}
			if !strings.Contains(err.Error(), string(tc.vr)) {
				t.Fatalf("error = %q, want it to name the VR", err)
			}
		})
	}
}

// A multi-valued integer element is not a string and it is not a type mistake
// either: this is what the decoder produces for a US with several values, and the
// whole element has to reach the file as one value per item. VM reads the same
// element, and the two used to disagree -- the encoder knew MultiValue[uint64]
// while VM's cases stopped at uint32.
func TestWriteEncodesDecodedMultiValuedUS(t *testing.T) {
	elem := NewDataElement(MustTag("LUTDescriptor"), VRUS, NewMultiValue([]uint64{256, 0, 16}))
	if got := elem.VM(); got != 3 {
		t.Fatalf("VM() = %d, want 3", got)
	}
	ds := NewDataset()
	ds.Set(elem)
	b, err := ds.Encode(ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	// US is binary, so the values are little-endian 16-bit fields, not "256".
	want := []byte{0x00, 0x01, 0x00, 0x00, 0x10, 0x00}
	if !bytes.Contains(b, want) {
		t.Fatalf("encoded = % x, want it to contain the three US values % x", b, want)
	}
}

// A type that implements Stringer has declared its own string form, so the
// encoder uses it -- but this package cannot check that the result is DICOM text,
// and saying nothing is how the silent paths above stayed invisible. The value is
// written and the caller is told.
func TestWriteReportsStringerValueItCannotValidate(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag("Manufacturer"), VRLO, writeStringer{"ACME"}))

	rec := &diagRecorder{}
	encoded, err := writeWithDiagnostics(t, ds, rec)
	if err != nil {
		t.Fatalf("a hook returning nil must not fail the write: %v", err)
	}
	if !bytes.Contains(encoded, []byte("ACME")) {
		t.Fatalf("encoded = % x, want the Stringer's text", encoded)
	}
	d := wantOneInvalidValue(t, rec, MustTag("Manufacturer"), VRLO, "no string form this package can validate")
	if !strings.Contains(d.Error(), "writeStringer") {
		t.Errorf("message %q does not name the type the caller has to check", d.Error())
	}
}

// ... and a caller who refuses to guess gets a failure instead of a file. Without
// this, ValidationRaise was no defence against the %v paths at all.
func TestWriteRaiseRefusesStringerValue(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag("Manufacturer"), VRLO, writeStringer{"ACME"}))

	_, err := EncodeFile(&FileDataset{Dataset: ds}, &WriteOptions{ValueValidation: ValidationRaise})
	if err == nil {
		t.Fatal("ValidationRaise wrote a value it cannot validate")
	}
	var d Diagnostic
	if !errors.As(err, &d) {
		t.Fatalf("write error does not unwrap to a Diagnostic: %v", err)
	}
	if d.Tag != MustTag("Manufacturer") || d.VR != VRLO {
		t.Fatalf("diagnostic = %+v, want it for the Manufacturer element", d)
	}
}
