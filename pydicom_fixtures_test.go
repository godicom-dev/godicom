package godicom_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/godicom-dev/godicom"
)

// TestReadEveryPyDicomFixture reads every .dcm in pydicom's test_files and
// walks what parses. The package's own tests pin each feature; this is the
// breadth check: a regression that breaks a whole family of files shows up
// here. A file godicom cannot parse is allowed to fail, because several of
// pydicom's fixtures are malformed on purpose, but a large drop in the parsed
// count is a regression, and a panicking parse is a bug.
func TestReadEveryPyDicomFixture(t *testing.T) {
	dir := filepath.Join("pydicom", "src", "pydicom", "data", "test_files")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("pydicom fixtures not found: %v", err)
	}

	var parsed, empty, refused int
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".dcm" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		ds, err := godicom.ReadFile(path, &godicom.ReadOptions{Force: true})
		if err != nil {
			refused++
			continue
		}
		if ds.Len() == 0 {
			// no_meta.dcm starts with a stray byte and yields nothing even
			// though the file is 38 kB; pydicom's low-level reader refuses it
			// for a missing transfer syntax. An empty dataset is not a panic,
			// but the count of non-empty ones below is what guards breadth.
			empty++
			t.Logf("%s parsed to an empty dataset", entry.Name())
			continue
		}
		parsed++
		// Walking the elements forces deferred values to load and the value
		// readers to run, which is where a bad length would surface as a panic
		// rather than at the parse.
		for _, elem := range ds.Iter() {
			_ = elem.VM()
			_ = elem.ReprValue()
		}
	}
	t.Logf("parsed %d, empty %d, refused %d of the pydicom fixtures", parsed, empty, refused)
	if parsed < 70 {
		t.Fatalf("only %d of the pydicom fixtures produced a dataset; a whole family may be broken", parsed)
	}
}
