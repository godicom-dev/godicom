package godicom

import (
	"bytes"
	"testing"
)

func TestParseSize(t *testing.T) {
	cases := []struct {
		in      string
		want    uint32
		wantErr bool
	}{
		{"2000", 2000, false},
		{" 2000 ", 2000, false},
		{"2 kB", 2000, false},
		{"2KB", 2000, false},
		{"2.5kB", 2500, false},
		{"1.5 MB", 1500000, false},
		{"2 kib", 2048, false},
		{"1 MiB", 1 << 20, false},
		{"0.5 kB", 500, false},
		{"", 0, true},
		{"2.5", 0, true},
		{"2 kB extra", 0, true},
		{"2 xB", 0, true},
		{"-1 kB", 0, true},
		{"99999999999999999999", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseSize(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseSize(%q) = %d, want an error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSize(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ParseSize(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// TestDeferSizeTextMatchesTheNumberForm mirrors pydicom's deferred-read tests:
// test_time_check reads CT_small with "2 kB" and test_values_identical with
// 2000, so the two spellings have to defer the same element and load the same
// values.
func TestDeferSizeTextMatchesTheNumberForm(t *testing.T) {
	path := testFilePath("CT_small.dcm")

	normal, err := ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	deferred, err := ReadFile(path, &ReadOptions{DeferSizeText: "2 kB"})
	if err != nil {
		t.Fatal(err)
	}

	elem, ok := deferred.elements[MustTag("PixelData")]
	if !ok || !elem.Deferred {
		t.Fatal("PixelData (32768 bytes) should be deferred at 2 kB")
	}

	got, ok := deferred.GetBytes(MustTag("PixelData"))
	if !ok {
		t.Fatal("deferred PixelData missing")
	}
	want, ok := normal.GetBytes(MustTag("PixelData"))
	if !ok {
		t.Fatal("normal PixelData missing")
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("deferred PixelData differs: %d vs %d bytes", len(got), len(want))
	}
}

// TestDeferSizeTextWinsOverDeferSize pins the documented precedence: with both
// set, the text form decides, so a threshold that would defer everything does
// not.
func TestDeferSizeTextWinsOverDeferSize(t *testing.T) {
	path := testFilePath("CT_small.dcm")
	ds, err := ReadFile(path, &ReadOptions{DeferSize: 1, DeferSizeText: "2 kB"})
	if err != nil {
		t.Fatal(err)
	}

	if elem := ds.elements[MustTag("PatientName")]; elem != nil && elem.Deferred {
		t.Fatal("DeferSizeText should win: a short element must not follow DeferSize 1")
	}
	if elem := ds.elements[MustTag("PixelData")]; elem == nil || !elem.Deferred {
		t.Fatal("PixelData should still be deferred at 2 kB")
	}
}

// TestDeferSizeTextRejectsBadSizes covers the entry points rejecting an
// unparsable size before the file is touched.
func TestDeferSizeTextRejectsBadSizes(t *testing.T) {
	path := testFilePath("CT_small.dcm")
	for _, bad := range []string{"2 xB", "2.5", "2 kB extra"} {
		t.Run(bad, func(t *testing.T) {
			if _, err := ReadFile(path, &ReadOptions{DeferSizeText: bad}); err == nil {
				t.Fatalf("ReadFile accepted %q", bad)
			}
			if _, err := ReadBytes(nil, &ReadOptions{DeferSizeText: bad}); err == nil {
				t.Fatalf("ReadBytes accepted %q", bad)
			}
			if _, err := Read(bytes.NewReader(nil), &ReadOptions{DeferSizeText: bad}); err == nil {
				t.Fatalf("Read accepted %q", bad)
			}
		})
	}
}
