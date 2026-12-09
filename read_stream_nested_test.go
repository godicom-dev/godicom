package godicom

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// nestedUndefinedDataset builds four levels of undefined-length sequences, each
// item also undefined length, with a value at every level. That is the shape
// that used to make the stream reader copy the whole remainder of the file once
// per level; the tags are distinct so a mismatch names the level it came from.
func nestedUndefinedDataset(trailing *Element) *Dataset {
	level4 := NewDataset()
	level4.IsUndefinedLengthSequenceItem = true
	level4.Set(NewDataElement(MustTag("PatientID"), VRLO, "LEVEL4"))
	level4.Set(NewDataElement(MustTag(0x00409211), VRUS, 0x21FB))

	seq3 := NewSequence([]*Dataset{level4})
	seq3.IsUndefinedLength = true
	level3 := NewDataset()
	level3.IsUndefinedLengthSequenceItem = true
	level3.Set(NewDataElement(MustTag(0x0040A730), VRSQ, seq3))
	level3.Set(NewDataElement(MustTag("SeriesDescription"), VRLO, "LEVEL3"))

	seq2 := NewSequence([]*Dataset{level3})
	seq2.IsUndefinedLength = true
	level2 := NewDataset()
	level2.IsUndefinedLengthSequenceItem = true
	level2.Set(NewDataElement(MustTag(0x00081111), VRSQ, seq2))
	level2.Set(NewDataElement(MustTag("StudyDescription"), VRLO, "LEVEL2"))

	seq1 := NewSequence([]*Dataset{level2})
	seq1.IsUndefinedLength = true

	ds := NewDataset()
	ds.Set(NewDataElement(MustTag(0x00409096), VRSQ, seq1))
	ds.Set(NewDataElement(MustTag("SOPClassUID"), VRUI, CTImageStorage))
	ds.Set(NewDataElement(MustTag("SOPInstanceUID"), VRUI, UID("1.2.826.0.1.3680043.8.498.31")))
	if trailing != nil {
		ds.Set(trailing)
	}
	return ds
}

// writeTempDataset saves ds as a Part 10 file and returns its bytes.
func writeTempDataset(t *testing.T, ds *Dataset) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested.dcm")
	if err := ds.SaveAs(path, &WriteOptions{EnforceFileFormat: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestReadQuadrupleNestedUndefinedSequence checks that walking stops at each
// level's own delimiter: the value inside four nested undefined items, and the
// element that follows the outermost sequence, both have to land where the file
// put them.
func TestReadQuadrupleNestedUndefinedSequence(t *testing.T) {
	t.Parallel()
	after := NewDataElement(MustTag("InstitutionName"), VRLO, "AFTER")
	data := writeTempDataset(t, nestedUndefinedDataset(after))

	ds, err := Read(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatal(err)
	}

	seq1, ok := ds.GetSequence(MustTag(0x00409096))
	if !ok || seq1.Len() != 1 {
		t.Fatalf("level 1: %#v, ok=%t", seq1, ok)
	}
	level2 := seq1.Get(0)
	if got, _ := level2.GetString(MustTag("StudyDescription")); got != "LEVEL2" {
		t.Errorf("StudyDescription = %q, want LEVEL2", got)
	}
	seq2, ok := level2.GetSequence(MustTag(0x00081111))
	if !ok || seq2.Len() != 1 {
		t.Fatalf("level 2: %#v, ok=%t", seq2, ok)
	}
	level3 := seq2.Get(0)
	if got, _ := level3.GetString(MustTag("SeriesDescription")); got != "LEVEL3" {
		t.Errorf("SeriesDescription = %q, want LEVEL3", got)
	}
	seq3, ok := level3.GetSequence(MustTag(0x0040A730))
	if !ok || seq3.Len() != 1 {
		t.Fatalf("level 3: %#v, ok=%t", seq3, ok)
	}
	level4 := seq3.Get(0)
	if got, _ := level4.GetString(MustTag("PatientID")); got != "LEVEL4" {
		t.Errorf("PatientID = %q, want LEVEL4", got)
	}
	if got, ok := level4.GetInt(MustTag(0x00409211)); !ok || got != 0x21FB {
		t.Errorf("RealWorldValueLastValueMapped = %#x, want 0x21FB", got)
	}

	// The element after the sequence is the proof that the parse resumed at the
	// outer delimiter rather than inside one of the nested ones.
	if got, _ := ds.GetString(MustTag("InstitutionName")); got != "AFTER" {
		t.Errorf("InstitutionName = %q, want AFTER", got)
	}
}

// TestNestedUndefinedSequenceReadsEachByteOnce pins the fix this file exists
// for. An undefined-length sequence has no declared end, so the stream reader
// has to walk to its delimiter; doing that by copying to the end of the file
// made every nesting level re-read everything that follows it. Counted in bytes
// off the source rather than in allocations, because those are exact and the
// regression was 3x the file per read, not a few percent.
func TestNestedUndefinedSequenceReadsEachByteOnce(t *testing.T) {
	t.Parallel()
	trailing := NewDataElement(MustTag(0x7FE00010), VROB, bytes.Repeat([]byte{7}, 1<<20))
	data := writeTempDataset(t, nestedUndefinedDataset(trailing))

	c := &countingReaderAt{ra: bytes.NewReader(data), size: int64(len(data))}
	if _, err := Read(c, nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("read %d bytes for a %d byte file (%.2fx)", c.bytes, len(data), float64(c.bytes)/float64(len(data)))
	// One pass is the file itself; the slack covers block reads, which answer a
	// 12-byte header with a 64 KB read. The sequence is under 300 bytes and the
	// payload behind it is 1 MB, so copying to the end of the file instead of
	// to the delimiter costs 2x the file -- measured at 2.06x before the fix,
	// 1.12x after.
	if c.bytes > int64(len(data))*3/2 {
		t.Errorf("read %d bytes for a %d byte file; the nested sequence is being copied more than once",
			c.bytes, len(data))
	}
}
