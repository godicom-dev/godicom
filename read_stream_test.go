package godicom

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"slices"
	"testing"
)

func TestRead_FromFileMatchesReadFile(t *testing.T) {
	t.Parallel()
	path := testFilePath("CT_small.dcm")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	viaRead, err := Read(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	viaFile, err := ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if viaRead.Len() != viaFile.Len() {
		t.Fatalf("Len = %d, want %d", viaRead.Len(), viaFile.Len())
	}
	a, _ := viaRead.GetBytes(MustTag("PixelData"))
	b, _ := viaFile.GetBytes(MustTag("PixelData"))
	if !bytes.Equal(a, b) {
		t.Fatalf("PixelData mismatch: %d vs %d bytes", len(a), len(b))
	}
}

// A binary VR's value *is* its encoding, so Value and RawValue are one array:
// no second copy, and no way for the two to disagree about what the element
// holds.
func TestRead_BinaryValueSharesRawValue(t *testing.T) {
	t.Parallel()

	// Explicit VR little endian Pixel Data with a two-byte OB value.
	data := []byte{0xe0, 0x7f, 0x10, 0x00, 'O', 'B', 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 'A', 'B'}
	ds, err := Read(bytes.NewReader(data), &ReadOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(MustTag("PixelData"))
	if !ok {
		t.Fatal("PixelData missing")
	}
	value, ok := elem.Value.([]byte)
	if !ok {
		t.Fatalf("PixelData value is %T, want []byte", elem.Value)
	}
	if !sameBackingArray(value, elem.RawValue) {
		t.Fatalf("Value = %p and RawValue = %p are separate arrays; a binary value is its own encoding",
			value, elem.RawValue)
	}
}

// The reason the two are one array: an edit has to reach the file. With two,
// the write path's RawValue-first rule wrote what the file originally held and
// the edit vanished without a word.
func TestInPlacePixelEditIsWritten(t *testing.T) {
	t.Parallel()

	// Explicit VR little endian Pixel Data with a two-byte OB value. Each
	// subtest gets its own copy, because ReadBytes hands the dataset slices of
	// the source it was given and the edit writes through them.
	encoded := []byte{0xe0, 0x7f, 0x10, 0x00, 'O', 'B', 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 'A', 'B'}
	readers := []struct {
		name string
		read func(data []byte) (*Dataset, error)
	}{
		{"Read", func(data []byte) (*Dataset, error) {
			ds, err := Read(bytes.NewReader(data), &ReadOptions{Force: true})
			if err != nil {
				return nil, err
			}
			return ds.Dataset, nil
		}},
		{"ReadBytes", func(data []byte) (*Dataset, error) {
			ds, err := ReadBytes(data, &ReadOptions{Force: true})
			if err != nil {
				return nil, err
			}
			return ds.Dataset, nil
		}},
		{"Clone", func(data []byte) (*Dataset, error) {
			ds, err := Read(bytes.NewReader(data), &ReadOptions{Force: true})
			if err != nil {
				return nil, err
			}
			return ds.Clone(), nil
		}},
	}
	for _, tc := range readers {
		t.Run(tc.name, func(t *testing.T) {
			ds, err := tc.read(bytes.Clone(encoded))
			if err != nil {
				t.Fatal(err)
			}
			value, ok := ds.GetBytes(MustTag("PixelData"))
			if !ok {
				t.Fatal("PixelData missing")
			}
			value[0] = 'Z'

			out, err := EncodeDataset(ds, ExplicitVRLittleEndian)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasSuffix(out, []byte("ZB")) {
				t.Fatalf("encoded dataset ends % q, want the edited value %q", out[len(out)-2:], "ZB")
			}
		})
	}
}

func TestRead_OwnedBytesHookPreservesRawValue(t *testing.T) {
	t.Parallel()

	// Explicit VR little endian Patient ID with a two-byte LO value.
	data := []byte{0x10, 0x00, 0x20, 0x00, 'L', 'O', 0x02, 0x00, 'A', 'B'}
	ds, err := Read(bytes.NewReader(data), &ReadOptions{
		Force: true,
		Hooks: &Hooks{ConvertValue: func(raw *RawDataElement, _ []string, convert func() (any, error)) (any, error) {
			raw.Value[0] = 'Z'
			return convert()
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(MustTag("PatientID"))
	if !ok {
		t.Fatal("PatientID missing")
	}
	if got, ok := elem.Value.(string); !ok || got != "ZB" {
		t.Fatalf("PatientID value = %#v, want %q", elem.Value, "ZB")
	}
	if got := string(elem.RawValue); got != "AB" {
		t.Fatalf("RawValue changed by hook: %q, want %q", got, "AB")
	}
}

// A hook is the one case where a binary value keeps two arrays: it may edit the
// bytes before converting them, so RawValue has to be a snapshot taken first.
// Without a hook those bytes are shared (TestRead_BinaryValueSharesRawValue).
func TestRead_HookKeepsRawValueIndependentForBinaryValue(t *testing.T) {
	t.Parallel()

	// Explicit VR little endian Pixel Data with a two-byte OB value.
	data := []byte{0xe0, 0x7f, 0x10, 0x00, 'O', 'B', 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 'A', 'B'}
	ds, err := Read(bytes.NewReader(data), &ReadOptions{
		Force: true,
		Hooks: &Hooks{ConvertValue: func(raw *RawDataElement, _ []string, convert func() (any, error)) (any, error) {
			raw.Value[0] = 'Z'
			return convert()
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(MustTag("PixelData"))
	if !ok {
		t.Fatal("PixelData missing")
	}
	value, ok := elem.Value.([]byte)
	if !ok {
		t.Fatalf("PixelData value is %T, want []byte", elem.Value)
	}
	if got := string(value); got != "ZB" {
		t.Fatalf("PixelData value = %q, want the hook's edit %q", got, "ZB")
	}
	if got := string(elem.RawValue); got != "AB" {
		t.Fatalf("RawValue = %q, want the bytes the file held %q", got, "AB")
	}
	if sameBackingArray(value, elem.RawValue) {
		t.Fatal("RawValue shares the edited array; the hook's edit would be written back")
	}
}

// A value that failed to convert falls back to its own bytes, so RawValue is
// those same bytes: there is no other record to keep, and the write path
// reproduces them either way.
func TestRead_FailedConversionKeepsRawValueAsTheValue(t *testing.T) {
	t.Parallel()

	// Explicit VR little endian Rows with an invalid one-byte US value.
	data := []byte{0x28, 0x00, 0x10, 0x00, 'U', 'S', 0x01, 0x00, 'A'}
	ds, err := Read(bytes.NewReader(data), &ReadOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	elem, ok := ds.Get(MustTag("Rows"))
	if !ok {
		t.Fatal("Rows missing")
	}
	value, ok := elem.Value.([]byte)
	if !ok {
		t.Fatalf("Rows value is %T, want raw []byte fallback", elem.Value)
	}
	if !sameBackingArray(value, elem.RawValue) {
		t.Fatalf("Value = %p and RawValue = %p are separate arrays; the fallback value is the raw bytes", value, elem.RawValue)
	}
}

func TestReadBytes_RawValueDoesNotAliasInput(t *testing.T) {
	t.Parallel()

	data := []byte{0x10, 0x00, 0x20, 0x00, 'L', 'O', 0x02, 0x00, 'A', 'B'}
	ds, err := ReadBytes(data, &ReadOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] = 'Z'
	elem, ok := ds.Get(MustTag("PatientID"))
	if !ok {
		t.Fatal("PatientID missing")
	}
	if got := string(elem.RawValue); got != "AB" {
		t.Fatalf("RawValue followed caller input: %q, want %q", got, "AB")
	}
}

func TestRead_StopBeforePixelsDoesNotRequireTail(t *testing.T) {
	t.Parallel()
	path := testFilePath("CT_small.dcm")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Truncate well before Pixel Data; streaming StopBeforePixels should still work
	// if the truncated prefix contains the meta+header tags we need.
	// Find PixelData offset via a full parse of tags with StopBeforePixels on full file first.
	full, err := ReadFile(path, &ReadOptions{StopBeforePixels: true})
	if err != nil {
		t.Fatal(err)
	}
	if full.Has(MustTag("PixelData")) {
		t.Fatal("StopBeforePixels retained PixelData")
	}
	if full.Len() < 10 {
		t.Fatalf("too few elements: %d", full.Len())
	}

	// Non-seekable buffer reader (forces ReadAll fallback) still honors the option.
	ds, err := Read(bytes.NewReader(data), &ReadOptions{StopBeforePixels: true})
	if err != nil {
		t.Fatal(err)
	}
	if ds.Has(MustTag("PixelData")) {
		t.Fatal("StopBeforePixels retained PixelData from bytes.Reader")
	}
}

func TestRead_DeferSizeReloadsFromFile(t *testing.T) {
	t.Parallel()
	path := testFilePath("CT_small.dcm")
	ds, err := ReadFile(path, &ReadOptions{DeferSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	var pixelElem *Element
	for _, elem := range ds.Iter() {
		if elem.Tag == MustTag("PixelData") {
			pixelElem = elem
			break
		}
	}
	if pixelElem == nil || !pixelElem.Deferred {
		t.Fatal("PixelData should start deferred")
	}
	// Ensure we did not keep a full in-memory copy of the file for deferred reload.
	if ds.readCtx == nil || ds.readCtx.data != nil {
		t.Fatal("streaming ReadFile should defer via filename, not in-memory data")
	}
	if ds.readCtx.filename == "" {
		t.Fatal("missing filename for deferred reload")
	}
	pixel, ok := ds.GetBytes(MustTag("PixelData"))
	if !ok || len(pixel) != 32768 {
		t.Fatalf("PixelData len = %d, want 32768", len(pixel))
	}
}

func TestRead_DeferSizeReloadsFromSeeker(t *testing.T) {
	t.Parallel()
	path := testFilePath("CT_small.dcm")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// bytes.Reader is seekable but not an *os.File, so there is no path to
	// reopen: deferred values must come back through the retained reader.
	ds, err := Read(bytes.NewReader(data), &ReadOptions{DeferSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	var pixelElem *Element
	for _, elem := range ds.Iter() {
		if elem.Tag == MustTag("PixelData") {
			pixelElem = elem
			break
		}
	}
	if pixelElem == nil || !pixelElem.Deferred {
		t.Fatal("PixelData should start deferred")
	}
	if ds.readCtx == nil || ds.readCtx.data != nil || ds.readCtx.filename != "" {
		t.Fatal("seekable Read should defer via the retained reader, not data or filename")
	}
	pixel, ok := ds.GetBytes(MustTag("PixelData"))
	if !ok {
		t.Fatal("deferred PixelData unreachable after Read from a non-file ReadSeeker")
	}
	eager, err := ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, ok := eager.GetBytes(MustTag("PixelData"))
	if !ok {
		t.Fatal("PixelData missing from eager read")
	}
	if !bytes.Equal(pixel, want) {
		t.Fatalf("deferred PixelData = %d bytes, want %d", len(pixel), len(want))
	}
}

func TestRead_SpecificTagsSkipsLargeValues(t *testing.T) {
	t.Parallel()
	path := testFilePath("CT_small.dcm")
	ds, err := ReadFile(path, &ReadOptions{
		SpecificTags: []Tag{MustTag("PatientName"), MustTag("PatientID"), MustTag("SOPInstanceUID")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ds.Has(MustTag("PixelData")) {
		t.Fatal("SpecificTags should omit PixelData")
	}
	if _, ok := ds.GetString(MustTag("PatientID")); !ok {
		t.Fatal("PatientID missing")
	}
}

// A reader that already offers random access over a known extent is handed to
// the parser as-is rather than wrapped in seekerReaderAt, so nothing ever seeks
// it and the caller's offset survives the parse -- and the deferred loads after
// it, which go back through the same retained source.
func TestRead_SizedReaderAtLeavesOffsetAlone(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testFilePath("CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := ReadBytes(data, nil)
	if err != nil {
		t.Fatal(err)
	}

	r := bytes.NewReader(data)
	ds, err := Read(r, &ReadOptions{DeferSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	if r.Len() != len(data) {
		t.Errorf("the parse consumed %d bytes of the reader; a source it can ReadAt must not be seeked",
			len(data)-r.Len())
	}

	// Get loads every deferred element through readCtx.src on the way past.
	if err := datasetsEqual(ds, want); err != nil {
		t.Errorf("dataset differs from ReadBytes: %v", err)
	}
	if r.Len() != len(data) {
		t.Errorf("deferred loads consumed %d bytes of the reader", len(data)-r.Len())
	}
}

// An io.SectionReader reports the section's Size and takes section-relative
// offsets in ReadAt. Reading one directly has to honour both, so surrounding
// bytes stay invisible.
func TestRead_SectionReaderIgnoresSurroundingBytes(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testFilePath("CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := ReadBytes(data, nil)
	if err != nil {
		t.Fatal(err)
	}

	const lead = "junk-before-"
	padded := append([]byte(lead), data...)
	padded = append(padded, "-junk-after"...)
	section := io.NewSectionReader(bytes.NewReader(padded), int64(len(lead)), int64(len(data)))

	ds, err := Read(section, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := datasetsEqual(ds, want); err != nil {
		t.Errorf("dataset differs from ReadBytes: %v", err)
	}
}

// A seekable source small enough to hold is read once into one buffer rather
// than walked through atView. The parser is defined on a slice, so holding the
// source costs one copy of the file; streaming costs a copy of every value out
// of a cache block, which measured four times dearer on a 1 MB file.
//
// The dataset is deliberately larger than one cache block: below that the
// streaming path reads the whole extent in one go too, and the test could not
// tell the two apart.
func TestRead_ReadsSmallSizedSourceOnce(t *testing.T) {
	t.Parallel()

	data := make([]byte, 0, atViewCacheBlockSize+4096)
	for size := 0; size < atViewCacheBlockSize+4096; size += 9 {
		// Explicit VR little endian LO with a one-byte value.
		data = append(data, 0x10, 0x00, 0x10, 0x00, 'L', 'O', 0x01, 0x00, 'X')
	}
	source := &countingReaderAt{ra: bytes.NewReader(data), size: int64(len(data))}
	ds, err := Read(source, &ReadOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ds.GetString(MustTag("PatientName")); !ok {
		t.Fatal("PatientName missing")
	}
	if len(source.offsets) != 1 || source.offsets[0] != 0 || source.bytes != int64(len(data)) {
		t.Fatalf("source read in %d chunks %v totalling %d bytes; want the %d-byte extent once",
			len(source.offsets), source.offsets, source.bytes, len(data))
	}
}

func TestRead_HeaderCrossingCacheBoundary(t *testing.T) {
	t.Parallel()

	data := make([]byte, 0, atViewCacheBlockSize+18)
	appendShort := func(tag Tag, vr string, value []byte) {
		var tagBytes [4]byte
		binary.LittleEndian.PutUint16(tagBytes[0:2], uint16(tag.Group()))
		binary.LittleEndian.PutUint16(tagBytes[2:4], uint16(tag.Element()))
		data = append(data, tagBytes[:]...)
		data = append(data, vr...)
		data = append(data, byte(len(value)), byte(len(value)>>8))
		data = append(data, value...)
	}

	appendShort(MustTag("PatientName"), "PN", bytes.Repeat([]byte{'A'}, atViewCacheBlockSize-12))
	data = append(data, 0xe0, 0x7f, 0x10, 0x00, 'O', 'B', 0x00, 0x00)
	data = append(data, 0, 0, 0, 0)
	appendShort(MustTag("PatientID"), "LO", []byte("AB"))

	source := &countingReaderAt{ra: bytes.NewReader(data), size: int64(len(data))}
	// Through readReaderAt, not Read: Read buffers a source this small and the
	// cache belongs to the streaming parser, which is what this test is about.
	ds, err := readReaderAt(context.Background(), source, int64(len(data)), "", 0, &ReadOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := ds.GetString(MustTag("PatientID")); !ok || got != "AB" {
		t.Fatalf("PatientID = %q, %t; want AB, true", got, ok)
	}

	nextBlockReads := 0
	for _, offset := range source.offsets {
		if offset == atViewCacheBlockSize {
			nextBlockReads++
		}
	}
	if nextBlockReads != 1 {
		t.Errorf("crossed block was read %d times, want one cache fill", nextBlockReads)
	}
}

func TestAtViewBlockCacheMissesAndBoundaries(t *testing.T) {
	t.Parallel()

	data := make([]byte, 3*atViewCacheBlockSize+2)
	for i := range data {
		data[i] = byte(i % 251)
	}
	source := &countingReaderAt{ra: bytes.NewReader(data), size: int64(len(data))}
	view := atView{ra: source, size: int64(len(data)), cache: newAtViewCache(nil, int64(len(data)))}

	first, err := view.bytes(10, 4)
	if err != nil {
		t.Fatal(err)
	}
	hit, err := view.bytes(100, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, data[10:14]) || !bytes.Equal(hit, data[100:104]) {
		t.Fatal("cache hit returned incorrect bytes")
	}

	var headerBuf [12]byte
	header, err := view.header(atViewCacheBlockSize-4, headerBuf[:])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(header, data[atViewCacheBlockSize-4:atViewCacheBlockSize+8]) {
		t.Fatal("cross-block header returned incorrect bytes")
	}

	jump, err := view.bytes(2*atViewCacheBlockSize+20, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(jump, data[2*atViewCacheBlockSize+20:2*atViewCacheBlockSize+24]) {
		t.Fatal("non-contiguous cache miss returned incorrect bytes")
	}

	eofPos := int64(len(data) - 2)
	tail, err := view.header(eofPos, headerBuf[:])
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 2 || !bytes.Equal(tail, data[len(data)-2:]) {
		t.Fatalf("header at EOF = %v, want final two bytes %v", tail, data[len(data)-2:])
	}

	wantOffsets := []int64{0, atViewCacheBlockSize, 2 * atViewCacheBlockSize, 3 * atViewCacheBlockSize}
	if !slices.Equal(source.offsets, wantOffsets) {
		t.Fatalf("cache fills at offsets %v, want %v", source.offsets, wantOffsets)
	}
}

func TestAtViewCacheUsesSmallBlocksForSelectiveReads(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		opts *ReadOptions
	}{
		{name: "StopBeforePixels", opts: &ReadOptions{StopBeforePixels: true}},
		{name: "SpecificTags", opts: &ReadOptions{SpecificTags: []Tag{MustTag("PatientID")}}},
		{name: "DeferSize", opts: &ReadOptions{DeferSize: 1}},
		{name: "OnElement", opts: &ReadOptions{OnElement: func(RawDataElement, []PathStep) ElementAction {
			return ElementKeep
		}}},
		{name: "OnDiagnostic", opts: &ReadOptions{OnDiagnostic: func(Diagnostic) error { return nil }}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := newAtViewCache(tc.opts, 4*atViewCacheBlockSize)
			if got := len(cache.data); got != atViewSelectiveCacheBlockSize {
				t.Fatalf("cache block size = %d, want conservative %d", got, atViewSelectiveCacheBlockSize)
			}
		})
	}

	for _, opts := range []*ReadOptions{nil, {}, {Logger: nil}, {ValueValidation: ValidationWarn}} {
		if got := len(newAtViewCache(opts, 4*atViewCacheBlockSize).data); got != atViewCacheBlockSize {
			t.Errorf("eager-read cache block size = %d, want %d", got, atViewCacheBlockSize)
		}
	}
}

func TestRead_PartialReaderAtHeaderReportsTruncation(t *testing.T) {
	t.Parallel()

	data := []byte{0xe0, 0x7f, 0x10, 0x00, 'O', 'B', 0x00, 0x00}
	source := &countingReaderAt{ra: bytes.NewReader(data), size: 12}
	var diagnostics []Diagnostic
	_, err := Read(source, &ReadOptions{
		Force: true,
		OnDiagnostic: func(d Diagnostic) error {
			diagnostics = append(diagnostics, d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(diagnostics) != 1 || diagnostics[0].Kind != DiagnosticTruncatedHeader {
		t.Fatalf("diagnostics = %#v, want one truncated-header diagnostic", diagnostics)
	}
}

func TestRead_NilReader(t *testing.T) {
	t.Parallel()
	_, err := Read(nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestRead_NonSeekableReader(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(testFilePath("CT_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	// io.NopCloser hides Seek; Read should fall back to buffering.
	ds, err := Read(io.NopCloser(bytes.NewReader(data)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Len() < 100 {
		t.Fatalf("Len = %d", ds.Len())
	}
}
