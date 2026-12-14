package godicom

// Differential writing against pydicom, the other half of
// TestDifferentialPydicomDecode: each fixture is read, re-encoded in each
// native transfer syntax, and both writers' bytes are decoded by the same
// reader.
//
// The reader is held constant per comparison, which is what makes this a
// writer test:
//
//   - pydicom reads godicom's bytes and its own bytes, and the two dumps must
//     agree;
//   - godicom reads pydicom's bytes and its own bytes, and the two dumps must
//     agree.
//
// The decode test already proves each reader sees the original file
// correctly, so a difference here means one writer produced bytes its
// counterpart reads differently. Holding the reader constant also keeps
// implicit VR out of the comparison as a false positive: a reader that infers
// OW for Pixel Data infers it from either writer's bytes.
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

// diffWriteTarget is one native transfer syntax both writers can emit.
type diffWriteTarget struct {
	name string
	uid  uid.UID
}

var diffWriteTargets = []diffWriteTarget{
	{"implicit-le", uid.ImplicitVRLittleEndian},
	{"explicit-le", uid.ExplicitVRLittleEndian},
	{"explicit-be", uid.ExplicitVRBigEndian},
	{"deflated-le", uid.DeflatedExplicitVRLittleEndian},
}

const diffWriteScript = `
import json, sys, hashlib, struct, os, zlib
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

# (name, uid, is_implicit, is_little_endian, deflated)
TARGETS = [
    ("implicit-le", "1.2.840.10008.1.2", True, True, False),
    ("explicit-le", "1.2.840.10008.1.2.1", False, True, False),
    ("explicit-be", "1.2.840.10008.1.2.2", False, False, False),
    ("deflated-le", "1.2.840.10008.1.2.1.99", False, True, True),
]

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

def read_go(path, implicit, little, deflated):
    data = open(path, "rb").read()
    if deflated:
        # DICOM's deflated syntax is a raw deflate stream (RFC 1951), which is
        # what compress/flate writes; -MAX_WBITS selects it on the zlib side.
        data = zlib.decompress(data, -zlib.MAX_WBITS)
    fp = DicomBytesIO(data)
    fp.is_implicit_VR = implicit
    fp.is_little_endian = little
    return read_dataset(fp, implicit, little)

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
            r["orig"] = dump(ds)
            r["targets"] = []
            for ti, (name, ts, implicit, little, deflated) in enumerate(TARGETS):
                t = {}
                gobin = "%s/%d.%d.go.bin" % (outdir, i, ti)
                if not os.path.exists(gobin):
                    t["go_read_error"] = "godicom wrote no bytes"
                else:
                    try:
                        t["go_read"] = dump(read_go(gobin, implicit, little, deflated))
                    except Exception as exc:
                        t["go_read_error"] = type(exc).__name__ + ": " + str(exc)

                fp = DicomBytesIO()
                fp.is_implicit_VR = implicit
                fp.is_little_endian = little
                write_dataset(fp, ds)
                data = fp.getvalue()
                if deflated:
                    c = zlib.compressobj(wbits=-zlib.MAX_WBITS)
                    data = c.compress(data) + c.flush()
                open("%s/%d.%d.py.bin" % (outdir, i, ti), "wb").write(data)
                t["py_self"] = dump(read_dataset(
                    DicomBytesIO(zlib.decompress(data, -zlib.MAX_WBITS) if deflated else data),
                    implicit, little))
                t["py_write_len"] = len(data)
                t["py_write_sha"] = hashlib.sha256(data).hexdigest()
                r["targets"].append(t)
    except Exception as exc:
        r["error"] = type(exc).__name__ + ": " + str(exc)
    res[p] = r
print("DIFF_JSON", json.dumps(res), flush=True)
`

// diffWriteTargetResult is the Python side's report for one syntax of one
// fixture.
type diffWriteTargetResult struct {
	GoRead     []diffElem `json:"go_read"`
	GoReadErr  string     `json:"go_read_error"`
	PySelf     []diffElem `json:"py_self"`
	PyWriteLen int        `json:"py_write_len"`
	PyWriteSHA string     `json:"py_write_sha"`
}

// diffWriteResult is the Python side's report for one fixture.
type diffWriteResult struct {
	Elements []diffElem              `json:"orig"`
	Targets  []diffWriteTargetResult `json:"targets"`
	Error    string                  `json:"error"`
	Skipped  string                  `json:"skipped"`
}

// diffWriteEncoded is what godicom managed to emit for one target syntax.
type diffWriteEncoded struct {
	ok  bool
	err string
}

