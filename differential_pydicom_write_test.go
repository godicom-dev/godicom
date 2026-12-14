package godicom

// Differential writing against pydicom, the other half of
// TestDifferentialPydicomDecode: each fixture is read, re-encoded as Explicit
// VR Little Endian, and decoded by the *other* library. What the reference
// reader sees must match what it saw in the original file, and the same for
// godicom reading pydicom's output. That is the consumer's round trip, and it
// does not require the two writers' bytes to be identical — only that neither
// loses or changes a value the other can see.
//
// A fixture whose transfer syntax is compressed is skipped: re-encoding an
// encapsulated pixel value into a native syntax is transcoding, which neither
// writer is asked to do here.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godicom-dev/godicom/uid"
)

const diffWriteScript = `
import json, sys, hashlib, struct, os
sys.path.insert(0, sys.argv[1])
import pydicom
from pydicom import config
from pydicom.filebase import DicomBytesIO
from pydicom.filereader import read_dataset
from pydicom.filewriter import write_dataset
from pydicom.multival import MultiValue

# The write comparison is about writers, so the reader policies the decode
# test documents are levelled here: an explicit UN stays UN on both sides.
config.replace_un_with_known_vr = False

def dump(ds):
    out = []
    for e in sorted(ds, key=lambda x: x.tag):
        vr = str(e.VR)
        if vr == "SQ":
            out.append({"tag": "%08X" % e.tag, "vr": "SQ",
                        "items": [dump(item) for item in e.value]})
        else:
            out.append({"tag": "%08X" % e.tag, "vr": vr, "value": value(vr, e.value)})
    return out

def value(vr, v):
    if isinstance(v, MultiValue):
        return "\\".join(scalar(vr, x) for x in v)
    return scalar(vr, v)

def scalar(vr, v):
    if v is None:
        return ""
    if vr in {"OB", "OW", "OF", "OD", "OL", "OV", "UN"}:
        return hashlib.sha256(bytes(v)).hexdigest()
    if vr == "FL":
        return struct.pack("<f", float(v)).hex()
    if vr == "FD":
        return struct.pack("<d", float(v)).hex()
    return str(v)

paths = json.load(open(sys.argv[2]))
outdir = sys.argv[3]
res = {}
for i, p in enumerate(paths):
    r = {}
    try:
        ds = pydicom.dcmread(p)
        if ds.file_meta.TransferSyntaxUID.is_compressed:
            r["skipped"] = "compressed transfer syntax"
        else:
            fp = DicomBytesIO()
            fp.is_implicit_VR = False
            fp.is_little_endian = True
            write_dataset(fp, ds)
            data = fp.getvalue()
            open("%s/%d.py.bin" % (outdir, i), "wb").write(data)
            r["py_write_len"] = len(data)
            r["py_write_sha"] = hashlib.sha256(data).hexdigest()
            r["orig"] = dump(ds)

        gobin = "%s/%d.go.bin" % (outdir, i)
        if os.path.exists(gobin):
            fp = DicomBytesIO(open(gobin, "rb").read())
            fp.is_implicit_VR = False
            fp.is_little_endian = True
            r["go_read"] = dump(read_dataset(fp, False, True))
        else:
            r["go_read_error"] = "godicom wrote no bytes"
    except Exception as exc:
        r["error"] = type(exc).__name__ + ": " + str(exc)
    res[p] = r
print("DIFF_JSON", json.dumps(res), flush=True)
`

// diffWriteAllowedExact lists elements this test skips because the two
// writers disagree by policy, not by losing data. It is separate from the
// decode test's map so the read comparison stays strict.
var diffWriteAllowedExact = map[string]string{
	"pydicom/src/pydicom/data/test_files/nested_priv_SQ.dcm:00010002": "the fixture holds an odd-length UN value (9 bytes, non-conformant); godicom pads it to an even length on write as PS3.5 6.2 requires, pydicom re-emits the odd length it read",
}

