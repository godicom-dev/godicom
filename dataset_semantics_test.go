package godicom

import (
	"strings"
	"testing"
)

// Ported from pydicom tests/test_dataset.py::TestDataset. Cases that depend on
// Python protocols (__getitem__, __contains__, keys/values/items, with-statement,
// pickling) are omitted: godicom exposes typed getters and tag constants instead.

func newSemanticsDataset() *Dataset {
	ds := NewDataset()
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetString(Tag(0x00100020), "ID123")
	_ = ds.SetInt(Tag(0x00280010), 512)
	return ds
}

func TestDatasetGetSetHasDelete(t *testing.T) {
	// pydicom: TestDataset::test_get_missing, test_get_returns_element,
	// test_has_element, test_delete_element, test_len
	ds := newSemanticsDataset()

	if got := ds.Len(); got != 3 {
		t.Fatalf("Len() = %d, want 3", got)
	}
	if !ds.Has(Tag(0x00100010)) {
		t.Fatal("Has(PatientName) = false, want true")
	}
	if ds.Has(Tag(0x00080016)) {
		t.Fatal("Has(SOPClassUID) = true, want false")
	}
	elem, ok := ds.Get(Tag(0x00100010))
	if !ok {
		t.Fatal("Get(PatientName) not found")
	}
	if elem.VR != VRPN {
		t.Fatalf("Get(PatientName).VR = %s, want PN", elem.VR)
	}

	ds.Delete(Tag(0x00100010))
	if ds.Has(Tag(0x00100010)) {
		t.Fatal("element still present after Delete")
	}
	if got := ds.Len(); got != 2 {
		t.Fatalf("Len() after Delete = %d, want 2", got)
	}

	// pydicom: test_delete_missing_is_a_noop
	ds.Delete(Tag(0x00080016))
	if got := ds.Len(); got != 2 {
		t.Fatalf("Len() after deleting a missing tag = %d, want 2", got)
	}
}

func TestDatasetSetReplacesExistingElement(t *testing.T) {
	// pydicom: TestDataset::test_set_existing_replaces
	ds := newSemanticsDataset()
	_ = ds.SetString(Tag(0x00100010), "Roe^Jane")
	if got := ds.Len(); got != 3 {
		t.Fatalf("Len() = %d after replacing a value, want 3", got)
	}
	got, ok := ds.GetString(Tag(0x00100010))
	if !ok || got != "Roe^Jane" {
		t.Fatalf("GetString(PatientName) = %q, %v, want Roe^Jane", got, ok)
	}
}

func TestDatasetPopSemantics(t *testing.T) {
	// pydicom: TestDataset::test_pop, test_pop_missing
	ds := newSemanticsDataset()
	elem, ok := ds.Pop(Tag(0x00100020))
	if !ok || elem == nil {
		t.Fatal("Pop(PatientID) not found")
	}
	if ds.Has(Tag(0x00100020)) {
		t.Fatal("Pop left the element in the dataset")
	}
	if _, ok := ds.Pop(Tag(0x00100020)); ok {
		t.Fatal("Pop of a missing tag reported ok")
	}
}

