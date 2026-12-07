package godicom

import (
	"fmt"
)

// Ambiguous VR correction follows pydicom.filewriter.correct_ambiguous_vr.

var ambiguousUsSsTags = map[Tag]bool{
	MustTag(0x00189810): true,
	MustTag(0x00221452): true,
	MustTag(0x00280104): true,
	MustTag(0x00280105): true,
	MustTag(0x00280106): true,
	MustTag(0x00280107): true,
	MustTag(0x00280108): true,
	MustTag(0x00280109): true,
	MustTag(0x00280110): true,
	MustTag(0x00280111): true,
	MustTag(0x00280120): true,
	MustTag(0x00280121): true,
	MustTag(0x00281101): true,
	MustTag(0x00281102): true,
	MustTag(0x00281103): true,
	MustTag(0x00283002): true,
	MustTag(0x00409211): true,
	MustTag(0x00409216): true,
	MustTag(0x00603004): true,
	MustTag(0x00603006): true,
}

var ambiguousObOwTags = map[Tag]bool{
	MustTag(0x54000110): true,
	MustTag(0x54000112): true,
	MustTag(0x5400100A): true,
	MustTag(0x54001010): true,
}

func isOverlayDataTag(tag Tag) bool {
	group := tag.Group()
	return group >= 0x6000 && group <= 0x601E && group%2 == 0 && tag.Element() == 0x3000
}

func pixelRepresentationFromAncestors(ancestors []*Dataset) (int, bool) {
	for _, ds := range ancestors {
		if v, ok := ds.GetInt(MustTag(0x00280103)); ok {
			return v, true
		}
	}
	return 0, false
}

func elementRawBytes(elem *Element) []byte {
	if elem.RawValue != nil {
		return elem.RawValue
	}
	if b, ok := elem.Value.([]byte); ok {
		return b
	}
	return nil
}

// valueIsInt reports whether v already holds integers, so that the ambiguous-VR
// resolution below can keep them and only re-read raw bytes when it has to.
//
// A multi-valued element is asked value by value through the container
// interface: the enumeration this replaced listed int and int64 only, so a US
// element holding the MultiValue[uint64] the decoder produces was re-converted
// from its raw bytes, and one holding anything else at all was converted even
// though its values were already there. An empty container answers false: it
// has no values yet, so reading them from raw is the right move.
func valueIsInt(v any) bool {
	if mv, ok := asMultiValue(v); ok {
		if mv.Len() == 0 {
			return false
		}
		for i := 0; i < mv.Len(); i++ {
			if _, ok := asInt(mv.item(i)); !ok {
				return false
			}
		}
		return true
	}
	_, ok := asInt(v)
	return ok
}

func correctAmbiguousVRElement(elem *Element, ds *Dataset, isLittleEndian bool, ancestors []*Dataset) error {
	if len(ancestors) == 0 {
		ancestors = []*Dataset{ds}
	}

	switch {
	case elem.Tag == MustTag(0x7FE00010):
		if elem.IsUndefinedLength {
			elem.VR = VROB
			return nil
		}
		if ds.originalEnc.IsImplicitVR {
			elem.VR = VROW
			return nil
		}
		bits, ok := ds.GetInt(MustTag(0x00280100))
		if !ok {
			return fmt.Errorf("failed to resolve ambiguous VR for tag %s: missing 'BitsAllocated'", elem.Tag)
		}
		if bits > 8 {
			elem.VR = VROW
		} else {
			elem.VR = VROB
		}

	case ambiguousUsSsTags[elem.Tag]:
		pixelRep, hasRep := pixelRepresentationFromAncestors(ancestors)
		if !hasRep {
			if ds.Has(MustTag(0x7FE00010)) {
				return fmt.Errorf("failed to resolve ambiguous VR for tag %s: missing 'PixelRepresentation'", elem.Tag)
			}
			if repElem, ok := ds.Get(MustTag(0x00280103)); ok {
				if v, ok := repElem.Value.(int); ok && v == 0 {
					pixelRep = 0
				} else {
					pixelRep = 1
				}
			} else {
				pixelRep = 0
			}
		}

		if pixelRep == 0 {
			elem.VR = VRUS
		} else {
			elem.VR = VRSS
		}

		raw := elementRawBytes(elem)
		if elem.VM() == 0 && len(raw) == 0 {
			return nil
		}
		if !valueIsInt(elem.Value) {
			if len(raw) == 0 {
				return nil
			}
			converted, err := convertInts(raw, isLittleEndian, 2, pixelRep != 0)
			if err != nil {
				return fmt.Errorf("failed to resolve ambiguous VR for tag %s: %w", elem.Tag, err)
			}
			elem.Value = converted
			elem.RawValue = nil
		}

	case ambiguousObOwTags[elem.Tag]:
		if ds.originalEnc.IsImplicitVR {
			elem.VR = VROW
			return nil
		}
		bits, ok := ds.GetInt(MustTag("WaveformBitsAllocated"))
		if !ok {
			return fmt.Errorf("failed to resolve ambiguous VR for tag %s: missing 'WaveformBitsAllocated'", elem.Tag)
		}
		if bits > 8 {
			elem.VR = VROW
		} else {
			elem.VR = VROB
		}

	case elem.Tag == MustTag(0x00283006):
		lutDescriptor, ok := ds.Get(MustTag(0x00283002))
		if !ok {
			return fmt.Errorf("failed to resolve ambiguous VR for tag %s: missing 'LUTDescriptor'", elem.Tag)
		}
		first := lutDescriptorFirstValue(lutDescriptor)
		if first == 1 {
			elem.VR = VRUS
			raw := elementRawBytes(elem)
			if elem.VM() == 0 && len(raw) == 0 {
				return nil
			}
			if !valueIsInt(elem.Value) {
				if len(raw) == 0 {
					return nil
				}
				converted, err := convertInts(raw, isLittleEndian, 2, false)
				if err != nil {
					return fmt.Errorf("failed to resolve ambiguous VR for tag %s: %w", elem.Tag, err)
				}
				elem.Value = converted
				elem.RawValue = nil
			}
		} else {
			elem.VR = VROW
		}

	case isOverlayDataTag(elem.Tag):
		if IsAmbiguousVR(elem.VR) {
			elem.VR = VROW
		}
	}

	return nil
}

