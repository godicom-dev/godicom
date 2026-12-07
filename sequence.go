package godicom

// GetSequence holds a list of Dataset items (for VR SQ).
//
// It is not safe for concurrent use; see the package documentation. Read items
// with Get (or ItemsCopy for a copy of the list), and add them with Append.
type Sequence struct {
	items             []*Dataset
	IsUndefinedLength bool
	owner             *Dataset // dataset that directly contains this sequence element
}

// NewSequence wraps items as a sequence.
//
// It takes ownership of items: the Sequence stores the slice it was given
// rather than copying it, so the caller must not modify items afterwards. Each
// item becomes reachable from the sequence, and its parent is set when the
// sequence is stored with Dataset.Set.
func NewSequence(items []*Dataset) *Sequence {
	return &Sequence{items: items}
}

// Len returns the number of items.
func (s *Sequence) Len() int { return len(s.items) }

// Get returns the item at i. It panics for an index out of range, like a slice.
func (s *Sequence) Get(i int) *Dataset { return s.items[i] }

// Append adds ds at the end and records itself as the item's parent.
func (s *Sequence) Append(ds *Dataset) {
	if ds != nil {
		ds.parent = s
	}
	s.items = append(s.items, ds)
}

// IsEmpty reports whether the sequence holds no items.
func (s *Sequence) IsEmpty() bool { return len(s.items) == 0 }

// ItemsCopy returns a copy of the item list.
//
// The items themselves are the same *Dataset values: this copies the list, not
// the datasets in it, so it prevents a caller from appending into the
// sequence's slice or reordering it, not from modifying an item. Use Get to
// read one item without a copy, and Clone on an item to modify a copy of it.
func (s *Sequence) ItemsCopy() []*Dataset {
	out := make([]*Dataset, len(s.items))
	copy(out, s.items)
	return out
}
