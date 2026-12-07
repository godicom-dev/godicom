package godicom

import (
	"bytes"
	"errors"
	"testing"
)

func TestDecodeDatasetRoundtripImplicit(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag("PatientName"), VRPN, "Tube^HeNe"))
	ds.Set(NewDataElement(MustTag("PatientID"), VRLO, "Test1101"))

	encoded, err := EncodeDataset(ds, ImplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeDataset(encoded, ImplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	name, ok := got.GetString(MustTag("PatientName"))
	if !ok || name != "Tube^HeNe" {
		t.Fatalf("PatientName=%q ok=%v", name, ok)
	}
	id, ok := got.GetString(MustTag("PatientID"))
	if !ok || id != "Test1101" {
		t.Fatalf("PatientID=%q ok=%v", id, ok)
	}
}

func TestDecodeDatasetRoundtripExplicit(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag("SOPClassUID"), VRUI, "1.2.840.10008.5.1.4.1.1.7"))
	ds.Set(NewDataElement(MustTag("SOPInstanceUID"), VRUI, "1.2.3.4.5"))

	encoded, err := ds.Encode(ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeDatasetEncoding(encoded, false, true)
	if err != nil {
		t.Fatal(err)
	}
	sop, _ := got.GetString(MustTag("SOPClassUID"))
	if sop != "1.2.840.10008.5.1.4.1.1.7" {
		t.Fatalf("SOPClassUID=%q", sop)
	}
}

func TestDecodeDatasetMatchesPynetdicomFindIdentifier(t *testing.T) {
	// c_find_rq_ds without MCH: QueryRetrieveLevel=PATIENT, PatientID=*
	raw := []byte{
		0x08, 0x00, 0x52, 0x00, 0x08, 0x00, 0x00, 0x00, 'P', 'A', 'T', 'I', 'E', 'N', 'T', ' ',
		0x10, 0x00, 0x20, 0x00, 0x02, 0x00, 0x00, 0x00, '*', ' ',
	}
	ds, err := DecodeDatasetEncoding(raw, true, true)
	if err != nil {
		t.Fatal(err)
	}
	level, _ := ds.GetString(MustTag("QueryRetrieveLevel"))
	if level != "PATIENT" {
		t.Fatalf("QueryRetrieveLevel=%q", level)
	}
	pid, _ := ds.GetString(MustTag("PatientID"))
	if pid != "*" {
		t.Fatalf("PatientID=%q", pid)
	}

	// roundtrip encode
	encoded, err := EncodeDatasetEncoding(ds, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, raw) {
		t.Fatalf("roundtrip\ngot  %x\nwant %x", encoded, raw)
	}
}