// lutDescriptorFirstValue returns the first value of a LUT Descriptor, which
// decides whether LUT Data is US or OW.
//
// The multi-valued branch asks the container for its first value instead of
// listing the instantiations it knows: the list here held int, int64, uint64 and
// any -- yet only int for the last, which is not the only type a
// MultiValue[any] coming out of dicomjson can hold.
func lutDescriptorFirstValue(elem *Element) int {
	if mv, ok := asMultiValue(elem.Value); ok {
		if mv.Len() == 0 {
			return 0
		}
		if n, ok := asInt(mv.item(0)); ok {
			return n
		}
		return 0
	}
	switch v := elem.Value.(type) {
	case int:
		return v
	case []int:
		if len(v) > 0 {
			return v[0]
		}
	case []byte:
		if len(v) >= 2 {
			return int(uint16(v[0]) | uint16(v[1])<<8)
		}
	}
	return 0
}

// CorrectAmbiguousVRPreservingRaw corrects ambiguous VR elements that are not
// stored as raw bytes. Used before implicit writes with in-memory values while
// keeping raw element roundtrips intact.
func CorrectAmbiguousVRPreservingRaw(ds *Dataset, isLittleEndian bool, ancestors []*Dataset) error {
	if ancestors == nil {
		ancestors = []*Dataset{ds}
	}

	for _, tag := range ds.SortedTags() {
		elem, ok := ds.Get(tag)
		if !ok {
			continue
		}
		if elem.Deferred {
			continue
		}
		if elem.VR == VRSQ {
			seq, ok := elem.Value.(*Sequence)
			if !ok || seq == nil {
				continue
			}
			for idx := 0; idx < seq.Len(); idx++ {
				item := seq.Get(idx)
				childAncestors := append([]*Dataset{item}, ancestors...)
				if err := CorrectAmbiguousVRPreservingRaw(item, isLittleEndian, childAncestors); err != nil {
					return err
				}
			}
			continue
		}
		if IsAmbiguousVR(elem.VR) {
			if len(elem.RawValue) > 0 {
				continue
			}
			if err := correctAmbiguousVRElement(elem, ds, isLittleEndian, ancestors); err != nil {
				return err
			}
		}
	}
	return nil
}

// CorrectAmbiguousVR walks ds correcting ambiguous VR elements when possible.
// Mirrors pydicom.filewriter.correct_ambiguous_vr.
func CorrectAmbiguousVR(ds *Dataset, isLittleEndian bool, ancestors []*Dataset) error {
	if ancestors == nil {
		ancestors = []*Dataset{ds}
	}

	for _, tag := range ds.SortedTags() {
		elem, ok := ds.Get(tag)
		if !ok {
			continue
		}
		if elem.Deferred {
			continue
		}
		if elem.VR == VRSQ {
			seq, ok := elem.Value.(*Sequence)
			if !ok || seq == nil {
				continue
			}
			for idx := 0; idx < seq.Len(); idx++ {
				item := seq.Get(idx)
				childAncestors := append([]*Dataset{item}, ancestors...)
				if err := CorrectAmbiguousVR(item, isLittleEndian, childAncestors); err != nil {
					return err
				}
			}
			continue
		}
		if IsAmbiguousVR(elem.VR) {
			if err := correctAmbiguousVRElement(elem, ds, isLittleEndian, ancestors); err != nil {
				return err
			}
		}
	}
	return nil
}