// dropWriteAllowed removes elements the two writers are known to disagree on,
// recursively, so the rest of the fixture still compares.
func dropWriteAllowed(path string, elems []diffElem) []diffElem {
	path = filepath.ToSlash(path)
	out := make([]diffElem, 0, len(elems))
	for _, e := range elems {
		if _, ok := diffWriteAllowedExact[path+":"+e.Tag]; ok {
			continue
		}
		if len(e.Items) > 0 {
			items := make([][]diffElem, len(e.Items))
			for i, item := range e.Items {
				items[i] = dropWriteAllowed(path, item)
			}
			e.Items = items
		}
		out = append(out, e)
	}
	return out
}

// countWriteAllowed counts the elements dropWriteAllowed would remove.
func countWriteAllowed(path string, elems []diffElem) int {
	path = filepath.ToSlash(path)
	n := 0
	for _, e := range elems {
		if _, ok := diffWriteAllowedExact[path+":"+e.Tag]; ok {
			n++
			continue
		}
		for _, item := range e.Items {
			n += countWriteAllowed(path, item)
		}
	}
	return n
}

// diffWriteResult is the Python side's report for one fixture.
type diffWriteResult struct {
	Elements   []diffElem `json:"orig"`
	GoRead     []diffElem `json:"go_read"`
	GoReadErr  string     `json:"go_read_error"`
	Error      string     `json:"error"`
	Skipped    string     `json:"skipped"`
	PyWriteLen int        `json:"py_write_len"`
	PyWriteSHA string     `json:"py_write_sha"`
}

