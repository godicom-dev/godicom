package godicom

import (
	"fmt"
	"reflect"
)

// ValidateFileMeta validates File Meta Information elements.
// Mirrors pydicom.dataset.validate_file_meta.
func ValidateFileMeta(fileMeta *FileMetaDataset, enforceStandard bool) error {
	if fileMeta == nil {
		return nil
	}

	for _, elem := range fileMeta.Iter() {
		if elem.Tag.Group() != 0x0002 {
			return fmt.Errorf(
				"godicom: only File Meta Information group (0002,eeee) elements may be present in file meta",
			)
		}
	}

	if !enforceStandard {
		return nil
	}

	versionTag := MustTag("FileMetaInformationVersion")
	if elem, ok := fileMeta.Get(versionTag); !ok || elem.IsEmpty() {
		fileMeta.Set(NewDataElement(versionTag, VROB, []byte{0x00, 0x01}))
	}

	implClassTag := MustTag("ImplementationClassUID")
	if elem, ok := fileMeta.Get(implClassTag); !ok || elem.IsEmpty() {
		fileMeta.Set(NewDataElement(implClassTag, VRUI, GodicomImplementationUID))
	}

	implVersionTag := MustTag("ImplementationVersionName")
	if _, ok := fileMeta.Get(implVersionTag); !ok {
		fileMeta.Set(NewDataElement(implVersionTag, VRSH, "godicom"))
	}

	required := []struct {
		tag Tag
		kw  string
	}{
		{MustTag("MediaStorageSOPClassUID"), "MediaStorageSOPClassUID"},
		{MustTag("MediaStorageSOPInstanceUID"), "MediaStorageSOPInstanceUID"},
		{MustTag("TransferSyntaxUID"), "TransferSyntaxUID"},
	}
	var missing []string
	for _, req := range required {
		elem, ok := fileMeta.Get(req.tag)
		if !ok || elem.IsEmpty() {
			missing = append(missing, fmt.Sprintf("%s %s", req.tag, req.kw))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf(
			"godicom: required File Meta Information elements are missing or empty: %v",
			missing,
		)
	}

	return nil
}

func cloneFileMeta(fileMeta *FileMetaDataset) *FileMetaDataset {
	if fileMeta == nil {
		return NewFileMetaDataset()
	}
	clone := NewFileMetaDataset()
	for _, elem := range fileMeta.Iter() {
		clone.Set(cloneElement(elem))
	}
	return clone
}

func cloneElement(elem *Element) *Element {
	copied := &Element{
		Tag:               elem.Tag,
		VR:                elem.VR,
		Value:             cloneElementValue(elem.Value),
		FileTell:          elem.FileTell,
		ValueTell:         elem.ValueTell,
		ValueLength:       elem.ValueLength,
		Deferred:          elem.Deferred,
		IsImplicitVR:      elem.IsImplicitVR,
		IsLittleEndian:    elem.IsLittleEndian,
		IsUndefinedLength: elem.IsUndefinedLength,
		PrivateCreator:    elem.PrivateCreator,
	}
	if elem.RawValue != nil {
		if original, ok := elem.Value.([]byte); ok && sameBackingArray(original, elem.RawValue) {
			// The original held one array for both. Copying it twice would make
			// an edit of the copy's value invisible to the copy's Save, which is
			// the regression the shared representation exists to prevent. The
			// copy's value was cloned by cloneElementValue, so it is now the only
			// copy and can serve as RawValue.
			copied.RawValue = copied.Value.([]byte)
		} else {
			copied.RawValue = append([]byte(nil), elem.RawValue...)
		}
	}
	return copied
}

// sameBackingArray reports whether two byte slices start at the same element.
func sameBackingArray(a, b []byte) bool {
	return len(a) > 0 && len(b) > 0 && &a[0] == &b[0]
}

// cloneElementValue copies a value deeply enough that the copy cannot be used
// to change the original.
//
// It used to handle only *Sequence and []byte and return everything else as it
// was, which made Dataset.Clone share its MultiValue with the dataset it cloned:
// Set on the copy changed the original element. The multiValue branch fixes
// that, and the slice branch catches the plain []T values the writer also
// accepts. reflect is used for one thing only -- copying a slice of a type this
// function does not know -- and Clone is an explicit call, not a read-path cost.
func cloneElementValue(value any) any {
	if mv, ok := value.(multiValue); ok {
		return mv.clone()
	}
	switch v := value.(type) {
	case *Sequence:
		items := make([]*Dataset, len(v.items))
		for i, item := range v.items {
			items[i] = cloneDataset(item)
		}
		return &Sequence{items: items, IsUndefinedLength: v.IsUndefinedLength}
	case []byte:
		return append([]byte(nil), v...)
	}
	if rv := reflect.ValueOf(value); rv.Kind() == reflect.Slice && rv.Len() > 0 {
		out := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
		reflect.Copy(out, rv)
		return out.Interface()
	}
	return value
}

func cloneDataset(ds *Dataset) *Dataset {
	if ds == nil {
		return NewDataset()
	}
	clone := NewDataset()
	clone.originalEnc = ds.originalEnc
	if ds.originalCharsets != nil {
		clone.originalCharsets = append([]string(nil), ds.originalCharsets...)
	}
	if ds.writeEnc != nil {
		enc := *ds.writeEnc
		clone.writeEnc = &enc
	}
	clone.IsUndefinedLengthSequenceItem = ds.IsUndefinedLengthSequenceItem
	clone.ItemOffset = ds.ItemOffset
	for _, elem := range ds.Iter() {
		clone.Set(cloneElement(elem))
	}
	return clone
}
