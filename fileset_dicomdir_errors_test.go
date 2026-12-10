package godicom_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/tag"
)

// TestFileSetWriteUsesRootPath covers FileSet.Write, which only writes the
// DICOMDIR into the File-set's own root, and the empty-root refusal.
func TestFileSetWriteUsesRootPath(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	root := t.TempDir()
	fs.RootPath = root
	if err := fs.Write(nil); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "DICOMDIR")); err != nil {
		t.Fatalf("DICOMDIR not written: %v", err)
	}

	fs.RootPath = ""
	err := fs.Write(nil)
	if err == nil || !strings.Contains(err.Error(), "no root path") {
		t.Fatalf("err = %v, want the no-root-path error", err)
	}
}

// TestEncodeDICOMDIRRequiresAUID covers the missing Media Storage SOP Instance
// UID refusal: without it the file meta cannot say which DICOMDIR this is.
func TestEncodeDICOMDIRRequiresAUID(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	fs.UID = ""
	_, err := fs.EncodeDICOMDIR(nil)
	if err == nil || !strings.Contains(err.Error(), "Media Storage SOP Instance UID") {
		t.Fatalf("err = %v", err)
	}
}

// TestEncodeDICOMDIRRejectsALongFileSetID covers the 16-character limit on the
// File-set ID (PS3.10 Section 8.3).
func TestEncodeDICOMDIRRejectsALongFileSetID(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	fs.ID = strings.Repeat("X", 17)
	_, err := fs.EncodeDICOMDIR(nil)
	if err == nil || !strings.Contains(err.Error(), "at most 16") {
		t.Fatalf("err = %v", err)
	}
}

// TestEncodeDICOMDIRWritesTheFileSetID covers both arms of the ID assignment:
// the first encode sets the element, the second finds it already equal.
func TestEncodeDICOMDIRWritesTheFileSetID(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	fs.ID = "AB12"

	data, err := fs.EncodeDICOMDIR(nil)
	if err != nil {
		t.Fatalf("EncodeDICOMDIR: %v", err)
	}
	if _, err := fs.EncodeDICOMDIR(nil); err != nil {
		t.Fatalf("second EncodeDICOMDIR: %v", err)
	}

	path := filepath.Join(t.TempDir(), "DICOMDIR")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := godicom.ReadFile(path, nil)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	got, ok := ds.GetString(tag.FileSetID)
	if !ok || got != "AB12" {
		t.Fatalf("FileSetID = %q, %v; want AB12", got, ok)
	}
}

// TestEncodeDICOMDIRAddsMissingOffsetElements covers a File-set built by hand,
// without the two root offset elements: the encoder adds them rather than
// failing.
func TestEncodeDICOMDIRAddsMissingOffsetElements(t *testing.T) {
	meta := godicom.NewFileMetaDataset()
	meta.Set(godicom.NewElement(tag.MediaStorageSOPClassUID, godicom.VRUI, "1.2.840.10008.1.3.10"))
	meta.Set(godicom.NewElement(tag.MediaStorageSOPInstanceUID, godicom.VRUI, "1.2.3"))
	meta.Set(godicom.NewElement(tag.TransferSyntaxUID, godicom.VRUI, "1.2.840.10008.1.2.1"))

	ds := godicom.NewDataset()
	fs := &godicom.FileSet{
		Dataset: &godicom.FileDataset{Dataset: ds, FileMeta: meta},
		UID:     "1.2.3",
		Tree:    &godicom.RecordNode{},
	}
	if _, err := fs.EncodeDICOMDIR(nil); err != nil {
		t.Fatalf("EncodeDICOMDIR: %v", err)
	}
	if _, ok := ds.Get(tag.OffsetOfTheFirstDirectoryRecordOfTheRootDirectoryEntity); !ok {
		t.Fatal("the first root offset element was not added")
	}
	if _, ok := ds.Get(tag.OffsetOfTheLastDirectoryRecordOfTheRootDirectoryEntity); !ok {
		t.Fatal("the last root offset element was not added")
	}
}