func TestDecodeDatasetEmpty(t *testing.T) {
	ds, err := DecodeDatasetEncoding(nil, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Len() != 0 {
		t.Fatalf("len=%d", ds.Len())
	}
}

// The two forms in #128: a value that promises 300 bytes and holds two, and a
// header cut in half. Both used to yield an empty dataset with a nil error,
// which makes a C-STORE handler save an instance that looks valid but is not.
var (
	truncatedValueBytes = []byte{
		0x10, 0x00, 0x10, 0x00, 0x2c, 0x01, 0x00, 0x00, 0x61, 0x62,
	}
	truncatedHeaderBytes = []byte{0x10, 0x00, 0x10, 0x00}
)

func TestDecodeDatasetStrictRejectsTruncatedValue(t *testing.T) {
	ds, err := DecodeDatasetStrict(truncatedValueBytes, ImplicitVRLittleEndian)
	if err == nil {
		t.Fatal("truncated value decoded without an error")
	}
	if ds != nil {
		t.Fatalf("dataset returned alongside the error: %v", ds)
	}
	var d Diagnostic
	if !errors.As(err, &d) {
		t.Fatalf("error %v does not carry a Diagnostic", err)
	}
	if d.Kind != DiagnosticTruncatedValue || d.Tag != MustTag("PatientName") ||
		d.VR != VRPN || d.Offset != 8 || d.Need != 300 || d.Have != 2 {
		t.Fatalf("diagnostic = %+v", d)
	}

	// The tolerant entry point keeps its historical behaviour: a caller that
	// chose it still gets what was parsed before the cut.
	tolerant, err := DecodeDataset(truncatedValueBytes, ImplicitVRLittleEndian)
	if err != nil || tolerant.Len() != 0 {
		t.Fatalf("tolerant decode: err=%v len=%d", err, tolerant.Len())
	}
}

func TestDecodeDatasetStrictRejectsTruncatedHeader(t *testing.T) {
	_, err := DecodeDatasetStrict(truncatedHeaderBytes, ImplicitVRLittleEndian)
	if err == nil {
		t.Fatal("truncated header decoded without an error")
	}
	var d Diagnostic
	if !errors.As(err, &d) {
		t.Fatalf("error %v does not carry a Diagnostic", err)
	}
	if d.Kind != DiagnosticTruncatedHeader || d.Tag != MustTag("PatientName") ||
		d.Offset != 0 || d.Need != 8 || d.Have != 4 {
		t.Fatalf("diagnostic = %+v", d)
	}
}

func TestDecodeDatasetStrictEveryEntryPoint(t *testing.T) {
	tests := []struct {
		name string
		run  func() error
	}{
		{"DecodeDatasetStrict", func() error {
			_, err := DecodeDatasetStrict(truncatedValueBytes, ImplicitVRLittleEndian)
			return err
		}},
		{"DecodeDatasetContextStrict", func() error {
			_, err := DecodeDatasetContextStrict(t.Context(), truncatedValueBytes, ImplicitVRLittleEndian)
			return err
		}},
		{"DecodeDatasetEncodingStrict", func() error {
			_, err := DecodeDatasetEncodingStrict(truncatedValueBytes, true, true)
			return err
		}},
		{"DecodeDatasetEncodingContextStrict", func() error {
			_, err := DecodeDatasetEncodingContextStrict(t.Context(), truncatedValueBytes, true, true)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err == nil {
				t.Fatal("truncated input decoded without an error")
			}
		})
	}
}

func TestDecodeDatasetStrictAcceptsCompleteDataset(t *testing.T) {
	want := NewDataset()
	want.Set(NewDataElement(MustTag("SOPInstanceUID"), VRUI, "1.2.3.4.5"))
	encoded, err := EncodeDataset(want, ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeDatasetStrict(encoded, ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	uid, ok := got.GetString(MustTag("SOPInstanceUID"))
	if !ok || uid != "1.2.3.4.5" {
		t.Fatalf("SOPInstanceUID=%q ok=%v", uid, ok)
	}
}

// A short value is still short when it is inside an item. The diagnostic comes
// from the same readContext at every depth, so the hook must reach it too.
func TestDecodeDatasetStrictRejectsTruncationInsideSequence(t *testing.T) {
	// (0008,1110) SQ, undefined length; one undefined-length item holding a
	// PatientName whose declared 300 bytes never arrive.
	raw := []byte{
		0x08, 0x00, 0x10, 0x00, 'S', 'Q', 0x00, 0x00, 0xff, 0xff, 0xff, 0xff,
		0xfe, 0xff, 0x00, 0xe0, 0xff, 0xff, 0xff, 0xff,
		0x10, 0x00, 0x10, 0x00, 'P', 'N', 0x2c, 0x01, 'a', 'b',
	}
	_, err := DecodeDatasetEncodingStrict(raw, false, true)
	if err == nil {
		t.Fatal("truncated item decoded without an error")
	}
	var d Diagnostic
	if !errors.As(err, &d) {
		t.Fatalf("error %v does not carry a Diagnostic", err)
	}
	if d.Kind != DiagnosticTruncatedValue {
		t.Fatalf("diagnostic = %+v", d)
	}
}

// Strict means strict about truncation, not about everything. A VR that
// disagrees with the dictionary is information in this reader, and stays that
// way on the Strict path.
func TestDecodeDatasetStrictLeavesOtherDiagnosticsAlone(t *testing.T) {
	// (0010,0010) written as LO where the dictionary says PN, with a complete
	// two-byte value.
	raw := []byte{
		0x10, 0x00, 0x10, 0x00, 'L', 'O', 0x02, 0x00, 'a', 'b',
	}
	got, err := DecodeDatasetEncodingStrict(raw, false, true)
	if err != nil {
		t.Fatalf("VR mismatch rejected by a strict decode: %v", err)
	}
	if v, ok := got.GetString(MustTag("PatientName")); !ok || v != "ab" {
		t.Fatalf("PatientName=%q ok=%v", v, ok)
	}
}
