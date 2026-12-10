package godicom

import (
	"embed"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/godicom-dev/godicom/pixels"
	"github.com/godicom-dev/godicom/tag"
)

// The eight DICOM well-known color palettes, PS3.6 Annex B. pydicom ships the
// same files and apply_color_lut loads them by name or SOP Instance UID.
//
//go:embed palettes/*.dcm
var wellKnownPaletteFS embed.FS

// wellKnownPaletteUID maps a content label to its SOP Instance UID.
// pydicom.pixels.processing.apply_color_lut swaps the FALL and WINTER names
// relative to this table and to PS3.6; the UID-to-file map in that function
// does not. Names here follow the standard.
var wellKnownPaletteUID = map[string]string{
	"HOT_IRON":       "1.2.840.10008.1.5.1",
	"PET":            "1.2.840.10008.1.5.2",
	"HOT_METAL_BLUE": "1.2.840.10008.1.5.3",
	"PET_20_STEP":    "1.2.840.10008.1.5.4",
	"SPRING":         "1.2.840.10008.1.5.5",
	"SUMMER":         "1.2.840.10008.1.5.6",
	"FALL":           "1.2.840.10008.1.5.7",
	"WINTER":         "1.2.840.10008.1.5.8",
}

var wellKnownPaletteFile = map[string]string{
	"1.2.840.10008.1.5.1": "hotiron.dcm",
	"1.2.840.10008.1.5.2": "pet.dcm",
	"1.2.840.10008.1.5.3": "hotmetalblue.dcm",
	"1.2.840.10008.1.5.4": "pet20step.dcm",
	"1.2.840.10008.1.5.5": "spring.dcm",
	"1.2.840.10008.1.5.6": "summer.dcm",
	"1.2.840.10008.1.5.7": "fall.dcm",
	"1.2.840.10008.1.5.8": "winter.dcm",
}

// ApplyColorLUT maps stored pixel values through a palette color lookup table.
// palette is a well-known content label (HOT_IRON, PET, ...) or its SOP Instance
// UID. When palette is set it supplies the table, which is what pydicom does
// when both a dataset and a palette are passed. When palette is empty, ds must
// carry a Palette Color Lookup Table Module.
//
// An image whose Pixel Presentation is COLOR or MIXED carries the Supplemental
// Palette Color LUT Module (PS3.3 C.7.6.19), which is the same classic LUT
// attributes as the ordinary module, applied to a multi-frame image that
// presents color through them. pydicom refuses that case and asks for a
// greyscale pipeline first; godicom applies the LUT to the stored values,
// whose First Map is what moves the value range onto the entries. The caller
// still owns any rescale or windowing it wants before this call.
//
// Mirrors pydicom.pixels.processing.apply_color_lut otherwise.
//
// It has no frame index, so an enhanced instance is resolved through its shared
// functional group and top level only; use ApplyColorLUTForFrame when each
// frame may name a different palette.
func ApplyColorLUT(arr []float64, ds *FileDataset, palette string) (pixels.PalettePixels, error) {
	return ApplyColorLUTForFrame(arr, ds, -1, palette)
}

// ApplyColorLUTForFrame maps stored pixel values through the palette that
// applies to frameIndex of an enhanced multi-frame instance.
//
// An enhanced palette instance keeps several candidate tables in the Enhanced
// Palette Color Lookup Table Sequence (0028,140B) and names the one for a frame
// with Palette Color Lookup Table UID (0028,1199) in the frame's functional
// groups. pydicom has no equivalent -- it only reads the classic top-level
// module -- so this is a decision, not a port. A negative frameIndex asks for
// the shared group and top level only. Passing an explicit palette still wins:
// it loads a well-known table and ignores the dataset, as pydicom does.
func ApplyColorLUTForFrame(arr []float64, ds *FileDataset, frameIndex int, palette string) (pixels.PalettePixels, error) {
	if ds == nil && palette == "" {
		return pixels.PalettePixels{}, fmt.Errorf("godicom: either a dataset or a palette is required")
	}
	if palette != "" {
		loaded, err := readWellKnownPalette(palette)
		if err != nil {
			return pixels.PalettePixels{}, err
		}
		ds = loaded
		frameIndex = -1
	}
	lut, err := ds.colorLUTForFrame(frameIndex)
	if err != nil {
		return pixels.PalettePixels{}, err
	}
	out, err := pixels.ApplyColorLUT(arr, lut)
	if err != nil {
		return pixels.PalettePixels{}, err
	}
	return out, nil
}

