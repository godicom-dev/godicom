package godicom

import (
	"testing"
)

func TestDatasetCreateAndSet(t *testing.T) {
	ds := NewDataset()
	elem := NewElement(Tag(0x00100010), VRPN, "Test^Name")
	ds.Set(elem)

	got, ok := ds.Get(Tag(0x00100010))
	if !ok {
		t.Fatal("element not found")
	}
	if got.Value != "Test^Name" {
		t.Errorf("value = %v, want Test^Name", got.Value)
	}
}

func TestDatasetDelete(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00100010), VRPN, "Test"))
	ds.Delete(Tag(0x00100010))
	if ds.Has(Tag(0x00100010)) {
		t.Error("element should be deleted")
	}
}

func TestDatasetHas(t *testing.T) {
	ds := NewDataset()
	if ds.Has(Tag(0x00100010)) {
		t.Error("should not have element")
	}
	ds.Set(NewElement(Tag(0x00100010), VRPN, "Test"))
	if !ds.Has(Tag(0x00100010)) {
		t.Error("should have element")
	}
}

func TestDatasetText(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00100010), VRPN, "Test^Name"))
	s, ok := ds.GetString(Tag(0x00100010))
	if !ok || s != "Test^Name" {
		t.Errorf("got %q, %v", s, ok)
	}
}

func TestDatasetInt(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00280010), VRUS, 512))
	v, ok := ds.GetInt(Tag(0x00280010))
	if !ok || v != 512 {
		t.Errorf("got %d, %v", v, ok)
	}
}

func TestDatasetFloat(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00186050), VRDS, 3.14))
	v, ok := ds.GetFloat(Tag(0x00186050))
	if !ok || v != 3.14 {
		t.Errorf("got %f, %v", v, ok)
	}
}

func TestDatasetBytes(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x7FE00010), VROB, []byte{1, 2, 3}))
	v, ok := ds.GetBytes(Tag(0x7FE00010))
	if !ok || len(v) != 3 || v[0] != 1 {
		t.Errorf("got %v, %v", v, ok)
	}
}

func TestDatasetSortedTags(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00100020), VRLO, "ID1"))
	ds.Set(NewElement(Tag(0x00100010), VRPN, "Name1"))
	ds.Set(NewElement(Tag(0x00080005), VRCS, "ISO_IR 100"))

	tags := ds.SortedTags()
	if len(tags) != 3 {
		t.Fatalf("got %d tags", len(tags))
	}
	if tags[0] != Tag(0x00080005) {
		t.Errorf("first tag should be (0008,0005), got %s", tags[0])
	}
	if tags[1] != Tag(0x00100010) {
		t.Errorf("second tag should be (0010,0010), got %s", tags[1])
	}
	if tags[2] != Tag(0x00100020) {
		t.Errorf("third tag should be (0010,0020), got %s", tags[2])
	}
}

func TestDatasetIter(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00100020), VRLO, "ID1"))
	ds.Set(NewElement(Tag(0x00100010), VRPN, "Name1"))

	elems := ds.Iter()
	if len(elems) != 2 {
		t.Fatalf("got %d elements", len(elems))
	}
	// Should be sorted by tag
	if elems[0].Tag != Tag(0x00100010) {
		t.Errorf("first should be (0010,0010), got %s", elems[0].Tag)
	}
}

// Iter hands out a fresh slice each call. Reshaping that slice -- appending to
// it, sorting it, replacing an entry -- must not reach the dataset's own
// ordering or membership, or a caller sorting a listing would reorder the
// dataset it was reading.
func TestDatasetIterReturnsFreshSlice(t *testing.T) {
	ds := NewDataset()
	nameTag := Tag(0x00100010)
	idTag := Tag(0x00100020)
	ds.Set(NewElement(nameTag, VRPN, "Test^Name"))
	ds.Set(NewElement(idTag, VRLO, "ID"))

	first := ds.Iter()
	if len(first) != 2 {
		t.Fatalf("len(Iter) = %d, want 2", len(first))
	}
	first[0] = nil
	first = append(first, NewElement(Tag(0x00100030), VRDA, "19000101"))

	second := ds.Iter()
	if len(second) != 2 {
		t.Fatalf("after mutating the slice, len(Iter) = %d, want 2", len(second))
	}
	if second[0] == nil {
		t.Fatal("mutating the returned slice changed the dataset")
	}
	if !ds.Has(nameTag) || !ds.Has(idTag) {
		t.Fatal("mutating the returned slice changed membership")
	}
}

