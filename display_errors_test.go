package godicom_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/godicom-dev/godicom"
)

// coverageCT returns the small CT fixture, the dataset most display tests use.
func coverageCT(t *testing.T) *godicom.FileDataset {
	t.Helper()
	ds, err := godicom.ReadFile(filepath.Join("pydicom", "src", "pydicom", "data", "test_files", "CT_small.dcm"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

// displayDescriptorDataset is a complete 1x2 8-bit monochrome descriptor with
// no Pixel Data, so a test can add exactly the pixels it needs.
func displayDescriptorDataset() *godicom.FileDataset {
	ds := godicom.NewDataset()
	ds.Set(godicom.NewElement(godicom.MustTag("Rows"), godicom.VRUS, uint16(1)))
	ds.Set(godicom.NewElement(godicom.MustTag("Columns"), godicom.VRUS, uint16(2)))
	ds.Set(godicom.NewElement(godicom.MustTag("SamplesPerPixel"), godicom.VRUS, uint16(1)))
	ds.Set(godicom.NewElement(godicom.MustTag("BitsAllocated"), godicom.VRUS, uint16(8)))
	ds.Set(godicom.NewElement(godicom.MustTag("BitsStored"), godicom.VRUS, uint16(8)))
	ds.Set(godicom.NewElement(godicom.MustTag("HighBit"), godicom.VRUS, uint16(7)))
	ds.Set(godicom.NewElement(godicom.MustTag("PixelRepresentation"), godicom.VRUS, uint16(0)))
	ds.Set(godicom.NewElement(godicom.MustTag("PhotometricInterpretation"), godicom.VRCS, "MONOCHROME2"))

	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), string(godicom.ExplicitVRLittleEndian)); err != nil {
		panic(err)
	}
	return &godicom.FileDataset{Dataset: ds, FileMeta: meta}
}

func TestDisplayFrameRejectsBadArguments(t *testing.T) {
	var nilFD *godicom.FileDataset
	if _, err := nilFD.DisplayFrame(0); err == nil || !strings.Contains(err.Error(), "nil dataset") {
		t.Fatalf("err = %v", err)
	}

	ds := coverageCT(t)
	if _, err := ds.DisplayFrame(-1); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("err = %v", err)
	}

	ds.Set(godicom.NewElement(godicom.MustTag("NumberOfFrames"), godicom.VRIS, "2"))
	if _, err := ds.DisplayFrame(2); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("err = %v", err)
	}
}

func TestDisplayFrameWithoutADescriptor(t *testing.T) {
	fd := &godicom.FileDataset{Dataset: godicom.NewDataset()}
	if _, err := fd.DisplayFrame(0); err == nil {
		t.Fatal("expected a missing-descriptor error")
	}
}

func TestDisplayFrameWithoutPixelData(t *testing.T) {
	fd := displayDescriptorDataset()
	if _, err := fd.DisplayFrame(0); err == nil {
		t.Fatal("expected a missing-pixel-data error")
	}
}

// TestDisplayFramePaletteWithoutPixelData covers the palette branch failing
// before the color lookup table is reached.
func TestDisplayFramePaletteWithoutPixelData(t *testing.T) {
	fd := displayDescriptorDataset()
	fd.Set(godicom.NewElement(godicom.MustTag("PhotometricInterpretation"), godicom.VRCS, "PALETTE COLOR"))
	if _, err := fd.DisplayFrame(0); err == nil {
		t.Fatal("expected a missing-pixel-data error")
	}
}

// TestDisplayFrameInvertsMonochrome1 covers the final inversion: the same
// pixels under MONOCHROME1 and MONOCHROME2 must come out complements of each
// other.
func TestDisplayFrameInvertsMonochrome1(t *testing.T) {
	fd := displayDescriptorDataset()
	fd.Set(godicom.NewElement(godicom.MustTag("PixelData"), godicom.VROB, []byte{0, 255}))

	mono2, err := fd.DisplayFrame(0)
	if err != nil {
		t.Fatalf("MONOCHROME2: %v", err)
	}
	if len(mono2) != 2 || mono2[0] != 0 || mono2[1] != 255 {
		t.Fatalf("MONOCHROME2 frame = %v, want [0 255]", mono2)
	}

	fd.Set(godicom.NewElement(godicom.MustTag("PhotometricInterpretation"), godicom.VRCS, "MONOCHROME1"))
	mono1, err := fd.DisplayFrame(0)
	if err != nil {
		t.Fatalf("MONOCHROME1: %v", err)
	}
	if len(mono1) != 2 || mono1[0] != 255 || mono1[1] != 0 {
		t.Fatalf("MONOCHROME1 frame = %v, want [255 0]", mono1)
	}
}

// TestDisplayFrameRejectsAnUnknownPresentationLUTShape covers the error from
// the presentation pipeline for a shape the standard does not define.
func TestDisplayFrameRejectsAnUnknownPresentationLUTShape(t *testing.T) {
	fd := displayDescriptorDataset()
	fd.Set(godicom.NewElement(godicom.MustTag("PixelData"), godicom.VROB, []byte{0, 255}))
	fd.Set(godicom.NewElement(godicom.MustTag("PresentationLUTShape"), godicom.VRCS, "BOGUS"))

	_, err := fd.DisplayFrame(0)
	if err == nil || !strings.Contains(err.Error(), "Presentation LUT Shape") {
		t.Fatalf("err = %v", err)
	}
}
