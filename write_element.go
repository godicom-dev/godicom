package godicom

import (
	"bytes"
	"fmt"
)

func writeElementFromRaw(fp *dicomIO, elem *Element, cc codecContext) error {
	if !cc.IsImplicitVR && IsAmbiguousVR(elem.VR) {
		return fmt.Errorf(
			"godicom: cannot write ambiguous VR %q for tag %s; set the correct VR or resolve it with CorrectAmbiguousVR",
			elem.VR, elem.Tag,
		)
	}
	if err := fp.WriteTag(elem.Tag); err != nil {
		return err
	}

	valueLength := uint32(len(elem.RawValue))
	isUndefinedLength := elem.IsUndefinedLength

	if cc.IsImplicitVR {
		length := valueLength
		if isUndefinedLength {
			length = 0xFFFFFFFF
		}
		if err := fp.WriteUint32(length); err != nil {
			return err
		}
	} else {
		if _, err := fp.Write([]byte(string(elem.VR))); err != nil {
			return err
		}
		if isUndefinedLength {
			if !usesExplicitVR16Length(elem.VR) {
				if _, err := fp.Write([]byte{0, 0}); err != nil {
					return err
				}
			}
			if _, err := fp.Write([]byte{0xFF, 0xFF, 0xFF, 0xFF}); err != nil {
				return err
			}
		} else if usesExplicitVR16Length(elem.VR) {
			if valueLength > 0xFFFF {
				return fmt.Errorf("godicom: value too long for VR %s with 16-bit length: %d", elem.VR, valueLength)
			}
			if err := fp.WriteUint16(uint16(valueLength)); err != nil {
				return err
			}
		} else {
			if _, err := fp.Write([]byte{0, 0}); err != nil {
				return err
			}
			if err := fp.WriteUint32(valueLength); err != nil {
				return err
			}
		}
	}

	if len(elem.RawValue) > 0 {
		if _, err := fp.Write(elem.RawValue); err != nil {
			return err
		}
	}

	if isUndefinedLength {
		if err := fp.WriteTag(SequenceDelimiterTag); err != nil {
			return err
		}
		if err := fp.WriteUint32(0); err != nil {
			return err
		}
	}

	return nil
}

func writeElement(fp *dicomIO, elem *Element, cc codecContext, reencodeValues bool) error {
	return writeElementState(fp, elem, cc, reencodeValues, newWriteState())
}

