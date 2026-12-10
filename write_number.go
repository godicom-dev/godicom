package godicom

import (
	"encoding/binary"
	"fmt"
	"math"
)

// floatValue reduces one float value of any Go width to float64, which is the
// width encodeFloats works in before narrowing to FL or FD.
func floatValue(elem *Element, val any) (float64, error) {
	switch x := val.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	}
	return 0, unencodableValue(elem, val)
}

func encodeFloats(elem *Element, le bool, size int) ([]byte, error) {
	var order binary.ByteOrder = binary.LittleEndian
	if !le {
		order = binary.BigEndian
	}

	// A multi-valued element goes through the multiValue interface, so a US-style
	// MultiValue[uint16] and a MultiValue[float64] both encode: the per-type cases
	// this replaces listed two instantiations and refused the rest.
	var floats []float64
	if mv, ok := elem.Value.(multiValue); ok {
		floats = make([]float64, mv.Len())
		for i := 0; i < mv.Len(); i++ {
			f, err := floatValue(elem, mv.item(i))
			if err != nil {
				return nil, err
			}
			floats[i] = f
		}
	} else {
		switch v := elem.Value.(type) {
		case float64:
			floats = []float64{v}
		case float32:
			floats = []float64{float64(v)}
		case int:
			floats = []float64{float64(v)}
		default:
			return nil, unencodableValue(elem, elem.Value)
		}
	}

	buf := make([]byte, len(floats)*size)
	for i, f := range floats {
		if size == 4 {
			order.PutUint32(buf[i*4:], math.Float32bits(float32(f)))
		} else {
			order.PutUint64(buf[i*8:], math.Float64bits(f))
		}
	}
	return buf, nil
}

// intValue reduces one integer value of any Go width to uint64, which is the
// width encodeInts range-checks against the VR before narrowing. Signedness is
// not checked here: a negative int arrives as its two's complement bit pattern
// and intFitsVR reads it back as int64.
func intValue(elem *Element, val any) (uint64, error) {
	switch x := val.(type) {
	case int:
		return uint64(x), nil
	case int8:
		return uint64(x), nil
	case uint8:
		return uint64(x), nil
	case int16:
		return uint64(x), nil
	case uint16:
		return uint64(x), nil
	case uint32:
		return uint64(x), nil
	case int32:
		return uint64(x), nil
	case int64:
		return uint64(x), nil
	case uint64:
		return x, nil
	}
	return 0, unencodableValue(elem, val)
}

func encodeInts(elem *Element, le bool, size int, signed bool) ([]byte, error) {
	var order binary.ByteOrder = binary.LittleEndian
	if !le {
		order = binary.BigEndian
	}

	var ints []uint64
	if mv, ok := elem.Value.(multiValue); ok {
		ints = make([]uint64, mv.Len())
		for i := 0; i < mv.Len(); i++ {
			n, err := intValue(elem, mv.item(i))
			if err != nil {
				return nil, err
			}
			ints[i] = n
		}
	} else {
		switch v := elem.Value.(type) {
		case int:
			ints = []uint64{uint64(v)}
		case int8:
			ints = []uint64{uint64(v)}
		case uint8:
			ints = []uint64{uint64(v)}
		case int16:
			ints = []uint64{uint64(v)}
		case uint16:
			ints = []uint64{uint64(v)}
		case uint32:
			ints = []uint64{uint64(v)}
		case int32:
			ints = []uint64{uint64(v)}
		case int64:
			ints = []uint64{uint64(v)}
		case uint64:
			ints = []uint64{v}
		case []int:
			for _, x := range v {
				ints = append(ints, uint64(x))
			}
		case []int64:
			for _, x := range v {
				ints = append(ints, uint64(x))
			}
		case []uint16:
			for _, x := range v {
				ints = append(ints, uint64(x))
			}
		case []uint32:
			for _, x := range v {
				ints = append(ints, uint64(x))
			}
		case []uint64:
			ints = append(ints, v...)
		default:
			return nil, unencodableValue(elem, elem.Value)
		}
	}

	buf := make([]byte, len(ints)*size)
	for i, v := range ints {
		if !intFitsVR(v, size, signed) {
			return nil, fmt.Errorf("godicom: value %d does not fit in %s for tag %s",
				int64(v), elem.VR, elem.Tag)
		}
		switch size {
		case 2:
			order.PutUint16(buf[i*2:], uint16(v))
		case 4:
			order.PutUint32(buf[i*4:], uint32(v))
		case 8:
			order.PutUint64(buf[i*8:], v)
		}
	}
	return buf, nil
}