func TestDatasetSequence(t *testing.T) {
	ds := NewDataset()
	seqTag := Tag(0x300A00B0)
	seq := NewSequence([]*Dataset{NewDataset(), NewDataset()})
	ds.Set(NewElement(seqTag, VRSQ, seq))

	got, ok := ds.GetSequence(seqTag)
	if !ok {
		t.Fatal("GetSequence ok = false")
	}
	if got != seq {
		t.Fatal("GetSequence returned wrong sequence")
	}
}

func TestDatasetSequenceMissingOrWrongType(t *testing.T) {
	ds := NewDataset()
	if got, ok := ds.GetSequence(Tag(0x300A00B0)); ok || got != nil {
		t.Fatalf("missing Sequence = %v, %t, want nil false", got, ok)
	}

	tag := Tag(0x300A00B0)
	ds.Set(NewElement(tag, VRLO, "not sequence"))
	if got, ok := ds.GetSequence(tag); ok || got != nil {
		t.Fatalf("wrong type Sequence = %v, %t, want nil false", got, ok)
	}
}

func TestPrivateBlockSet(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00090010), VRLO, "MY_CREATOR"))
	pb, ok := ds.PrivateBlock(0x0009, "MY_CREATOR")
	if !ok {
		t.Fatal("private block not found")
	}

	pb.Set(0x02, VRLO, "PrivateValue2")
	elem, ok := ds.Get(Tag(0x00091002))
	if !ok {
		t.Fatal("private element not set")
	}
	if elem.Value != "PrivateValue2" {
		t.Fatalf("private element value = %v, want PrivateValue2", elem.Value)
	}
}
func TestDatasetPrivateBlock(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(Tag(0x00090010), VRLO, "MY_CREATOR"))
	ds.Set(NewElement(Tag(0x00091001), VRLO, "PrivateValue"))

	pb, ok := ds.PrivateBlock(0x0009, "MY_CREATOR")
	if !ok {
		t.Fatal("private block not found")
	}

	elem, ok := pb.Get(0x01)
	if !ok {
		t.Fatal("private element not found")
	}
	if elem.Value != "PrivateValue" {
		t.Errorf("value = %v", elem.Value)
	}
}

func TestDatasetWalkRecursive(t *testing.T) {
	ds := NewDataset()
	item := NewDataset()
	item.Set(NewElement(Tag(0x00100010), VRPN, "Nested"))
	ds.Set(NewElement(Tag(0x00321060), VRSQ, NewSequence([]*Dataset{item})))

	var tags []Tag
	ds.Walk(func(_ *Dataset, elem *Element) {
		tags = append(tags, elem.Tag)
	}, true)

	want := []Tag{Tag(0x00321060), Tag(0x00100010)}
	if len(tags) != len(want) {
		t.Fatalf("walk tags = %v, want %v", tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Fatalf("walk tags = %v, want %v", tags, want)
		}
	}
}

func TestDatasetCloneDeepSequence(t *testing.T) {
	ds := NewDataset()
	item := NewDataset()
	item.Set(NewElement(Tag(0x00100010), VRPN, "Nested"))
	ds.Set(NewElement(Tag(0x00321060), VRSQ, NewSequence([]*Dataset{item})))

	clone := ds.Clone()
	item.Set(NewElement(Tag(0x00100010), VRPN, "Changed"))

	seq, ok := clone.GetSequence(Tag(0x00321060))
	if !ok {
		t.Fatal("sequence missing on clone")
	}
	name, ok := seq.Get(0).GetString(Tag(0x00100010))
	if !ok || name != "Nested" {
		t.Fatalf("cloned nested name = %q, want Nested", name)
	}
}
