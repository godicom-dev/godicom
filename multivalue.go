package godicom

// MultiValue holds a DICOM multi-valued element.
// All items must be of the same type.
//
// It is not safe for concurrent use; see the package documentation. Read values
// with Get, or Slice for a copy, and modify them with Set and Append.
type MultiValue[T any] struct {
	values []T
}

// NewMultiValue wraps items as a multi-valued element.
//
// It takes ownership of items: the MultiValue stores the slice it was given
// rather than copying it, so the caller must not modify items afterwards. That
// is the same contract as append or bytes.NewBuffer, and it is what keeps the
// decoder from copying every value it just parsed. To keep the two independent,
// pass a copy in.
func NewMultiValue[T any](items []T) *MultiValue[T] {
	return &MultiValue[T]{values: items}
}

// Len returns the number of values.
func (mv *MultiValue[T]) Len() int { return len(mv.values) }

// Get returns the value at i. It panics for an index out of range, like a slice.
func (mv *MultiValue[T]) Get(i int) T { return mv.values[i] }

// Set replaces the value at i.
func (mv *MultiValue[T]) Set(i int, v T) { mv.values[i] = v }

// Append adds v at the end.
func (mv *MultiValue[T]) Append(v T) { mv.values = append(mv.values, v) }

// IsEmpty reports whether the element holds no values.
func (mv *MultiValue[T]) IsEmpty() bool { return len(mv.values) == 0 }

// Slice returns a copy of the values.
//
// It is a copy because a MultiValue is the element's value: handing out the
// slice it holds would let a caller reorder or overwrite the dataset's values
// through what looks like a read. Read the values with Get when a copy is not
// needed, and Slice when they go somewhere that might mutate them.
func (mv *MultiValue[T]) Slice() []T {
	out := make([]T, len(mv.values))
	copy(out, mv.values)
	return out
}

// multiValue is the type-independent view of a MultiValue[T]. Go methods cannot
// carry type parameters, so Len() alone cannot be reached through a type
// assertion; code that has to ask "how many values does this element hold",
// "what are they" or "give me a copy" -- Element.VM, Element.Equal,
// Dataset.GetFloats, the encoders, cloneElementValue -- asks this interface
// instead of enumerating every T it knows about.
//
// That enumeration is what kept drifting. The decoder produces MultiValue[uint64]
// for a multi-valued US, while the switch in VM listed only uint16 and uint32, so
// a three-valued LUT Descriptor reported VM 1. The encoders had the same hole
// from the other side: they listed MultiValue[uint64] for US and refused the
// MultiValue[uint16] a caller would naturally build. A new MultiValue[T]
// instantiation now works everywhere without touching these call sites.
type multiValue interface {
	Len() int
	isNil() bool
	item(i int) any
	items() []any
	clone() multiValue
}

// isNil reports whether mv is a nil *MultiValue[T].
//
// A nil pointer still satisfies multiValue, but every other method reads
// mv.values, so the nil has to be caught before one of them runs.
func (mv *MultiValue[T]) isNil() bool { return mv == nil }

// asMultiValue returns the type-independent view of v, and false when v is not
// a MultiValue or is a nil one.
//
// Call sites ask this rather than type-asserting multiValue, so that a nil
// *MultiValue[T] reads as "no multi-value here" instead of yielding a container
// whose every method panics.
func asMultiValue(v any) (multiValue, bool) {
	mv, ok := v.(multiValue)
	if !ok || mv.isNil() {
		return nil, false
	}
	return mv, true
}

// item returns value i as any, without building a slice first.
//
// items() exists for the callers that hand the whole set on (VM, Equal), but a
// caller that only walks the values in order -- which is what every encoder
// does -- would pay one []any header per value to throw the slice away. That
// matters for the large multi-valued elements: a LUT Data or Real World Value
// element can hold tens of thousands of values.
func (mv *MultiValue[T]) item(i int) any { return mv.values[i] }

// items returns the values as any, for the callers above to inspect one
// by one. It allocates a slice of T-sized headers per call and is not on the
// pixel path: an element is only ever a MultiValue when it is not raw bytes.
func (mv *MultiValue[T]) items() []any {
	out := make([]any, len(mv.values))
	for i, v := range mv.values {
		out[i] = v
	}
	return out
}

// clone returns a MultiValue[T] with its own copy of the values. The dynamic
// type is the same T, so a caller that type-asserts the result still sees
// *MultiValue[T].
func (mv *MultiValue[T]) clone() multiValue {
	out := make([]T, len(mv.values))
	copy(out, mv.values)
	return &MultiValue[T]{values: out}
}