func writeElementState(fp *dicomIO, elem *Element, cc codecContext, reencodeValues bool, st *writeState) error {
	if st == nil {
		st = newWriteState()
	}
	logDebug(st.ctx, "data element",
		AttrTag, elem.Tag.String(),
		AttrVR, string(elem.VR),
		AttrUndefined, elem.IsUndefinedLength,
	)
	if elem.RawValue != nil && elem.VR != VRSQ && !reencodeValues {
		return writeElementFromRaw(fp, elem, cc)
	}

	if !IsStandardVR(elem.VR) && !IsAmbiguousVR(elem.VR) {
		return fmt.Errorf("godicom: unknown Value Representation %q", elem.VR)
	}

	if !cc.IsImplicitVR && IsAmbiguousVR(elem.VR) {
		return fmt.Errorf(
			"godicom: cannot write ambiguous VR %q for tag %s; set the correct VR or resolve it with CorrectAmbiguousVR",
			elem.VR, elem.Tag,
		)
	}

	fp.SetByteOrder(cc.IsLittleEndian)

	isSQ := elem.VR == VRSQ
	var seq *Sequence
	if isSQ {
		seq, _ = elem.Value.(*Sequence)
	}
	undefinedSQ := elem.IsUndefinedLength
	if isSQ && !undefinedSQ && seq != nil {
		undefinedSQ = seq.IsUndefinedLength
	}

	isCircular := false
	if isSQ && seq != nil {
		if st.visitingSequences != nil {
			_, isCircular = st.visitingSequences[seq]
		}
	}
	enteredSequence := false
	if isSQ && seq != nil && !isCircular {
		if st.visitingSequences == nil {
			st.visitingSequences = make(map[*Sequence]struct{})
		}
		st.visitingSequences[seq] = struct{}{}
		enteredSequence = true
	}
	if enteredSequence {
		defer delete(st.visitingSequences, seq)
	}

	// For defined-length SQs with items (and not circular), pre-compute content
	var sqBuf *bytes.Buffer
	if isSQ && !isCircular && !undefinedSQ {
		seq, ok := elem.Value.(*Sequence)
		if ok && seq != nil && !seq.IsEmpty() {
			sqBuf = new(bytes.Buffer)
			sqFp := newDicomWriter(sqBuf)
			sqFp.SetByteOrder(cc.IsLittleEndian)

			for i := 0; i < seq.Len(); i++ {
				item := seq.Get(i)
				if err := sqFp.WriteTag(ItemTag); err != nil {
					return err
				}
				var itemBuf bytes.Buffer
				itemFp := newDicomWriter(&itemBuf)
				itemFp.SetByteOrder(cc.IsLittleEndian)
				st.pushSeq(elem.Tag)
				st.setItem(i)
				err := writeDatasetState(itemFp, item, cc, reencodeValues, st)
				st.popSeq()
				if err != nil {
					return err
				}
				if err := sqFp.WriteUint32(uint32(itemBuf.Len())); err != nil {
					return err
				}
				if _, err := sqFp.Write(itemBuf.Bytes()); err != nil {
					return err
				}
			}
		}
	}

	// Write tag
	if err := fp.WriteTag(elem.Tag); err != nil {
		return err
	}

	// Get encoded value (nil for SQ)
	encoded, err := encodeValue(elem, cc, st)
	if err != nil {
		return err
	}

	// Pad to even length per PS3.5
	encoded = padToEven(elem.VR, encoded)

	// Write VR + length
	if cc.IsImplicitVR {
		length := uint32(len(encoded))
		if sqBuf != nil {
			length = uint32(sqBuf.Len())
		} else if isSQ && undefinedSQ {
			length = 0xFFFFFFFF
		}
		if err := fp.WriteUint32(length); err != nil {
			return err
		}
	} else {
		if _, err := fp.Write([]byte(string(elem.VR))); err != nil {
			return err
		}

		length := uint32(len(encoded))
		if sqBuf != nil {
			length = uint32(sqBuf.Len())
		} else if isSQ && undefinedSQ {
			length = 0xFFFFFFFF
		}

		if usesExplicitVR16Length(elem.VR) {
			if length > 0xFFFF {
				return fmt.Errorf("godicom: value too long for VR %s with 16-bit length: %d", elem.VR, length)
			}
			if err := fp.WriteUint16(uint16(length)); err != nil {
				return err
			}
		} else {
			if _, err := fp.Write([]byte{0, 0}); err != nil {
				return err
			}
			if err := fp.WriteUint32(length); err != nil {
				return err
			}
		}
	}

	// Write value content
	if sqBuf != nil {
		if _, err := fp.Write(sqBuf.Bytes()); err != nil {
			return err
		}
	} else if len(encoded) > 0 {
		if _, err := fp.Write(encoded); err != nil {
			return err
		}
	}

	// For undefined-length SQs, write items + delimiters. The length above
	// says undefined for exactly this case; a defined-length sequence has its
	// content in sqBuf, and a defined-length *empty* one has neither content
	// nor a delimiter — the delimiter after a length of 0 is a stray element
	// the reader then has to parse (pydicom reports it as tag (FFFE,E0DD) with
	// an unknown VR).
	if isSQ && undefinedSQ && sqBuf == nil {
		st.sqDepth++
		if !isCircular && st.sqDepth <= 100 {
			if seq, ok := elem.Value.(*Sequence); ok && seq != nil && !seq.IsEmpty() {
				for i := 0; i < seq.Len(); i++ {
					item := seq.Get(i)
					var itemBuf bytes.Buffer
					itemFp := newDicomWriter(&itemBuf)
					itemFp.SetByteOrder(cc.IsLittleEndian)
					st.pushSeq(elem.Tag)
					st.setItem(i)
					err := writeDatasetState(itemFp, item, cc, reencodeValues, st)
					st.popSeq()
					if err != nil {
						return err
					}
					if err := fp.WriteTag(ItemTag); err != nil {
						return err
					}
					if item.IsUndefinedLengthSequenceItem {
						if err := fp.WriteUint32(0xFFFFFFFF); err != nil {
							return err
						}
						if _, err := fp.Write(itemBuf.Bytes()); err != nil {
							return err
						}
						if err := fp.WriteTag(ItemDelimiterTag); err != nil {
							return err
						}
						if err := fp.WriteUint32(0); err != nil {
							return err
						}
					} else {
						if err := fp.WriteUint32(uint32(itemBuf.Len())); err != nil {
							return err
						}
						if _, err := fp.Write(itemBuf.Bytes()); err != nil {
							return err
						}
					}
				}
			}
		}
		st.sqDepth--
		if err := fp.WriteTag(SequenceDelimiterTag); err != nil {
			return err
		}
		if err := fp.WriteUint32(0); err != nil {
			return err
		}
	}

	return nil
}

