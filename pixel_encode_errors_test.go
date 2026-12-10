package godicom_test

import (
	"strings"
	"testing"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/pixels"
)

func TestCompressPixelDataRejectsAnEmptyTransferSyntax(t *testing.T) {
	ds := coverageCT(t)
	err := ds.CompressPixelData("")
	if err == nil || !strings.Contains(err.Error(), "TransferSyntaxUID required") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompressPixelDataRejectsAnUnsupportedTransferSyntax(t *testing.T) {
	ds := coverageCT(t)
	// MPEG2 is a transfer syntax the UID dictionary knows and marks compressed,
	// but pixels.EncodeFrame has no encoder for it.
	if err := ds.CompressPixelData(godicom.UID("1.2.840.10008.1.2.4.100")); err == nil {
		t.Fatal("expected an error for an unsupported transfer syntax")
	}
}

func TestCompressPixelDataWithoutADescriptor(t *testing.T) {
	fd := &godicom.FileDataset{Dataset: godicom.NewDataset()}
	if err := fd.CompressPixelData(godicom.ExplicitVRLittleEndian); err == nil {
		t.Fatal("expected a missing-descriptor error")
	}
}

func TestCompressPixelDataWithoutPixelData(t *testing.T) {
	ds := coverageCT(t)
	ds.Delete(godicom.MustTag("PixelData"))
	if err := ds.CompressPixelData(godicom.RLELossless); err == nil {
		t.Fatal("expected a missing-pixel-data error")
	}
}

// TestCompressPixelDataAppliesOptions covers the option loop rather than the
// encode itself: one RLE fragment per frame is a valid choice for a CT.
func TestCompressPixelDataAppliesOptions(t *testing.T) {
	ds := coverageCT(t)
	if err := ds.CompressPixelData(godicom.RLELossless, pixels.WithFragmentsPerFrame(1)); err != nil {
		t.Fatalf("CompressPixelData: %v", err)
	}
}

func TestSetEncodedPixelDataRejectsNil(t *testing.T) {
	var fd *godicom.FileDataset
	err := fd.SetEncodedPixelData(nil)
	if err == nil || !strings.Contains(err.Error(), "nil dataset") {
		t.Fatalf("err = %v", err)
	}
}

// TestSetEncodedPixelDataManagesTheExtendedOffsetTable covers both branches:
// an encapsulated frame with an offset table sets the two elements and creates
// the file meta, and a native frame removes the elements again.
func TestSetEncodedPixelDataManagesTheExtendedOffsetTable(t *testing.T) {
	fd := &godicom.FileDataset{Dataset: godicom.NewDataset()}
	enc := &pixels.EncodedPixelData{
		PixelData:                  []byte{1},
		TransferSyntaxUID:          godicom.RLELossless,
		IsEncapsulated:             true,
		ExtendedOffsetTable:        []byte{0, 0, 0, 0},
		ExtendedOffsetTableLengths: []byte{0, 0, 0, 0},
	}
	if err := fd.SetEncodedPixelData(enc); err != nil {
		t.Fatal(err)
	}
	if _, ok := fd.Get(godicom.MustTag("ExtendedOffsetTable")); !ok {
		t.Fatal("Extended Offset Table was not set")
	}
	if _, ok := fd.Get(godicom.MustTag("ExtendedOffsetTableLengths")); !ok {
		t.Fatal("Extended Offset Table Lengths was not set")
	}
	if fd.FileMeta == nil {
		t.Fatal("FileMeta should have been created")
	}

	enc.IsEncapsulated = false
	enc.ExtendedOffsetTable = nil
	enc.ExtendedOffsetTableLengths = nil
	if err := fd.SetEncodedPixelData(enc); err != nil {
		t.Fatal(err)
	}
	if _, ok := fd.Get(godicom.MustTag("ExtendedOffsetTable")); ok {
		t.Fatal("Extended Offset Table should have been removed")
	}
	if _, ok := fd.Get(godicom.MustTag("ExtendedOffsetTableLengths")); ok {
		t.Fatal("Extended Offset Table Lengths should have been removed")
	}
}