// colorLUTForFrame resolves the palette for one frame. When the instance has an
// Enhanced Palette Color Lookup Table Sequence, the frame's UID must name one
// of its items; otherwise the classic top-level module is used.
func (fd *FileDataset) colorLUTForFrame(frameIndex int) (pixels.ColorLUT, error) {
	if fd == nil || fd.Dataset == nil {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: either a dataset or a palette is required")
	}
	g, err := fd.functionalGroupsFor(frameIndex)
	if err != nil {
		return pixels.ColorLUT{}, err
	}
	// Some writers put the table inline in a functional group item instead of
	// naming one in the enhanced sequence. It is the most specific source.
	for _, item := range []*Dataset{g.perFrame, g.shared} {
		if item == nil {
			continue
		}
		if _, ok := item.Get(tag.RedPaletteColorLookupTableDescriptor); ok {
			return colorLUTFromDataset(fd, item)
		}
	}
	seq, hasEnhanced := g.enhancedPalette()
	if !hasEnhanced {
		return colorLUTFromDataset(fd, fd.Dataset)
	}
	want, ok := g.paletteUID()
	if !ok {
		return pixels.ColorLUT{}, fmt.Errorf(
			"godicom: frame %d does not name a Palette Color Lookup Table UID", frameIndex)
	}
	for i := 0; i < seq.Len(); i++ {
		item := seq.Get(i)
		if item == nil {
			continue
		}
		if uid, ok := item.GetString(tag.PaletteColorLookupTableUID); ok && strings.TrimSpace(uid) == want {
			return colorLUTFromDataset(fd, item)
		}
	}
	return pixels.ColorLUT{}, fmt.Errorf(
		"godicom: no Enhanced Palette Color Lookup Table matches UID %q", want)
}

func readWellKnownPalette(nameOrUID string) (*FileDataset, error) {
	uid := nameOrUID
	if !looksLikeUID(nameOrUID) {
		mapped, ok := wellKnownPaletteUID[nameOrUID]
		if !ok {
			return nil, fmt.Errorf("godicom: unknown palette '%s'", nameOrUID)
		}
		uid = mapped
	}
	file, ok := wellKnownPaletteFile[uid]
	if !ok {
		return nil, fmt.Errorf("godicom: unknown palette '%s'", nameOrUID)
	}
	b, err := wellKnownPaletteFS.ReadFile("palettes/" + file)
	if err != nil {
		return nil, fmt.Errorf("godicom: unknown palette '%s'", nameOrUID)
	}
	ds, err := ReadBytes(b, nil)
	if err != nil {
		return nil, err
	}
	return ds, nil
}