func TestDatasetIterIsInTagOrder(t *testing.T) {
	// pydicom: TestDataset::test_iter_order -- insertion order must not leak
	ds := NewDataset()
	_ = ds.SetInt(Tag(0x00280010), 512)
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetString(Tag(0x00080016), "1.2.3")

	var got []Tag
	for _, elem := range ds.Iter() {
		got = append(got, elem.Tag)
	}
	want := []Tag{Tag(0x00080016), Tag(0x00100010), Tag(0x00280010)}
	if len(got) != len(want) {
		t.Fatalf("Iter() returned %d elements, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Iter()[%d] = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestDatasetAllElementsIsDepthFirst(t *testing.T) {
	// pydicom: TestDataset::test_iterall -- the sequence element comes before the
	// elements of the items it holds.
	inner := newSemanticsDataset()
	seq := NewSequence([]*Dataset{inner})
	outer := NewDataset()
	_ = outer.SetString(Tag(0x00080016), "1.2.3")
	_ = outer.SetSequence(Tag(0x0040A730), seq)

	var order []Tag
	for _, elem := range outer.AllElements() {
		order = append(order, elem.Tag)
	}
	if len(order) != 2+inner.Len() {
		t.Fatalf("AllElements() returned %d elements, want %d", len(order), 2+inner.Len())
	}
	if order[1] != Tag(0x0040A730) {
		t.Fatalf("AllElements()[1] = %s, want the sequence element first", order[1])
	}
	if order[2] != Tag(0x00100010) {
		t.Fatalf("AllElements()[2] = %s, want the first item element", order[2])
	}
}

func TestDatasetWalkRecursiveAndFlat(t *testing.T) {
	// pydicom: TestDataset::test_walk, test_walk_recursive
	inner := NewDataset()
	_ = inner.SetString(Tag(0x00100010), "Doe^John")
	outer := NewDataset()
	_ = outer.SetValue(Tag(0x0040A730), NewSequence([]*Dataset{inner}))

	var flat int
	outer.Walk(func(_ *Dataset, _ *Element) { flat++ }, false)
	if flat != 1 {
		t.Fatalf("non-recursive Walk visited %d elements, want 1", flat)
	}

	var deep int
	outer.Walk(func(_ *Dataset, _ *Element) { deep++ }, true)
	if deep != 2 {
		t.Fatalf("recursive Walk visited %d elements, want 2", deep)
	}
}

func TestDatasetGroupElementsSemantics(t *testing.T) {
	// pydicom: TestDataset::test_group_dataset
	ds := NewDataset()
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetString(Tag(0x00100020), "ID123")
	_ = ds.SetString(Tag(0x00080016), "1.2.3")

	group := ds.GroupElements(0x0010)
	if got := group.Len(); got != 2 {
		t.Fatalf("GroupElements(0x0010).Len() = %d, want 2", got)
	}
	if group.Has(Tag(0x00080016)) {
		t.Fatal("GroupElements(0x0010) contains an element from another group")
	}

	// pydicom: test_group_dataset_returns_copy -- mutating the group must not
	// reach back into the source dataset.
	_ = group.SetString(Tag(0x00100010), "Roe^Jane")
	if v, _ := ds.GetString(Tag(0x00100010)); v != "Doe^John" {
		t.Fatalf("source dataset changed through the group copy: %q", v)
	}
}

func TestDatasetRemovePrivateTagsSemantics(t *testing.T) {
	// pydicom: TestDataset::test_remove_private_tags,
	// test_remove_private_tags_in_sequence
	inner := NewDataset()
	_ = inner.SetString(Tag(0x00100010), "Doe^John")
	_ = inner.SetString(Tag(0x00091001), "private")

	ds := NewDataset()
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetString(Tag(0x00090010), "ACME 1.0")
	_ = ds.SetSequence(Tag(0x0040A730), NewSequence([]*Dataset{inner}))

	ds.RemovePrivateTags()

	if ds.Has(Tag(0x00090010)) {
		t.Fatal("top-level private element survived RemovePrivateTags")
	}
	if !ds.Has(Tag(0x00100010)) {
		t.Fatal("public element was removed")
	}
	seq, _ := ds.GetSequence(Tag(0x0040A730))
	item := seq.Get(0)
	if item.Has(Tag(0x00091001)) {
		t.Fatal("nested private element survived RemovePrivateTags")
	}
	if !item.Has(Tag(0x00100010)) {
		t.Fatal("nested public element was removed")
	}
}

func TestDatasetEqualSemantics(t *testing.T) {
	// pydicom: TestDataset::test_eq, test_ne
	a := newSemanticsDataset()
	b := newSemanticsDataset()
	if !a.Equal(b) {
		t.Fatal("Equal() = false for identical datasets")
	}

	c := newSemanticsDataset()
	_ = c.SetString(Tag(0x00100010), "Roe^Jane")
	if a.Equal(c) {
		t.Fatal("Equal() = true for datasets with different values")
	}

	d := NewDataset()
	_ = d.SetString(Tag(0x00100010), "Doe^John")
	if a.Equal(d) {
		t.Fatal("Equal() = true for datasets with different element counts")
	}
	if a.Equal(nil) {
		t.Fatal("Equal(nil) = true")
	}
}

func TestDatasetCloneIsIndependent(t *testing.T) {
	// pydicom: TestDataset::test_copy, test_deepcopy
	src := newSemanticsDataset()
	clone := src.Clone()
	if !src.Equal(clone) {
		t.Fatal("Clone() is not equal to its source")
	}

	_ = clone.SetString(Tag(0x00100010), "Roe^Jane")
	if v, _ := src.GetString(Tag(0x00100010)); v != "Doe^John" {
		t.Fatalf("source changed through the clone: %q", v)
	}
}

func TestDatasetSummaryOmitsSequenceItems(t *testing.T) {
	// Not pydicom TestDataset::test_top, which checks the parent dataset, not
	// formatting. This pins the property Summary exists for: no sequence items.
	inner := NewDataset()
	_ = inner.SetString(Tag(0x00100010), "Nested^Name")
	ds := NewDataset()
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetSequence(Tag(0x0040A730), NewSequence([]*Dataset{inner}))

	summary := ds.Summary()
	if !strings.Contains(summary, "Doe^John") {
		t.Fatalf("Summary() = %q, missing the top-level element", summary)
	}
	if strings.Contains(summary, "Nested^Name") {
		t.Fatalf("Summary() = %q, should not descend into sequence items", summary)
	}
}

func TestDatasetLinesIncludesSequenceItems(t *testing.T) {
	// pydicom: TestDataset::test_formatted_lines
	inner := NewDataset()
	_ = inner.SetString(Tag(0x00100020), "ID123")
	ds := NewDataset()
	_ = ds.SetString(Tag(0x00100010), "Doe^John")
	_ = ds.SetSequence(Tag(0x0040A730), NewSequence([]*Dataset{inner}))

	lines := ds.Lines(nil)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Doe^John") {
		t.Fatalf("Lines() = %q, missing the top-level element", joined)
	}
	if !strings.Contains(joined, "ID123") {
		t.Fatalf("Lines() = %q, missing the sequence item element", joined)
	}
}

func TestDatasetByKeywordSemantics(t *testing.T) {
	// pydicom: TestDataset::test_data_element
	ds := newSemanticsDataset()
	elem, ok := ds.ByKeyword("PatientName")
	if !ok {
		t.Fatal("ByKeyword(PatientName) not found")
	}
	if elem.Tag != Tag(0x00100010) {
		t.Fatalf("ByKeyword(PatientName).Tag = %s", elem.Tag)
	}
	if _, ok := ds.ByKeyword("SOPClassUID"); ok {
		t.Fatal("ByKeyword(SOPClassUID) found an absent element")
	}
	if _, ok := ds.ByKeyword("NotAKeyword"); ok {
		t.Fatal("ByKeyword(NotAKeyword) found something")
	}
}
