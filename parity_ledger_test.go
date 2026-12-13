package godicom

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
)

// ignoredPydicomModules are the pydicom modules the domain map does not name,
// each with the reason it does not need a row. The list is the classification:
// a pydicom module added without an entry here or in PARITY.md fails
// TestParityLedgerNamesEveryPydicomModule.
var ignoredPydicomModules = map[string]string{
	"__init__":    "package plumbing, not a domain",
	"_dicom_dict": "generated dictionary; the Tag / standard dictionary row covers it, and godicom generates its own",
	"_version":    "version string",
	"dicomio":     "the DicomIO plumbing behind the File reader / writer rows",
	"env_info":    "environment report for bug reports; no library consumer needs it",
	"errors":      "pydicom's exception classes; godicom returns error values",
	"filebase":    "the FileDataset base class behind the File reader / writer rows",
	"fileutil":    "file-level helpers behind the File reader / writer rows",
	"misc":        "size_in_bytes and friends, covered where they are used",
}

// TestParityLedgerNamesEveryPydicomModule makes the domain map something the
// machine maintains: every module under pydicom/src/pydicom must be named in
// PARITY.md or classified in ignoredPydicomModules, so an upgraded submodule
// that adds a domain fails a test instead of leaving the ledger silently
// incomplete.
func TestParityLedgerNamesEveryPydicomModule(t *testing.T) {
	t.Parallel()

	const dir = "pydicom/src/pydicom"
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is not checked out (git submodule update --init)", dir)
	}
	if err != nil {
		t.Fatal(err)
	}

	src, err := os.ReadFile("PARITY.md")
	if err != nil {
		t.Fatal(err)
	}
	ledger := string(src)

	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".py")
		if e.IsDir() || name == e.Name() || strings.HasPrefix(name, ".") {
			continue // headless directories are packages; the rows that use them name them
		}
		if _, ok := ignoredPydicomModules[name]; ok {
			continue
		}
		word := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
		if !word.MatchString(ledger) {
			t.Errorf("pydicom has src/pydicom/%s.py, PARITY.md does not name it: add a row, or classify it in ignoredPydicomModules", name)
		}
	}
}
