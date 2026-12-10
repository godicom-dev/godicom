package godicom

import (
	"testing"

	"github.com/godicom-dev/godicom/tag"
)

// TestNeedsDisplayLUTForMultiValuedWindow covers the multi-valued float probe:
// a Window Center with more than one value still has to disable the
// display-ready short-circuit.
func TestNeedsDisplayLUTForMultiValuedWindow(t *testing.T) {
	fd := newLUTDataset()
	fd.Set(NewDataElement(tag.WindowCenter, VRDS, NewMultiValue([]float64{1, 2})))

	g, err := fd.functionalGroupsFor(0)
	if err != nil {
		t.Fatal(err)
	}
	if !fd.needsDisplayLUT(g) {
		t.Fatal("a multi-valued Window Center must disable the display-ready short-circuit")
	}
}

// TestNeedsDisplayLUTForTopLevelLUTSequence covers a Modality or VOI LUT
// sequence sitting at the top level rather than inside a functional group.
func TestNeedsDisplayLUTForTopLevelLUTSequence(t *testing.T) {
	fd := newLUTDataset()
	fd.Set(NewDataElement(tag.ModalityLUTSequence, VRSQ, NewSequence([]*Dataset{NewDataset()})))

	g, err := fd.functionalGroupsFor(0)
	if err != nil {
		t.Fatal(err)
	}
	if !fd.needsDisplayLUT(g) {
		t.Fatal("a top-level Modality LUT Sequence must disable the display-ready short-circuit")
	}

	fd = newLUTDataset()
	fd.Set(NewDataElement(tag.VOILUTSequence, VRSQ, NewSequence([]*Dataset{NewDataset()})))
	g, err = fd.functionalGroupsFor(0)
	if err != nil {
		t.Fatal(err)
	}
	if !fd.needsDisplayLUT(g) {
		t.Fatal("a top-level VOI LUT Sequence must disable the display-ready short-circuit")
	}
}

// TestNeedsDisplayLUTForMacroLUTSequences covers the two macro containers: a
// LUT sequence inside Pixel Value Transformation and inside Frame VOI LUT.
func TestNeedsDisplayLUTForMacroLUTSequences(t *testing.T) {
	for _, tc := range []struct {
		name      string
		macroTag  tag.Tag
		insideTag tag.Tag
	}{
		{"PixelValueTransformation", tag.PixelValueTransformationSequence, tag.ModalityLUTSequence},
		{"FrameVOILUT", tag.FrameVOILUTSequence, tag.VOILUTSequence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fd := enhancedDataset(t)
			shared := sharedGroup(t, fd)
			macroItem := NewDataset()
			setSQ(t, macroItem, tc.insideTag, NewDataset())
			setSQ(t, shared, tc.macroTag, macroItem)

			g, err := fd.functionalGroupsFor(0)
			if err != nil {
				t.Fatal(err)
			}
			if !fd.needsDisplayLUT(g) {
				t.Fatalf("a %s holding a %s must disable the display-ready short-circuit", tc.macroTag, tc.insideTag)
			}
		})
	}
}
