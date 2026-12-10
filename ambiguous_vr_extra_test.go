package godicom

import "testing"

func TestValueIsInt(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want bool
	}{
		{"plain int", 1, true},
		{"uint64 multi-value", NewMultiValue([]uint64{1, 2}), true},
		{"empty multi-value", NewMultiValue([]uint16{}), false},
		{"string multi-value", NewMultiValue([]string{"x"}), false},
		{"string", "x", false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := valueIsInt(tc.v); got != tc.want {
				t.Fatalf("valueIsInt(%v) = %v, want %v", tc.v, got, tc.want)
			}
		})
	}
}

func TestLutDescriptorFirstValue(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  int
	}{
		{"empty multi-value", NewMultiValue([]uint16{}), 0},
		{"int multi-value", NewMultiValue([]uint16{512, 0}), 512},
		{"string multi-value", NewMultiValue([]string{"x"}), 0},
		{"int", 7, 7},
		{"empty []int", []int{}, 0},
		{"[]int", []int{9, 0}, 9},
		{"short []byte", []byte{1}, 0},
		{"[]byte", []byte{0x01, 0x02}, 513},
		{"other", "x", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			elem := NewElement(0x00283002, VRUS, tc.value)
			if got := lutDescriptorFirstValue(elem); got != tc.want {
				t.Fatalf("lutDescriptorFirstValue(%v) = %d, want %d", tc.value, got, tc.want)
			}
		})
	}
}

// TestCorrectAmbiguousVRPixelDataWithUndefinedLength covers the encapsulated
// Pixel Data that reaches the ambiguous resolver already marked undefined.
func TestCorrectAmbiguousVRPixelDataWithUndefinedLength(t *testing.T) {
	ds := NewDataset()
	elem := NewDataElement(MustTag(0x7FE00010), VRObOw, nil)
	elem.IsUndefinedLength = true
	ds.Set(elem)

	if err := CorrectAmbiguousVR(ds, true, nil); err != nil {
		t.Fatal(err)
	}
	if elem.VR != VROB {
		t.Fatalf("VR = %s, want OB", elem.VR)
	}
}

// TestCorrectAmbiguousVRSkipsDeferredAndNonSequence covers the elements both
// correctors leave alone: one whose value is still deferred, and a SQ element
// that does not actually hold a sequence.
func TestCorrectAmbiguousVRSkipsDeferredAndNonSequence(t *testing.T) {
	correctors := []struct {
		name string
		fn   func(*Dataset, bool, []*Dataset) error
	}{
		{"CorrectAmbiguousVR", CorrectAmbiguousVR},
		{"CorrectAmbiguousVRPreservingRaw", CorrectAmbiguousVRPreservingRaw},
	}

	for _, c := range correctors {
		t.Run(c.name, func(t *testing.T) {
			ds := NewDataset()
			elem := NewDataElement(MustTag(0x00280104), VRUsSS, []byte{0, 1})
			elem.Deferred = true
			ds.Set(elem)
			if err := c.fn(ds, true, nil); err != nil {
				t.Fatalf("deferred element: %v", err)
			}
			if elem.VR != VRUsSS {
				t.Fatalf("deferred VR = %s, want unchanged", elem.VR)
			}

			ds = NewDataset()
			ds.Set(NewDataElement(MustTag(0x00400275), VRSQ, "not a sequence"))
			if err := c.fn(ds, true, nil); err != nil {
				t.Fatalf("non-sequence SQ: %v", err)
			}
		})
	}
}

// TestCorrectAmbiguousVRWalksSequenceItems covers the recursive half of both
// correctors: a nested item is resolved, and a nested failure is returned
// rather than swallowed.
func TestCorrectAmbiguousVRWalksSequenceItems(t *testing.T) {
	correctors := []struct {
		name string
		fn   func(*Dataset, bool, []*Dataset) error
	}{
		{"CorrectAmbiguousVR", CorrectAmbiguousVR},
		{"CorrectAmbiguousVRPreservingRaw", CorrectAmbiguousVRPreservingRaw},
	}

	for _, c := range correctors {
		t.Run(c.name+"/error", func(t *testing.T) {
			child := NewDataset()
			child.Set(NewDataElement(MustTag(0x00280104), VRUsSS, []byte{0, 1}))
			child.Set(NewDataElement(MustTag(0x7FE00010), VROB, []byte("123")))
			ds := NewDataset()
			ds.Set(NewDataElement(MustTag(0x00400275), VRSQ, NewSequence([]*Dataset{child})))

			if err := c.fn(ds, true, nil); err == nil {
				t.Fatal("expected the nested error to propagate")
			}
		})

		t.Run(c.name+"/success", func(t *testing.T) {
			child := NewDataset()
			child.Set(NewDataElement(MustTag(0x00280104), VRUsSS, []byte{0, 1}))
			child.Set(NewDataElement(MustTag(0x00280103), VRUS, 0))
			ds := NewDataset()
			ds.Set(NewDataElement(MustTag(0x00400275), VRSQ, NewSequence([]*Dataset{child})))

			if err := c.fn(ds, true, nil); err != nil {
				t.Fatal(err)
			}
			elem, _ := child.Get(MustTag(0x00280104))
			if elem.VR != VRUS {
				t.Fatalf("nested VR = %s, want US", elem.VR)
			}
		})
	}
}

// TestCorrectAmbiguousVRReadsPixelRepresentationFromTheDataset covers the
// fallback when an ancestor list was supplied but says nothing about Pixel
// Representation: the element in the dataset itself decides US or SS.
func TestCorrectAmbiguousVRReadsPixelRepresentationFromTheDataset(t *testing.T) {
	other := NewDataset()
	for _, tc := range []struct {
		name string
		rep  any
		want VR
	}{
		{"zero is unsigned", 0, VRUS},
		{"non-zero is signed", 1, VRSS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := NewDataset()
			ds.Set(NewDataElement(MustTag(0x00280104), VRUsSS, []byte{0, 1}))
			ds.Set(NewDataElement(MustTag(0x00280103), VRUS, tc.rep))

			if err := CorrectAmbiguousVR(ds, true, []*Dataset{other}); err != nil {
				t.Fatal(err)
			}
			elem, _ := ds.Get(MustTag(0x00280104))
			if elem.VR != tc.want {
				t.Fatalf("VR = %s, want %s", elem.VR, tc.want)
			}
		})
	}
}

// TestCorrectAmbiguousVRKeepsLUTDataAsUS covers the LUT Data branch: a
// descriptor whose first value is 1 makes the data a US list. The value here is
// not an integer and there are no raw bytes to convert, so it is kept as it is.
func TestCorrectAmbiguousVRKeepsLUTDataAsUS(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag(0x00283002), VRUS, []int{1, 0}))
	lut := NewDataElement(MustTag(0x00283006), VRUsOw, "x")
	ds.Set(lut)

	if err := CorrectAmbiguousVR(ds, true, nil); err != nil {
		t.Fatal(err)
	}
	if lut.VR != VRUS {
		t.Fatalf("LUT Data VR = %s, want US", lut.VR)
	}
	if lut.Value != "x" {
		t.Fatalf("LUT Data value = %v, want unchanged", lut.Value)
	}
}
