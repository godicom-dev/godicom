package godicom

// MultiValue holds a DICOM multi-valued element.
// All items must be of the same type.
type MultiValue[T any] struct {
	values []T
}

func NewMultiValue[T any](items []T) *MultiValue[T] {
	return &MultiValue[T]{values: items}
}

func (mv *MultiValue[T]) Values() []T    { return mv.values }
func (mv *MultiValue[T]) Len() int       { return len(mv.values) }
func (mv *MultiValue[T]) Get(i int) T    { return mv.values[i] }
func (mv *MultiValue[T]) Set(i int, v T) { mv.values[i] = v }
func (mv *MultiValue[T]) Append(v T)     { mv.values = append(mv.values, v) }
func (mv *MultiValue[T]) IsEmpty() bool  { return len(mv.values) == 0 }

// multiValue is the type-independent view of a MultiValue[T]. Go methods cannot
// carry type parameters, so Len() alone cannot be reached through a type
// assertion; code that has to ask "how many values does this element hold" or
// "what are they" -- Element.VM, Element.Equal, Dataset.GetFloats -- asks this
// interface instead of enumerating every T it knows about.
//
// That enumeration is what kept drifting: the decoder produces MultiValue[uint64]
// for a multi-valued US, while the switch in VM listed only uint16 and uint32, so
// a three-valued LUT Descriptor reported VM 1. A new MultiValue[T] instantiation
// now works everywhere without touching these call sites.
type multiValue interface {
	Len() int
	items() []any
}

// items returns the values as interface{}, for the callers above to inspect one
// by one. It allocates a slice of T-sized headers per call and is not on the
// pixel path: an element is only ever a MultiValue when it is not raw bytes.
func (mv *MultiValue[T]) items() []any {
	out := make([]any, len(mv.values))
	for i, v := range mv.values {
		out[i] = v
	}
	return out
}