// TestEncodeDICOMDIRSkipsMetaAndRetiredGroupLengths covers the two elements the
// DICOMDIR layout leaves out on purpose: anything in group 2 that is not the
// File Meta group, and the retired group-length elements of PS3.5 Section 7.2.
func TestEncodeDICOMDIRSkipsMetaAndRetiredGroupLengths(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	fs.Dataset.Set(godicom.NewElement(godicom.NewTag(0x0002, 0x0010), godicom.VRUI, "1.2.3"))
	fs.Dataset.Set(godicom.NewElement(godicom.NewTag(0x0008, 0x0000), godicom.VRUL, uint32(0)))

	data, err := fs.EncodeDICOMDIR(nil)
	if err != nil {
		t.Fatalf("EncodeDICOMDIR: %v", err)
	}
	path := filepath.Join(t.TempDir(), "DICOMDIR")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := godicom.ReadFile(path, nil)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if _, ok := ds.Get(godicom.NewTag(0x0002, 0x0010)); ok {
		t.Fatal("a non-meta group 2 element was written into the DICOMDIR")
	}
	if _, ok := ds.Get(godicom.NewTag(0x0008, 0x0000)); ok {
		t.Fatal("a retired group length was written into the DICOMDIR")
	}
}

// TestEncodeDICOMDIRRejectsANonULRecordOffset covers a record whose offset
// element cannot be patched in place: the encoder refuses rather than writing
// the wrong four bytes.
func TestEncodeDICOMDIRRejectsANonULRecordOffset(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	node := fs.Tree.Children[0]
	node.Record.Set(godicom.NewElement(tag.OffsetOfTheNextDirectoryRecord, godicom.VRLO, "0"))

	_, err := fs.EncodeDICOMDIR(nil)
	if err == nil || !strings.Contains(err.Error(), "single 32-bit value") {
		t.Fatalf("err = %v", err)
	}
}

// TestEncodeDICOMDIRWithASpecificCharacterSet covers the charset hand-off: the
// top-level charset element has to reach the records encoded after it.
func TestEncodeDICOMDIRWithASpecificCharacterSet(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	fs.Dataset.Set(godicom.NewElement(tag.SpecificCharacterSet, godicom.VRCS, "ISO_IR 100"))

	data, err := fs.EncodeDICOMDIR(nil)
	if err != nil {
		t.Fatalf("EncodeDICOMDIR: %v", err)
	}
	path := filepath.Join(t.TempDir(), "DICOMDIR")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := godicom.ReadFile(path, nil)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	got, ok := ds.GetString(tag.SpecificCharacterSet)
	if !ok || got != "ISO_IR 100" {
		t.Fatalf("SpecificCharacterSet = %q, %v", got, ok)
	}
}

// TestWriteDICOMDIRToAMissingDirectory covers the failure to create the
// temporary file beside the target.
func TestWriteDICOMDIRToAMissingDirectory(t *testing.T) {
	fs := mustFileSet(t, "DICOMDIR")
	path := filepath.Join(t.TempDir(), "missing", "DICOMDIR")
	if err := fs.WriteDICOMDIR(path, nil); err == nil {
		t.Fatal("expected an error writing into a directory that does not exist")
	}
}

// TestWriteDICOMDIRRefusesANilFileSet covers the nil receiver.
func TestWriteDICOMDIRRefusesANilFileSet(t *testing.T) {
	var fs *godicom.FileSet
	err := fs.WriteDICOMDIR(filepath.Join(t.TempDir(), "DICOMDIR"), nil)
	if err == nil || !strings.Contains(err.Error(), "nil File-set") {
		t.Fatalf("err = %v", err)
	}
}

// TestWriteDICOMDIRThroughASymlink covers the branch that writes through the
// path instead of replacing it: a symlink has to keep pointing at its target.
// Windows needs a privilege to create the link, so it is skipped there.
func TestWriteDICOMDIRThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symlink needs a privilege")
	}

	fs := mustFileSet(t, "DICOMDIR")
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}

	if err := fs.WriteDICOMDIR(link, nil); err != nil {
		t.Fatalf("WriteDICOMDIR: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 132 || string(data[128:132]) != "DICM" {
		t.Fatal("the symlink target does not hold the DICOMDIR")
	}
}
