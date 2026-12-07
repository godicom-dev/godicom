package godicom

import "testing"

// Clone has to copy a multi-valued element's values, not just the pointer to
// them. cloneElementValue knew *Sequence and []byte and returned everything
// else as it was, so a cloned dataset shared its MultiValue with the original:
// Set on the copy changed the element that was cloned from.
func TestDatasetCloneCopiesMultiValue(t *testing.T) {
	original := NewMultiValue([]string{"ORIGINAL", "PRIMARY"})
	ds := NewDataset()
	ds.Set(NewElement(MustTag(0x00080008), VRCS, original))

	clone := ds.Clone()
	elem, ok := clone.Get(MustTag(0x00080008))
	if !ok {
		t.Fatal("clone is missing the element")
	}
	copied, ok := elem.Value.(*MultiValue[string])
	if !ok {
		t.Fatalf("cloned value is %T, want *MultiValue[string]", elem.Value)
	}
	if copied == original {
		t.Fatal("clone shares the MultiValue")
	}
	copied.Set(0, "CHANGED")
	if got := original.Get(0); got != "ORIGINAL" {
		t.Fatalf("editing the clone changed the original: %q", got)
	}
}

// The same hole existed one level down: a utility that moved a deferred
// element's bytes around must not be able to leave the clone sharing storage
// with the original, and the copy has to stay a *MultiValue[T] so every
// type-asserting reader still sees what it expects.
func TestCloneKeepsMultiValueDynamicType(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(MustTag(0x00283002), VRUS, NewMultiValue([]uint64{256, 0, 16})))

	elem, _ := ds.Clone().Get(MustTag(0x00283002))
	mv, ok := elem.Value.(*MultiValue[uint64])
	if !ok {
		t.Fatalf("cloned value is %T, want *MultiValue[uint64]", elem.Value)
	}
	if mv.Get(0) != 256 || mv.Len() != 3 {
		t.Fatalf("cloned values = %v, want [256 0 16]", mv.Slice())
	}
}

// SetCopy exists so a caller can hand an element to a dataset without giving it
// away. Every composite value has to be copied for that to mean anything.
func TestSetCopyIsolatesElement(t *testing.T) {
	t.Run("multi-value", func(t *testing.T) {
		original := NewMultiValue([]string{"A", "B"})
		elem := NewElement(MustTag(0x00080008), VRCS, original)

		ds := NewDataset()
		ds.SetCopy(elem)
		original.Set(0, "CHANGED")

		stored, _ := ds.Get(MustTag(0x00080008))
		if got := stored.Value.(*MultiValue[string]).Get(0); got != "A" {
			t.Fatalf("stored value followed the original: %q", got)
		}
	})

	t.Run("raw bytes", func(t *testing.T) {
		raw := []byte{1, 2, 3}
		elem := NewElement(MustTag(0x7FE00010), VROW, raw)

		ds := NewDataset()
		ds.SetCopy(elem)
		raw[0] = 99

		stored, _ := ds.Get(MustTag(0x7FE00010))
		if got := stored.Value.([]byte)[0]; got != 1 {
			t.Fatalf("stored bytes followed the original: %d", got)
		}
	})

	t.Run("sequence items", func(t *testing.T) {
		item := NewDataset()
		item.Set(NewElement(MustTag(0x00100020), VRLO, "ID"))
		elem := NewElement(MustTag(0x00081110), VRSQ, NewSequence([]*Dataset{item}))

		ds := NewDataset()
		ds.SetCopy(elem)
		item.Set(NewElement(MustTag(0x00100020), VRLO, "CHANGED"))

		stored, _ := ds.Get(MustTag(0x00081110))
		got, _ := stored.Value.(*Sequence).Get(0).GetString(MustTag(0x00100020))
		if got != "ID" {
			t.Fatalf("stored item followed the original: %q", got)
		}
	})

	t.Run("nil element", func(t *testing.T) {
		ds := NewDataset()
		ds.SetCopy(nil)
		if ds.Len() != 0 {
			t.Fatal("SetCopy(nil) stored something")
		}
	})
}

// Slice is the read accessor that cannot be used to change the element. If it
// returned the values it holds, sorting a value list would reorder the dataset.
func TestMultiValueSliceReturnsCopy(t *testing.T) {
	mv := NewMultiValue([]string{"B", "A"})
	out := mv.Slice()
	out[0], out[1] = out[1], out[0]
	if mv.Get(0) != "B" || mv.Get(1) != "A" {
		t.Fatalf("reordering the returned slice changed the values: %q", mv.Slice())
	}
	if grew := append(out, "C"); len(grew) != 3 {
		t.Fatalf("len(append(Slice(), ...)) = %d, want 3", len(grew))
	}
	if mv.Len() != 2 {
		t.Fatalf("appending to the returned slice changed Len(): %d", mv.Len())
	}
}

// ItemsCopy copies the item list, not the items. Appending to it or replacing
// an entry must not add an item to the sequence, and the test says so plainly
// rather than implying the datasets in it are copies.
func TestSequenceItemsCopyReturnsCopy(t *testing.T) {
	only := NewDataset()
	seq := NewSequence([]*Dataset{only})

	out := seq.ItemsCopy()
	out[0] = nil
	if grown := append(out, NewDataset()); len(grown) != 2 {
		t.Fatalf("len(append(ItemsCopy(), ...)) = %d, want 2", len(grown))
	}

	if seq.Len() != 1 {
		t.Fatalf("resizing the returned slice changed the sequence: Len() = %d", seq.Len())
	}
	if seq.Get(0) != only {
		t.Fatal("replacing an entry in the returned slice changed the sequence")
	}
}