func looksLikeUID(s string) bool {
	if s == "" || !strings.Contains(s, ".") {
		return false
	}
	for _, r := range s {
		if r != '.' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func (fd *FileDataset) colorLUT() (pixels.ColorLUT, error) {
	if fd == nil {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: either a dataset or a palette is required")
	}
	return colorLUTFromDataset(fd, fd.Dataset)
}

// colorLUTFromDataset builds a table from whichever dataset holds the Palette
// Color Lookup Table Module: the file dataset top level for a classic image,
// or one item of the Enhanced Palette Color Lookup Table Sequence. fd is still
// needed for the transfer syntax that decides segmented-LUT byte order.
func colorLUTFromDataset(fd *FileDataset, d *Dataset) (pixels.ColorLUT, error) {
	if fd == nil || d == nil {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: either a dataset or a palette is required")
	}
	descElem, ok := d.Get(tag.RedPaletteColorLookupTableDescriptor)
	if !ok || descElem == nil {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: No suitable Palette Color Lookup Table Module found")
	}
	desc, ok := intSliceFromValue(descElem.Value)
	if !ok || len(desc) < 3 {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: No suitable Palette Color Lookup Table Module found")
	}
	nrEntries := desc[0]
	if nrEntries == 0 {
		nrEntries = 1 << 16
	}
	firstMap := desc[1]
	nominal := desc[2]
	if nominal%8 != 0 {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: the size of the LUT entries must be 8 or 16-bit, not %d-bit", nominal)
	}

	if raw, ok := paletteBytesFromDataset(d, tag.RedPaletteColorLookupTableData); ok {
		return directColorLUTFromDataset(d, raw, nrEntries, firstMap, nominal)
	}
	if raw, ok := paletteBytesFromDataset(d, tag.SegmentedRedPaletteColorLookupTableData); ok {
		return segmentedColorLUTFromDataset(fd, d, raw, nrEntries, firstMap, nominal)
	}
	return pixels.ColorLUT{}, fmt.Errorf("godicom: No suitable Palette Color Lookup Table Module found")
}

func directColorLUTFromDataset(d *Dataset, red []byte, nrEntries, firstMap, nominal int) (pixels.ColorLUT, error) {
	actual := float64(len(red)) / float64(nrEntries) * 8
	if actual != 8 && actual != 16 {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: the bit depth of the LUT data '%.1f' is invalid (only 8 or 16 bits per entry allowed)", actual)
	}
	byteDepth := int(actual) / 8
	channels := []struct {
		tg   tag.Tag
		need bool
	}{
		{tag.RedPaletteColorLookupTableData, true},
		{tag.GreenPaletteColorLookupTableData, true},
		{tag.BluePaletteColorLookupTableData, true},
		{tag.AlphaPaletteColorLookupTableData, false},
	}
	tables := make([][]uint16, 0, 4)
	for _, ch := range channels {
		raw, ok := paletteBytesFromDataset(d, ch.tg)
		if !ok {
			if ch.need {
				return pixels.ColorLUT{}, fmt.Errorf("godicom: No suitable Palette Color Lookup Table Module found")
			}
			continue
		}
		tables = append(tables, unpackPaletteBytes(raw, byteDepth))
	}
	if !sameLUTLength(tables) {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: LUT data must be the same length")
	}
	_ = nominal
	return pixels.ColorLUT{
		FirstMap:  firstMap,
		NrEntries: nrEntries,
		Bits:      int(actual),
		Tables:    tables,
	}, nil
}

func segmentedColorLUTFromDataset(fd *FileDataset, d *Dataset, red []byte, nrEntries, firstMap, nominal int) (pixels.ColorLUT, error) {
	if nominal != 8 && nominal != 16 {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: the bit depth of the LUT data '%.1f' is invalid (only 8 or 16 bits per entry allowed)", float64(nominal))
	}
	little, err := fd.segmentEndian()
	if err != nil {
		return pixels.ColorLUT{}, err
	}
	channels := []struct {
		tg   tag.Tag
		need bool
	}{
		{tag.SegmentedRedPaletteColorLookupTableData, true},
		{tag.SegmentedGreenPaletteColorLookupTableData, true},
		{tag.SegmentedBluePaletteColorLookupTableData, true},
		{tag.SegmentedAlphaPaletteColorLookupTableData, false},
	}
	tables := make([][]uint16, 0, 4)
	for _, ch := range channels {
		raw, ok := paletteBytesFromDataset(d, ch.tg)
		if !ok {
			if ch.need {
				return pixels.ColorLUT{}, fmt.Errorf("godicom: No suitable Palette Color Lookup Table Module found")
			}
			continue
		}
		words, err := unpackSegmentWords(raw, nominal, little)
		if err != nil {
			return pixels.ColorLUT{}, err
		}
		expanded, err := pixels.ExpandSegmentedLUT(words, nominal, little, 0, 0)
		if err != nil {
			return pixels.ColorLUT{}, err
		}
		table := make([]uint16, len(expanded))
		for i, v := range expanded {
			table[i] = uint16(v)
		}
		tables = append(tables, table)
	}
	if !sameLUTLength(tables) {
		return pixels.ColorLUT{}, fmt.Errorf("godicom: LUT data must be the same length")
	}
	_ = red
	return pixels.ColorLUT{
		FirstMap:  firstMap,
		NrEntries: nrEntries,
		Bits:      nominal,
		Tables:    tables,
	}, nil
}

func (fd *FileDataset) segmentEndian() (bool, error) {
	if fd == nil {
		return false, fmt.Errorf("godicom: unable to determine the endianness of the dataset, please set an appropriate Transfer Syntax UID in FileDataset.FileMeta")
	}
	if fd.FileMeta != nil {
		if ts, ok := fd.TransferSyntaxUID(); ok && ts != "" {
			return ts.IsLittleEndian(), nil
		}
	}
	if fd.Dataset == nil {
		return false, fmt.Errorf("godicom: unable to determine the endianness of the dataset, please set an appropriate Transfer Syntax UID in FileDataset.FileMeta")
	}
	return fd.originalEnc.IsLittleEndian, nil
}

func (fd *FileDataset) paletteBytes(tg tag.Tag) ([]byte, bool) {
	if fd == nil {
		return nil, false
	}
	return paletteBytesFromDataset(fd.Dataset, tg)
}

func paletteBytesFromDataset(d *Dataset, tg tag.Tag) ([]byte, bool) {
	if d == nil {
		return nil, false
	}
	elem, ok := d.Get(tg)
	if !ok || elem == nil {
		return nil, false
	}
	b, ok := elem.Value.([]byte)
	if !ok || len(b) == 0 {
		return nil, false
	}
	return b, true
}

func unpackPaletteBytes(b []byte, byteDepth int) []uint16 {
	n := len(b) / byteDepth
	out := make([]uint16, n)
	if byteDepth == 1 {
		for i := 0; i < n; i++ {
			out[i] = uint16(b[i])
		}
		return out
	}
	for i := 0; i < n; i++ {
		out[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
	}
	return out
}

func unpackSegmentWords(b []byte, bits int, little bool) ([]int, error) {
	if bits == 8 {
		out := make([]int, len(b))
		for i, v := range b {
			out[i] = int(v)
		}
		return out, nil
	}
	if len(b)%2 != 0 {
		return nil, fmt.Errorf("godicom: segmented palette LUT data length %d is not a multiple of 2", len(b))
	}
	order := binary.ByteOrder(binary.LittleEndian)
	if !little {
		order = binary.BigEndian
	}
	out := make([]int, len(b)/2)
	for i := range out {
		out[i] = int(order.Uint16(b[i*2 : i*2+2]))
	}
	return out, nil
}

func sameLUTLength(tables [][]uint16) bool {
	if len(tables) == 0 {
		return false
	}
	n := len(tables[0])
	for _, table := range tables[1:] {
		if len(table) != n {
			return false
		}
	}
	return true
}

// intSliceFromValue reads a value that holds integers as a slice of int, in
// order. It is the palette path's one reader of "however many integers this is".
//
// A MultiValue[T] is read through the container interface rather than by listing
// the instantiations: the list here had int, int64, uint64 and uint16 but no
// MultiValue[any], which is the shape a dicomjson decode produces, and no case
// for any T it had not seen.
func intSliceFromValue(v any) ([]int, bool) {
	if mv, ok := asMultiValue(v); ok {
		out := make([]int, mv.Len())
		for i := range out {
			n, ok := asInt(mv.item(i))
			if !ok {
				return nil, false
			}
			out[i] = n
		}
		return out, true
	}
	switch x := v.(type) {
	case []int:
		return x, true
	case []int64:
		return intsFrom64(x), true
	case []uint64:
		return intsFromU64(x), true
	case []uint16:
		out := make([]int, len(x))
		for i, n := range x {
			out[i] = int(n)
		}
		return out, true
	}
	if n, ok := asInt(v); ok {
		return []int{n}, true
	}
	return nil, false
}

func intsFrom64(v []int64) []int {
	out := make([]int, len(v))
	for i, n := range v {
		out[i] = int(n)
	}
	return out
}

func intsFromU64(v []uint64) []int {
	out := make([]int, len(v))
	for i, n := range v {
		out[i] = int(n)
	}
	return out
}
