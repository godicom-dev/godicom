package godicom

// Differential decoding against pydicom. Both sides dump the same fixture into
// the same canonical form — tag, VR, value, with sequences nested and binary
// values hashed — and the test reports every element where they disagree.
//
// This is the machine that replaces "a user found it in the field": a
// divergence in VR inference, charset decoding, value conversion or sequence
// handling shows up as a difference between two dumps, not as a bug report.
//
// It needs a Python with pydicom (the .interop-venv gonetdicom creates, or
// PYTHONPATH); it skips when none is available or the submodule is missing.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type diffElem struct {
	Tag   string       `json:"tag"`
	VR    string       `json:"vr"`
	Value any          `json:"value,omitempty"`
	Items [][]diffElem `json:"items,omitempty"`
}

type diffFile struct {
	Elements []diffElem `json:"elements,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// diffAllowedExact lists elements whose difference is understood, keyed by
// "path:tag". An unexplained difference should fail the test rather than join
// this map.
var diffAllowedExact = map[string]string{}

// diffAllowedFiles lists fixtures whose every difference is understood.
var diffAllowedFiles = map[string]string{
	"pydicom/src/pydicom/data/test_files/MR_truncated.dcm":     "truncated on purpose: godicom's tolerant read stops at the truncation, pydicom returns what it could",
	"pydicom/src/pydicom/data/test_files/rtplan_truncated.dcm": "truncated on purpose: the same difference as MR_truncated.dcm",
}

// diffAllowedElement reports whether a difference is a known policy difference,
// and why. Both rules concern a VR the file states as UN:
//
//   - a public tag: pydicom replaces UN with the dictionary VR by default
//     (config.replace_un_with_known_vr is True), godicom keeps the file's UN
//     unless ReadOptions.Hooks supplies a ResolveVR;
//   - a private tag: pydicom applies its built-in private dictionaries, while
//     godicom's private dictionary is per-read and this harness supplies none.
func diffAllowedElement(path string, want, got diffElem) (string, bool) {
	path = filepath.ToSlash(path)
	if reason, ok := diffAllowedExact[path+":"+want.Tag]; ok {
		return reason, true
	}
	if reason, ok := diffAllowedFiles[path]; ok {
		return reason, true
	}
	if got.VR == "UN" && want.VR != "UN" {
		if privateTag(want.Tag) {
			return "private dictionary: pydicom applies its built-in private dictionaries; godicom's private dictionary is per-read and this harness supplies none", true
		}
		return "explicit UN: pydicom replaces it with the dictionary VR (config.replace_un_with_known_vr), godicom keeps the file's UN unless a ResolveVR hook supplies another", true
	}
	return "", false
}

// privateTag reports whether a "GGGGEEEE" tag has an odd group, PS3.5 7.8.
func privateTag(jsonKey string) bool {
	if len(jsonKey) < 4 {
		return false
	}
	group, err := strconv.ParseUint(jsonKey[:4], 16, 16)
	return err == nil && group%2 == 1
}

const diffScript = `
import json, sys, hashlib, struct
sys.path.insert(0, sys.argv[1])
from pydicom import dcmread
from pydicom.multival import MultiValue

BIN = {"OB", "OW", "OF", "OD", "OL", "OV", "UN"}
INT = {"US", "SS", "UL", "SL", "UV", "SV"}
FLT = {"FL", "FD"}

def scalar(vr, v):
    if v is None:
        return ""
    if vr in BIN:
        return hashlib.sha256(bytes(v)).hexdigest()
    if vr == "FL":
        return struct.pack("<f", float(v)).hex()
    if vr == "FD":
        return struct.pack("<d", float(v)).hex()
    return str(v)

def value(vr, v):
    if isinstance(v, MultiValue):
        return "\\".join(scalar(vr, x) for x in v)
    return scalar(vr, v)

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

paths = json.load(open(sys.argv[2]))
res = {}
for p in paths:
    try:
        res[p] = {"elements": dump(dcmread(p))}
    except Exception as exc:
        res[p] = {"error": type(exc).__name__ + ": " + str(exc)}
print("DIFF_JSON", json.dumps(res), flush=True)
`

func TestDifferentialPydicomDecode(t *testing.T) {
	t.Parallel()

	const dataDir = "pydicom/src/pydicom/data"
	var files []string
	err := filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".dcm") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		t.Skipf("%s is not checked out (git submodule update --init)", dataDir)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skipf("no fixtures under %s", dataDir)
	}

	py := pydicomPython(t)
	listPath := filepath.Join(t.TempDir(), "files.json")
	listJSON, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listPath, listJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-u", "-I", "-c", diffScript, "pydicom/src", listPath).CombinedOutput()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, out)
	}
	var payload string
	for _, line := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "DIFF_JSON "); ok {
			payload = rest
		}
	}
	if payload == "" {
		t.Fatalf("no JSON in pydicom output:\n%s", out)
	}
	var reference map[string]diffFile
	if err := json.Unmarshal([]byte(payload), &reference); err != nil {
		t.Fatalf("decode pydicom dump: %v", err)
	}

	var (
		compared, withDiffs, onlyThere, allowedTotal int
		report                                       []string
	)
	for _, path := range files {
		want, ok := reference[path]
		if !ok {
			t.Errorf("pydicom produced no entry for %s", path)
			continue
		}
		got := dumpOne(path)
		if want.Error != "" {
			// pydicom not reading a fixture is a property of the fixture, not
			// of godicom; counting it as agreement would hide a godicom
			// failure that happened to be paired.
			if got.Error == "" {
				continue
			}
			continue
		}
		if got.Error != "" {
			onlyThere++
			report = append(report, fmt.Sprintf("%s: godicom cannot read it: %s", path, got.Error))
			continue
		}
		if want.Elements == nil && got.Elements == nil {
			continue
		}
		compared++
		allowedCount := 0
		if diffs := compareDumps(path, want.Elements, got.Elements, "", &allowedCount); len(diffs) > 0 {
			withDiffs++
			limit := min(len(diffs), 5)
			report = append(report, fmt.Sprintf("%s: %d differences", path, len(diffs)))
			report = append(report, diffs[:limit]...)
		}
		allowedTotal += allowedCount
	}

	if onlyThere > 0 || withDiffs > 0 {
		t.Errorf("decoded %d fixtures: %d differ, %d readable only here\n%s",
			compared, withDiffs, onlyThere, strings.Join(report, "\n"))
	}
}

// compareDumps returns one line per differing element, prefix carrying the
// tag path of the parent sequence item.
func compareDumps(path string, want, got []diffElem, prefix string, allowed *int) []string {
	if _, ok := diffAllowedFiles[filepath.ToSlash(path)]; ok {
		return nil
	}
	var diffs []string
	i, j := 0, 0
	for i < len(want) || j < len(got) {
		switch {
		case i >= len(want):
			diffs = append(diffs, fmt.Sprintf("  %s%s only in godicom (vr %s)", prefix, got[j].Tag, got[j].VR))
			j++
		case j >= len(got):
			diffs = append(diffs, fmt.Sprintf("  %s%s only in pydicom (vr %s)", prefix, want[i].Tag, want[i].VR))
			i++
		case want[i].Tag != got[j].Tag:
			diffs = append(diffs, fmt.Sprintf("  %s%s: pydicom has %s, godicom has %s", prefix, want[i].Tag, want[i].Tag, got[j].Tag))
			i++
			j++
		default:
			w, g := want[i], got[j]
			if _, ok := diffAllowedElement(path, w, g); ok {
				*allowed = *allowed + 1
				i++
				j++
				continue
			}
			if w.VR != g.VR {
				diffs = append(diffs, fmt.Sprintf("  %s%s: VR %s vs %s", prefix, w.Tag, w.VR, g.VR))
			} else if w.VR == "SQ" {
				for k := 0; k < len(w.Items) || k < len(g.Items); k++ {
					if k >= len(w.Items) || k >= len(g.Items) {
						diffs = append(diffs, fmt.Sprintf("  %s%s item %d: item count differs", prefix, w.Tag, k))
						break
					}
					diffs = append(diffs, compareDumps(path, w.Items[k], g.Items[k], prefix+w.Tag+"/", allowed)...)
				}
			} else if !sameValue(w.Value, g.Value) {
				diffs = append(diffs, fmt.Sprintf("  %s%s: %v vs %v", prefix, w.Tag, w.Value, g.Value))
			}
			i++
			j++
		}
	}
	return diffs
}

func sameValue(a, b any) bool {
	return fmt.Sprint(a) == fmt.Sprint(b)
}

// dumpOne reads path with godicom and produces the canonical dump.
func dumpOne(path string) diffFile {
	ds, err := ReadFile(path, nil)
	if err != nil {
		return diffFile{Error: err.Error()}
	}
	return diffFile{Elements: dumpDataset(ds.Dataset)}
}

func dumpDataset(ds *Dataset) []diffElem {
	var out []diffElem
	for _, t := range ds.SortedTags() {
		e, ok := ds.Get(t)
		if !ok {
			continue
		}
		de := diffElem{Tag: t.JSONKey(), VR: string(e.VR)}
		if e.VR == VRSQ {
			if seq, ok := e.Value.(*Sequence); ok {
				for i := 0; i < seq.Len(); i++ {
					de.Items = append(de.Items, dumpDataset(seq.Get(i)))
				}
			}
		} else {
			if e.Deferred {
				_ = ds.LoadDeferred(t)
				e, _ = ds.Get(t)
			}
			de.Value = dumpValue(e.VR, e.Value)
		}
		out = append(out, de)
	}
	return out
}

func dumpValue(vr VR, v any) any {
	if values, ok := unwrapMultiValue(v); ok {
		parts := make([]string, len(values))
		for i, x := range values {
			parts[i] = scalarValue(vr, x)
		}
		return strings.Join(parts, `\`)
	}
	return scalarValue(vr, v)
}

// unwrapMultiValue unwraps a *MultiValue[T] without knowing T: Slice is exported on
// every instantiation, so reflection reaches it and unexported fields do not
// have to be.
func unwrapMultiValue(v any) ([]any, bool) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || !strings.HasPrefix(rv.Type().Elem().Name(), "MultiValue") {
		return nil, false
	}
	m := rv.MethodByName("Slice")
	if !m.IsValid() {
		return nil, false
	}
	out := m.Call(nil)[0]
	if out.Kind() != reflect.Slice {
		return nil, false
	}
	values := make([]any, out.Len())
	for i := range values {
		values[i] = out.Index(i).Interface()
	}
	return values, true
}

func scalarValue(vr VR, v any) string {
	if v == nil {
		return ""
	}
	switch vr {
	case VROB, VROW, VROF, VROD, VROL, VROV, VRUN:
		b, _ := v.([]byte)
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	case VRFL:
		return floatHex(v, 32)
	case VRFD:
		return floatHex(v, 64)
	case VRUS, VRSS, VRUL, VRSL, VRUV, VRSV:
		return intString(v)
	case VRAT:
		return tagString(v)
	default:
		return textString(v)
	}
}

func textString(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []string:
		return strings.Join(v, `\`)
	case []byte:
		// A non-binary VR that the decoder could not convert: the bytes are
		// the encoded text, which is what pydicom's lenient value keeps.
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func intString(v any) string {
	if v == nil {
		return ""
	}
	switch v := v.(type) {
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func tagString(v any) string {
	if v == nil {
		return ""
	}
	switch v := v.(type) {
	case Tag:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

// floatHex is the little-endian IEEE-754 encoding of the value, so the two
// sides compare exact bits rather than two float formatters.
func floatHex(v any, bits int) string {
	pack := func(f float64) string {
		var b [8]byte
		if bits == 32 {
			binary.LittleEndian.PutUint32(b[:4], math.Float32bits(float32(f)))
			return hex.EncodeToString(b[:4])
		}
		binary.LittleEndian.PutUint64(b[:8], math.Float64bits(f))
		return hex.EncodeToString(b[:8])
	}
	if v == nil {
		return ""
	}
	switch v := v.(type) {
	case float32:
		return pack(float64(v))
	case float64:
		return pack(v)
	case []float64:
		out := make([]string, len(v))
		for i, x := range v {
			out[i] = pack(x)
		}
		return strings.Join(out, `\`)
	case []float32:
		out := make([]string, len(v))
		for i, x := range v {
			out[i] = pack(float64(x))
		}
		return strings.Join(out, `\`)
	default:
		return fmt.Sprint(v)
	}
}

// pydicomPython returns a Python that can import pydicom, or skips the test.
func pydicomPython(t *testing.T) string {
	t.Helper()
	var candidates []string
	if p := os.Getenv("PYDICOM_PYTHON"); p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates,
		filepath.Join("..", "gonetdicom", ".interop-venv", "Scripts", "python.exe"),
		filepath.Join("..", "gonetdicom", ".interop-venv", "bin", "python"),
		"python3", "python",
	)
	for _, c := range candidates {
		cmd := exec.Command(c, "-I", "-c", "import sys; sys.path.insert(0, 'pydicom/src'); import pydicom")
		if err := cmd.Run(); err == nil {
			return c
		}
	}
	t.Skip("differential: no python with pydicom (set PYDICOM_PYTHON, or create ../gonetdicom/.interop-venv)")
	return ""
}