// diffWriteAllowedExact lists elements this test skips because the two
// writers disagree by policy, not by losing data. It is separate from the
// decode test's map so the read comparison stays strict.
var diffWriteAllowedExact = map[string]string{
	"pydicom/src/pydicom/data/test_files/nested_priv_SQ.dcm:00010002": "the fixture holds an odd-length UN value (9 bytes, non-conformant); godicom pads it to an even length on write as PS3.5 6.2 requires, pydicom re-emits the odd length it read",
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
		orig    []diffElem
		encoded []diffWriteEncoded
		skipped bool
		err     string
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
		side := goSide{
			orig:    dumpDataset(ds.Dataset),
			encoded: make([]diffWriteEncoded, len(diffWriteTargets)),
		}
		for ti, target := range diffWriteTargets {
			encoded, err := ds.Encode(target.uid)
			if err != nil {
				side.encoded[ti].err = err.Error()
				continue
			}
			name := fmt.Sprintf("%s/%d.%d.go.bin", outDir, i, ti)
			if err := os.WriteFile(name, encoded, 0o600); err != nil {
				t.Fatal(err)
			}
			side.encoded[ti].ok = true
		}
		goDumps[path] = side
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
		perTarget                   = make(map[string]int, len(diffWriteTargets))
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
		}
		if len(ref.Targets) != len(diffWriteTargets) {
			t.Errorf("%s: pydicom reported %d syntaxes, want %d", path, len(ref.Targets), len(diffWriteTargets))
			continue
		}

		writeAllowedTotal += countWriteAllowed(path, ref.Elements)
		// Group length elements (gggg,0000) are optional in PS3.5 and carry no
		// data, and a writer need not emit them; dropping them from both sides
		// of each comparison keeps it about values.

		compared++
		for ti, target := range diffWriteTargets {
			tref := ref.Targets[ti]
			if !side.encoded[ti].ok {
				failed++
				report = append(report, fmt.Sprintf("%s [%s]: godicom %s", path, target.name, side.encoded[ti].err))
				continue
			}
			if tref.GoReadErr != "" {
				failed++
				report = append(report, fmt.Sprintf("%s [%s]: pydicom cannot read godicom's bytes: %s", path, target.name, tref.GoReadErr))
				continue
			}
			perTarget[target.name]++

			// pydicom reads both halves: godicom's bytes and pydicom's own
			// bytes must decode to the same dataset.
			allowedCount := 0
			diffs := compareDumps(path,
				dropWriteAllowed(path, dropGroupLengths(tref.PySelf)),
				dropWriteAllowed(path, dropGroupLengths(tref.GoRead)), "", &allowedCount)
			if len(diffs) > 0 {
				withDiffs++
				report = append(report, fmt.Sprintf("%s [%s]: godicom's output, read by pydicom: %d differences", path, target.name, len(diffs)))
				report = append(report, diffs[:min(len(diffs), 3)]...)
			}

			// godicom reads both halves: its own bytes and pydicom's bytes
			// must decode to the same dataset.
			goBytes, err := os.ReadFile(fmt.Sprintf("%s/%d.%d.go.bin", outDir, i, ti))
			if err != nil {
				t.Fatalf("%s: read godicom output: %v", path, err)
			}
			goSelf, err := DecodeDataset(goBytes, target.uid)
			if err != nil {
				failed++
				header := fmt.Sprintf("%s [%s]", path, target.name)
				report = append(report, header+": godicom cannot read its own bytes: "+err.Error())
				continue
			}
			pyBytes, err := os.ReadFile(fmt.Sprintf("%s/%d.%d.py.bin", outDir, i, ti))
			if err != nil {
				t.Fatalf("%s: read pydicom output: %v", path, err)
			}
			sum := sha256.Sum256(pyBytes)
			if tref.PyWriteSHA != hex.EncodeToString(sum[:]) {
				t.Errorf("%s [%s]: pydicom's report disagrees with its own bytes", path, target.name)
			}
			pyGo, err := DecodeDataset(pyBytes, target.uid)
			if err != nil {
				failed++
				header := fmt.Sprintf("%s [%s]", path, target.name)
				report = append(report, header+": godicom cannot read pydicom's bytes: "+err.Error())
				continue
			}
			allowedCount = 0
			diffs = compareDumps(path,
				dropWriteAllowed(path, dropGroupLengths(dumpDataset(goSelf))),
				dropWriteAllowed(path, dropGroupLengths(dumpDataset(pyGo))), "", &allowedCount)
			if len(diffs) > 0 {
				withDiffs++
				report = append(report, fmt.Sprintf("%s [%s]: pydicom's output, read by godicom: %d differences", path, target.name, len(diffs)))
				report = append(report, diffs[:min(len(diffs), 3)]...)
			}
		}
	}

	if withDiffs > 0 || failed > 0 {
		t.Errorf("round-tripped %d fixtures in %d syntaxes: %d differences, %d could not be read\n%s",
			compared, len(diffWriteTargets), withDiffs, failed, strings.Join(report, "\n"))
	}
	for _, target := range diffWriteTargets {
		t.Logf("%s: %d fixtures round-tripped", target.name, perTarget[target.name])
	}
	t.Logf("%d elements skipped by a documented writer policy", writeAllowedTotal)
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