// intFitsVR reports whether v can be stored in size bytes without changing its
// value. The switch that collects integers is deliberately permissive -- Go has
// no implicit conversions, so a caller who wrote uint32(7) for a US meant the
// number 7 -- but permissive types must not become permissive ranges: a US that
// holds 70000 would read back as 4464, and a silent wrong number is worse than
// a refused write. pydicom refuses the same values at pack time (`'H' format
// requires 0 <= number <= 65535`).
//
// Signed values arrive as the bit pattern of an int, so they are interpreted
// back through int64 before the range check. Size 8 always fits: the widest Go
// integer an SV or UV can be set from is 64 bits, and the check exists for the
// narrow VRs only.
func intFitsVR(v uint64, size int, signed bool) bool {
	switch size {
	case 2:
		if signed {
			n := int64(v)
			return n >= math.MinInt16 && n <= math.MaxInt16
		}
		return v <= math.MaxUint16
	case 4:
		if signed {
			n := int64(v)
			return n >= math.MinInt32 && n <= math.MaxInt32
		}
		return v <= math.MaxUint32
	}
	return true
}

// unencodableValue reports a value whose Go type has no encoding for the
// element's VR. Before this existed the encoders returned nil for such a value
// and the writer emitted a zero-length element, which turns a type mistake into
// data loss that only a reader can notice.
func unencodableValue(elem *Element, value any) error {
	return fmt.Errorf("godicom: cannot encode %T value as %s for tag %s",
		value, elem.VR, elem.Tag)
}

// tagValue reduces one attribute-tag value to a Tag. AT holds tags, and a caller
// who wrote the tag as an int meant the same 32 bits.
func tagValue(elem *Element, val any) (Tag, error) {
	switch x := val.(type) {
	case Tag:
		return x, nil
	case int:
		return Tag(x), nil
	}
	return 0, unencodableValue(elem, val)
}

func encodeAT(elem *Element, le bool) ([]byte, error) {
	var order binary.ByteOrder = binary.LittleEndian
	if !le {
		order = binary.BigEndian
	}

	var tags []Tag
	if mv, ok := elem.Value.(multiValue); ok {
		tags = make([]Tag, mv.Len())
		for i := 0; i < mv.Len(); i++ {
			t, err := tagValue(elem, mv.item(i))
			if err != nil {
				return nil, err
			}
			tags[i] = t
		}
	} else {
		switch v := elem.Value.(type) {
		case Tag:
			tags = []Tag{v}
		case int:
			tags = []Tag{Tag(v)}
		case []Tag:
			tags = v
		case []int:
			for _, x := range v {
				tags = append(tags, Tag(x))
			}
		default:
			return nil, unencodableValue(elem, elem.Value)
		}
	}

	// PS3.5 7.1.1: AT is a pair of 16-bit values (group then element), not one
	// 32-bit value. The two differ under little endian, and convertTag reads the
	// pair form, so encoding a uint32 here round-trips with the halves swapped.
	buf := make([]byte, len(tags)*4)
	for i, t := range tags {
		order.PutUint16(buf[i*4:], uint16(t.Group()))
		order.PutUint16(buf[i*4+2:], uint16(t.Element()))
	}
	return buf, nil
}

func encodeBytes(elem *Element) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	switch v := elem.Value.(type) {
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	}
	return nil, unencodableValue(elem, elem.Value)
}