func TestDifferentialPydicomWrite(t *testing.T) {
	t.Parallel()

	files, err := dcmFixtures("pydicom/src/pydicom/data")
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("pydicom/src/pydicom/data is not checked out (git submodule update --init)")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skip("no fixtures")
	}

	outDir := t.TempDir()
	type goSide struct {
		elements []diffElem
		err      string
		skipped  bool
	}
	goDumps := make(map[string]goSide, len(files))
	for i, path := range files {
		ds, err := ReadFile(path, nil)
		if err != nil {
			goDumps[path] = goSide{err: err.Error()}
			continue
		}
		if ts, ok := transferSyntax(ds); ok && ts.IsCompressed() {
			goDumps[path] = goSide{skipped: true}
			continue
		}
		encoded, err := ds.Encode(uid.ExplicitVRLittleEndian)
		if err != nil {
			goDumps[path] = goSide{err: "encode: " + err.Error()}
			continue
		}
		name := fmt.Sprintf("%s/%d.go.bin", outDir, i)
		if err := os.WriteFile(name, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		goDumps[path] = goSide{elements: dumpDataset(ds.Dataset)}
	}

	py := pydicomPython(t)
	listJSON, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	listPath := filepath.Join(outDir, "files.json")
	if err := os.WriteFile(listPath, listJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-I", "-c", diffWriteScript,
		"pydicom/src", listPath, outDir).CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
	var reference map[string]diffWriteResult
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "DIFF_JSON ")
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(rest), &reference); err != nil {
			t.Fatalf("decode pydicom write report: %v", err)
		}
	}
	if reference == nil {
		t.Fatalf("no JSON in pydicom output:\n%s", out)
	}

	var (
		compared, withDiffs, failed int
		allowedTotal                int
		writeAllowedTotal           int
		report                      []string
	)
	for i, path := range files {
		ref, ok := reference[path]
		if !ok {
			t.Errorf("pydicom produced no entry for %s", path)
			continue
		}
		side := goDumps[path]
		switch {
		case ref.Error != "":
			continue // the fixture is pydicom's problem, not godicom's
		case ref.Skipped != "":
			continue
		case side.skipped:
			continue
		case side.err != "":
			failed++
			report = append(report, fmt.Sprintf("%s: godicom %s, pydicom reconciled it", path, side.err))
			continue
		case ref.GoReadErr != "":
			failed++
			report = append(report, fmt.Sprintf("%s: pydicom cannot read godicom's bytes: %s", path, ref.GoReadErr))
			continue
		}

		compared++
		writeAllowedTotal += countWriteAllowed(path, ref.Elements)
		// Group length elements (gggg,0000) are optional in PS3.5 and carry no
		// data, and neither writer emits them; a round trip therefore loses
		// the ones an original file contains, and comparing them would shift
		// every later element by one. Dropping them from both sides keeps the
		// comparison about values.
		wantOrig := dropWriteAllowed(path, dropGroupLengths(ref.Elements))
		// godicom writes, pydicom reads: what the reference sees must be
		// what it saw in the original file.
		allowedCount := 0
		diffs := compareDumps(path, wantOrig, dropWriteAllowed(path, dropGroupLengths(ref.GoRead)), "", &allowedCount)
		allowedTotal += allowedCount
		if len(diffs) > 0 {
			withDiffs++
			report = append(report, fmt.Sprintf("%s: godicom's output, read by pydicom: %d differences", path, len(diffs)))
			report = append(report, diffs[:min(len(diffs), 5)]...)
		}

		// pydicom writes, godicom reads.
		pyBytes, err := os.ReadFile(fmt.Sprintf("%s/%d.py.bin", outDir, i))
		if err != nil {
			t.Fatalf("%s: read pydicom output: %v", path, err)
		}
		var sum string
		if n := sha256.Sum256(pyBytes); len(pyBytes) > 0 {
			sum = hex.EncodeToString(n[:])
		}
		if ref.PyWriteLen != len(pyBytes) || (sum != "" && ref.PyWriteSHA != sum) {
			t.Errorf("%s: pydicom's report disagrees with its own bytes", path)
		}
		pyGo, err := DecodeDataset(pyBytes, uid.ExplicitVRLittleEndian)
		if err != nil {
			failed++
			report = append(report, fmt.Sprintf("%s: godicom cannot read pydicom's bytes: %v", path, err))
			continue
		}
		allowedCount = 0
		diffs = compareDumps(path, dropWriteAllowed(path, dropGroupLengths(side.elements)), dropWriteAllowed(path, dropGroupLengths(dumpDataset(pyGo))), "", &allowedCount)
		allowedTotal += allowedCount
		if len(diffs) > 0 {
			withDiffs++
			report = append(report, fmt.Sprintf("%s: pydicom's output, read by godicom: %d differences", path, len(diffs)))
			report = append(report, diffs[:min(len(diffs), 5)]...)
		}
	}

	if withDiffs > 0 || failed > 0 {
		t.Errorf("round-tripped %d fixtures: %d differ, %d could not be read\n%s",
			compared, withDiffs, failed, strings.Join(report, "\n"))
	}
	t.Logf("round-tripped %d fixtures; %d differences allowed by a documented read policy, %d elements skipped by a documented writer policy",
		compared, allowedTotal, writeAllowedTotal)
}

// dropGroupLengths removes (gggg,0000) elements, recursively, for a round-trip
// comparison: they are optional in PS3.5, carry no data, and neither writer
// emits them.
func dropGroupLengths(elems []diffElem) []diffElem {
	out := make([]diffElem, 0, len(elems))
	for _, e := range elems {
		if len(e.Tag) == 8 && e.Tag[4:] == "0000" {
			continue
		}
		if len(e.Items) > 0 {
			items := make([][]diffElem, len(e.Items))
			for i, item := range e.Items {
				items[i] = dropGroupLengths(item)
			}
			e.Items = items
		}
		out = append(out, e)
	}
	return out
}

// dcmFixtures collects every .dcm under dir.
func dcmFixtures(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".dcm") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	return files, err
}

// transferSyntax returns the fixture's declared transfer syntax.
func transferSyntax(ds *FileDataset) (uid.UID, bool) {
	if ds.FileMeta == nil {
		return "", false
	}
	e, ok := ds.FileMeta.Get(MustTag("TransferSyntaxUID"))
	if !ok {
		return "", false
	}
	switch v := e.Value.(type) {
	case uid.UID:
		return v, true
	case string:
		return uid.UID(v), true
	default:
		return "", false
	}
}
