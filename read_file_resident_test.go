package godicom

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// ReadFile parses an ordinary file from one resident buffer, and falls back to
// the streaming parser whenever the options can leave a value unread. The two
// paths fetch the bytes differently and must still agree on what they mean:
// same element count, same values, same raw bytes.
//
// readCtx.data is what proves the two calls took different paths. Without it
// the test would pass even if both went the same way, which is exactly the
// regression it exists to catch.
func TestReadFileResidentMatchesStreaming(t *testing.T) {
	t.Parallel()

	paths := []string{
		testFilePath("CT_small.dcm"),
		filepath.Join("testdata", "dcm", "emri_small.dcm"),
		filepath.Join("testdata", "dcm", "eCT_Supplemental.dcm"),
		filepath.Join("testdata", "dcm", "MR-SIEMENS-DICOM-WithOverlays.dcm"),
	}
	// Any hook makes the options "can skip values", which is what sends
	// ReadFile down the streaming path.
	streamOpts := &ReadOptions{OnDiagnostic: func(Diagnostic) error { return nil }}

	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Logf("skipping %s: %v", path, err)
			continue
		}

		resident, err := ReadFile(path, nil)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		streamed, err := ReadFile(path, streamOpts)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}

		if resident.readCtx == nil || resident.readCtx.data == nil {
			t.Fatalf("%s: resident path kept no buffer; the comparison would be vacuous", path)
		}
		if streamed.readCtx == nil || streamed.readCtx.data != nil {
			t.Fatalf("%s: expected the streaming path, got a resident buffer", path)
		}

		a, b := resident.Iter(), streamed.Iter()
		if len(a) != len(b) {
			t.Fatalf("%s: element count %d vs %d", path, len(a), len(b))
		}
		for i := range a {
			if a[i].Tag != b[i].Tag || a[i].VR != b[i].VR {
				t.Fatalf("%s: element %d: %v/%v vs %v/%v",
					path, i, a[i].Tag, a[i].VR, b[i].Tag, b[i].VR)
			}
			if !a[i].Equal(b[i]) {
				t.Fatalf("%s: element %d %v: value differs", path, i, a[i].Tag)
			}
			if !bytes.Equal(a[i].RawValue, b[i].RawValue) {
				t.Fatalf("%s: element %d %v: RawValue differs (%d vs %d bytes)",
					path, i, a[i].Tag, len(a[i].RawValue), len(b[i].RawValue))
			}
		}
	}
}