func padToEven(vr VR, encoded []byte) []byte {
	if len(encoded)%2 == 0 {
		return encoded
	}
	var padByte byte
	if vr == VRUI || IsBinaryVR(vr) {
		padByte = 0x00
	} else {
		padByte = 0x20
	}
	return append(encoded, padByte)
}

// encodeValue renders elem's value to its on-the-wire bytes. It returns an error
// when the value cannot be represented in elem's VR at all -- a non-finite float
// in a DS, an integer wider than the VR's field, a Go type the VR has no encoding
// for -- rather than letting a value godicom's own validators reject reach the
// file. A value that is merely misspelled for its VR goes to st's diagnostic
// hook instead, which decides whether to write it or fail.
// isTextVR reports whether a VR's value is text on the wire. A []byte Value
// for one of these is pre-encoded text — what the reader keeps when it cannot
// parse the value — not binary samples.
func isTextVR(vr VR) bool {
	switch vr {
	case VRAE, VRAS, VRCS, VRDA, VRDS, VRDT, VRIS, VRLO, VRLT, VRPN,
		VRSH, VRST, VRTM, VRUC, VRUI, VRUR, VRUT:
		return true
	}
	return false
}

func encodeValue(elem *Element, cc codecContext, st *writeState) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}

	// An element whose value could not be parsed when it was read keeps its
	// encoded bytes as []byte. For a text VR those bytes are the value: the
	// charset work and any even-length padding happened on the way out, and
	// refusing to write them back would make a file godicom can read
	// un-writable.
	if b, ok := elem.Value.([]byte); ok && isTextVR(elem.VR) {
		return b, nil
	}

	le := cc.IsLittleEndian
	switch elem.VR {
	case VRAE, VRAS, VRCS, VRDA, VRDT, VRLO, VRLT, VRSH, VRST, VRTM, VRUC, VRUR, VRUT:
		encoded, err := encodeStringWithCharsets(elem, cc.Charsets)
		if err != nil {
			return nil, err
		}
		if err := reportInvalidStringValue(elem, st); err != nil {
			return nil, err
		}
		return encoded, nil
	case VRDS, VRIS:
		encoded, err := encodeNumberString(elem)
		if err != nil {
			return nil, err
		}
		if err := reportInvalidNumberString(elem, encoded, st); err != nil {
			return nil, err
		}
		return encoded, nil
	case VRUI:
		encoded, err := encodeStringWithCharsets(elem, cc.Charsets)
		if err != nil {
			return nil, err
		}
		if err := reportInvalidStringValue(elem, st); err != nil {
			return nil, err
		}
		return encoded, nil
	case VRPN:
		encoded, err := encodePNWithCharsets(elem, cc.Charsets)
		if err != nil {
			return nil, err
		}
		if err := reportInvalidStringValue(elem, st); err != nil {
			return nil, err
		}
		return encoded, nil
	case VRFD:
		return encodeFloats(elem, le, 8)
	case VRFL:
		return encodeFloats(elem, le, 4)
	case VRUL:
		return encodeInts(elem, le, 4, false)
	case VRUS:
		return encodeInts(elem, le, 2, false)
	case VRUV:
		return encodeInts(elem, le, 8, false)
	case VRSL:
		return encodeInts(elem, le, 4, true)
	case VRSS:
		return encodeInts(elem, le, 2, true)
	case VRSV:
		return encodeInts(elem, le, 8, true)
	case VRAT:
		return encodeAT(elem, le)
	case VROB, VROD, VROF, VROL, VROW, VROV, VRUN:
		return encodeBytes(elem)
	case VRSQ:
		return nil, nil // Handled separately
	default:
		// Every standard VR has a case above, and the element writer has already
		// refused an unknown VR, so what reaches here is an ambiguous VR under an
		// implicit-VR transfer syntax. Its value bytes depend on which of its VRs
		// it turns out to be -- a US-or-SS holding 512 is two bytes, not "512" --
		// so encoding it as text would write a value the reader cannot reconstruct.
		// Byte-preserving round trips never get here: an element that still holds
		// its RawValue is written verbatim before this point.
		if IsAmbiguousVR(elem.VR) {
			return nil, fmt.Errorf("godicom: tag %s has ambiguous VR %q, which has no encoding until it is resolved; call CorrectAmbiguousVR or set the concrete VR", elem.Tag, elem.VR)
		}
		return nil, fmt.Errorf("godicom: tag %s has VR %q, which is not a standard VR and has no encoding", elem.Tag, elem.VR)
	}
}
