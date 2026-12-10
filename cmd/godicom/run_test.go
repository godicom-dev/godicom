package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godicom-dev/godicom"
)

func TestRunShowWiring(t *testing.T) {
	path := cliTestFile("MR_small.dcm")

	var out, errOut bytes.Buffer
	if code := runShow([]string{path}, &out, &errOut); code != 0 {
		t.Fatalf("runShow = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "File: ") || !strings.Contains(out.String(), "Elements: ") {
		t.Fatalf("runShow output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "--- File Meta ---") {
		t.Fatalf("runShow should print file meta by default:\n%s", out.String())
	}

	// -no-meta drops the meta group, and -t narrows to one element.
	out.Reset()
	errOut.Reset()
	if code := runShow([]string{"-no-meta", "-t", "PatientName", path}, &out, &errOut); code != 0 {
		t.Fatalf("runShow = %d, stderr:\n%s", code, errOut.String())
	}
	if strings.Contains(out.String(), "--- File Meta ---") {
		t.Fatalf("-no-meta still printed file meta:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Matching elements: 1") {
		t.Fatalf("filter did not narrow the output:\n%s", out.String())
	}

	// -tag is an alias for -t, and both accumulate.
	out.Reset()
	errOut.Reset()
	if code := runShow([]string{"-no-meta", "-t", "PatientName", "-tag", "Rows", path}, &out, &errOut); code != 0 {
		t.Fatalf("runShow = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Matching elements: 2") {
		t.Fatalf("-t and -tag should accumulate:\n%s", out.String())
	}
}

func TestRunShowErrors(t *testing.T) {
	var out, errOut bytes.Buffer

	// No file: the usage line goes to stderr and the exit code is 1.
	if code := runShow(nil, &out, &errOut); code != 1 {
		t.Fatalf("runShow with no file = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	// A bad flag is an error from the flag package, so it returns 2.
	out.Reset()
	errOut.Reset()
	if code := runShow([]string{"-nope"}, &out, &errOut); code != 2 {
		t.Fatalf("runShow with a bad flag = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "flag provided but not defined") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	// An unparsable -t value is rejected before the file is read.
	out.Reset()
	errOut.Reset()
	if code := runShow([]string{"-t", "NotAKeyword", cliTestFile("MR_small.dcm")}, &out, &errOut); code != 1 {
		t.Fatalf("runShow with a bad tag = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	// A missing file is reported, not exited on.
	out.Reset()
	errOut.Reset()
	missing := filepath.Join(t.TempDir(), "missing.dcm")
	if code := runShow([]string{missing}, &out, &errOut); code != 1 {
		t.Fatalf("runShow with a missing file = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}
}

func TestRunDispatch(t *testing.T) {
	path := cliTestFile("MR_small.dcm")
	var out, errOut bytes.Buffer

	if code := run(nil, &out, &errOut); code != 1 {
		t.Fatalf("run with no command = %d, want 1", code)
	}
	if !strings.Contains(out.String(), "Usage:") {
		t.Fatalf("stdout:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"bogus"}, &out, &errOut); code != 1 {
		t.Fatalf("run with an unknown command = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), `unknown command "bogus"`) {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"show", path}, &out, &errOut); code != 0 {
		t.Fatalf("run show = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Elements:") {
		t.Fatalf("stdout:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"read", path}, &out, &errOut); code != 0 {
		t.Fatalf("run read = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Elements:") {
		t.Fatalf("stdout:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"json", path}, &out, &errOut); code != 0 {
		t.Fatalf("run json = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"00100010"`) {
		t.Fatalf("stdout:\n%s", out.String())
	}
}

func TestRunJSON(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runJSON([]string{cliTestFile("MR_small.dcm")}, &out, &errOut); code != 0 {
		t.Fatalf("runJSON = %d, stderr:\n%s", code, errOut.String())
	}

	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if _, ok := doc["00100010"]; !ok {
		t.Fatalf("JSON has no PatientName key:\n%s", out.String())
	}
}

func TestRunJSONErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runJSON(nil, &out, &errOut); code != 1 {
		t.Fatalf("runJSON with no file = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	missing := filepath.Join(t.TempDir(), "missing.dcm")
	if code := runJSON([]string{missing}, &out, &errOut); code != 1 {
		t.Fatalf("runJSON with a missing file = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}
}

func TestRunReadCopyRoundtrip(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "copy.dcm")
	src := cliTestFile("MR_small.dcm")
	var out, errOut bytes.Buffer

	if code := runReadCopy([]string{src, dst}, &out, &errOut); code != 0 {
		t.Fatalf("runReadCopy = %d, stderr:\n%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Read ") || !strings.Contains(out.String(), "Written to ") {
		t.Fatalf("runReadCopy output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Re-read ") {
		t.Fatalf("runReadCopy should re-read what it wrote:\n%s", out.String())
	}

	original, err := godicom.ReadFile(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := godicom.ReadFile(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Len() != original.Len() {
		t.Fatalf("element count %d, want %d", copied.Len(), original.Len())
	}
	name, ok := copied.GetString(godicom.MustTag("PatientName"))
	wantName, _ := original.GetString(godicom.MustTag("PatientName"))
	if !ok || name != wantName {
		t.Fatalf("name %q, want %q", name, wantName)
	}
}

func TestRunReadCopyErrors(t *testing.T) {
	var out, errOut bytes.Buffer

	if code := runReadCopy(nil, &out, &errOut); code != 1 {
		t.Fatalf("runReadCopy with no arguments = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	missing := filepath.Join(t.TempDir(), "missing.dcm")
	if code := runReadCopy([]string{missing, filepath.Join(t.TempDir(), "out.dcm")}, &out, &errOut); code != 1 {
		t.Fatalf("runReadCopy with a missing source = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Read error:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}

	// A destination whose parent directory does not exist reaches the write
	// error: writeFile does not create directories.
	out.Reset()
	errOut.Reset()
	dst := filepath.Join(t.TempDir(), "missing", "out.dcm")
	if code := runReadCopy([]string{cliTestFile("MR_small.dcm"), dst}, &out, &errOut); code != 1 {
		t.Fatalf("runReadCopy into a missing directory = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "Write error:") {
		t.Fatalf("stderr:\n%s", errOut.String())
	}
}
