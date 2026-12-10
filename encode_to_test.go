package godicom_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/pixels"
)

func wrapWithSyntax(t *testing.T, ds *godicom.Dataset, ts godicom.UID) *godicom.FileDataset {
	t.Helper()
	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), string(ts)); err != nil {
		t.Fatal(err)
	}
	return &godicom.FileDataset{Dataset: ds, FileMeta: meta}
}

// TestEncodeToChangesTheDatasetEncoding covers the native-to-native direction:
// the body is re-encoded under implicit VR, and the receiver keeps its own
// syntax and pixel bytes.
func TestEncodeToChangesTheDatasetEncoding(t *testing.T) {
	ct := coverageCT(t)
	wantPixels, err := ct.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := ct.EncodeTo(&buf, godicom.ImplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeTo: %v", err)
	}
	ds, err := godicom.DecodeDataset(buf.Bytes(), godicom.ImplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataset: %v", err)
	}
	if rows, ok := ds.GetInt(godicom.MustTag("Rows")); !ok || rows != 128 {
		t.Fatalf("Rows = %d, %v", rows, ok)
	}

	if ts, ok := ct.TransferSyntaxUID(); !ok || ts != godicom.ExplicitVRLittleEndian {
		t.Fatalf("the source syntax changed to %q", ts)
	}
	got, err := ct.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, wantPixels) {
		t.Fatal("EncodeTo changed the source pixel data")
	}
}

// TestEncodeToRLERoundTrip goes native -> RLE -> native and checks the pixels
// on both sides of the compressed syntax.
func TestEncodeToRLERoundTrip(t *testing.T) {
	ct := coverageCT(t)
	want, err := ct.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatal(err)
	}

	var enc bytes.Buffer
	if err := ct.EncodeTo(&enc, godicom.RLELossless); err != nil {
		t.Fatalf("EncodeTo(RLE): %v", err)
	}
	if ts, ok := ct.TransferSyntaxUID(); !ok || ts != godicom.ExplicitVRLittleEndian {
		t.Fatalf("the source syntax changed to %q", ts)
	}

	ds, err := godicom.DecodeDataset(enc.Bytes(), godicom.RLELossless)
	if err != nil {
		t.Fatalf("DecodeDataset(RLE): %v", err)
	}
	rle := wrapWithSyntax(t, ds, godicom.RLELossless)
	got, err := rle.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatalf("RLE pixels: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("RLE round trip changed the pixels")
	}

	var back bytes.Buffer
	if err := rle.EncodeTo(&back, godicom.ExplicitVRLittleEndian); err != nil {
		t.Fatalf("EncodeTo(native): %v", err)
	}
	ds2, err := godicom.DecodeDataset(back.Bytes(), godicom.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatalf("DecodeDataset(native): %v", err)
	}
	native := wrapWithSyntax(t, ds2, godicom.ExplicitVRLittleEndian)
	got2, err := native.PixelBytes(pixels.WithRaw(true))
	if err != nil {
		t.Fatalf("native pixels: %v", err)
	}
	if !bytes.Equal(got2, want) {
		t.Fatal("native round trip changed the pixels")
	}
}

// TestEncodeToRefusesBigEndianPixelData covers the one conversion the writer
// cannot make safely: the raw bytes are copied, so a byte-order change has to
// be refused rather than written in the wrong order.
func TestEncodeToRefusesBigEndianPixelData(t *testing.T) {
	ct := coverageCT(t)
	var buf bytes.Buffer
	err := ct.EncodeTo(&buf, godicom.ExplicitVRBigEndian)
	if err == nil || !strings.Contains(err.Error(), "byte order") {
		t.Fatalf("err = %v", err)
	}
}

// TestEncodeToBigEndianWithoutPixels is the other half: without multi-byte
// pixel data, big endian is just another encoding.
func TestEncodeToBigEndianWithoutPixels(t *testing.T) {
	ds := godicom.NewDataset()
	ds.Set(godicom.NewElement(godicom.MustTag("Rows"), godicom.VRUS, uint16(512)))
	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), string(godicom.ExplicitVRLittleEndian)); err != nil {
		t.Fatal(err)
	}
	fd := &godicom.FileDataset{Dataset: ds, FileMeta: meta}

	var buf bytes.Buffer
	if err := fd.EncodeTo(&buf, godicom.ExplicitVRBigEndian); err != nil {
		t.Fatalf("EncodeTo: %v", err)
	}
	// (0028,0010) in big-endian byte order.
	if !bytes.Contains(buf.Bytes(), []byte{0x00, 0x28, 0x00, 0x10}) {
		t.Fatalf("Rows tag is not big endian: % x", buf.Bytes())
	}
}

func TestEncodeToRejectsUnknownSyntax(t *testing.T) {
	ct := coverageCT(t)
	var buf bytes.Buffer
	if err := ct.EncodeTo(&buf, godicom.UID("1.2.3.4.5")); err == nil {
		t.Fatal("expected an error for an unknown transfer syntax")
	}
}
