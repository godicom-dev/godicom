package godicom

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestForceReadRefusesAnUnparsableDataset covers pydicom's no_meta fixture:
// 38 kB that begin with a stray byte. A forced read used to return an empty
// FileDataset with no error, which a caller cannot tell from a valid empty
// dataset; it now says that no element could be parsed.
func TestForceReadRefusesAnUnparsableDataset(t *testing.T) {
	path := filepath.Join("pydicom", "src", "pydicom", "data", "test_files", "no_meta.dcm")
	_, err := ReadFile(path, &ReadOptions{Force: true})
	if err == nil || !strings.Contains(err.Error(), "no data element could be parsed") {
		t.Fatalf("err = %v", err)
	}
}

// TestForceReadAcceptsANoMetaDataset is the other half: a valid dataset with
// no File Meta still reads, so the refusal is about unparsable bytes rather
// than about the missing header.
func TestForceReadAcceptsANoMetaDataset(t *testing.T) {
	path := filepath.Join("pydicom", "src", "pydicom", "data", "test_files", "no_meta_group_length.dcm")
	ds, err := ReadFile(path, &ReadOptions{Force: true})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if ds.Len() == 0 {
		t.Fatal("no elements parsed")
	}
}
