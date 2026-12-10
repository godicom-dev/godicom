package godicom

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
)

func hasExplicitVRAt(data []byte, pos int64) bool {
	if pos+6 > int64(len(data)) {
		return false
	}
	rawVR := data[pos+4 : pos+6]
	return rawVR[0] >= 0x41 && rawVR[0] <= 0x5A && rawVR[1] >= 0x41 && rawVR[1] <= 0x5A
}

func inflateRaw(data []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(data))
	// The reader is backed by memory: Close has nothing to flush and cannot fail.
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}

func readTagBytes(data []byte, pos int64, isLittleEndian bool) Tag {
	var order binary.ByteOrder = binary.LittleEndian
	if !isLittleEndian {
		order = binary.BigEndian
	}
	group := order.Uint16(data[pos : pos+2])
	element := order.Uint16(data[pos+2 : pos+4])
	return NewTag(int(group), int(element))
}

// decideElement is the one place a read decides what to do with an element whose
// header it has just decoded. Every loop -- the two over a byte slice and the one
// over a ReaderAt -- calls it at the same point, immediately after
// decodeElementHeader, so the three agree on the answer by construction rather
// than by three copies of the same condition staying in step.
//
// It is called before the value is read. Diagnostics are not suppressed for a
// skipped element: they describe the file, not the subset the caller chose to
// keep, and a caller narrowing a read has no reason to stop hearing that the
// bytes are malformed. An ElementStop is the exception, because the element it
// stops at is not parsed at all.
//
// enc and valueStart fill in the RawDataElement handed to the hook; rc supplies
// the enclosing sequence path, which is empty at the top level.
func decideElement(
	opts *ReadOptions,
	rc *readContext,
	h elementHeader,
	tag Tag,
	valueStart int64,
	enc EncodingInfo,
) ElementAction {
	if opts == nil {
		return ElementKeep
	}
	var path []PathStep
	if rc != nil {
		path = rc.seqPath
	}
	// The File Meta carries the transfer syntax the rest of the file is encoded
	// in, and Specific Character Set decides how every text value after it
	// decodes. Skipping either changes what the remaining elements mean, not just
	// how many are kept, so neither is offered to any of the three mechanisms
	// below.
	if tag.Group() == 0x0002 || tag == TagCharset {
		return ElementKeep
	}
	if opts.StopBeforePixels && tag == tagPixelData {
		return ElementStop
	}
	// SpecificTags filters the top-level dataset only. pydicom scopes it the same
	// way -- read_sequence_item calls read_dataset without passing specific_tags --
	// and the alternative is worse than merely different: filtering inside a
	// sequence keeps the sequence element and empties its items, which is a
	// dataset no file could have produced.
	if len(opts.SpecificTags) > 0 && len(path) == 0 {
		found := false
		for _, specificTag := range opts.SpecificTags {
			if tag == specificTag {
				found = true
				break
			}
		}
		if !found {
			return ElementSkip
		}
	}
	if opts.OnElement == nil {
		return ElementKeep
	}
	// In source coordinates, the same way a Diagnostic reports its Offset: the
	// streaming reader parses a sequence out of a chunk it copied, so the position
	// the loop holds is relative to that chunk and means nothing to a caller
	// holding the file.
	if rc != nil {
		valueStart += rc.baseOffset
	}
	return opts.OnElement(RawDataElement{
		Tag:            tag,
		VR:             h.VR,
		Length:         h.Length,
		ValueTell:      valueStart,
		IsImplicitVR:   enc.IsImplicitVR,
		IsLittleEndian: enc.IsLittleEndian,
		IsRaw:          true,
	}, path)
}

func creatorStringFromElement(elem *Element) string {
	if elem == nil || elem.Value == nil {
		return ""
	}
	switch v := elem.Value.(type) {
	case string:
		return strings.TrimRight(v, " ")
	case []byte:
		return strings.TrimRight(string(v), " \x00")
	default:
		return strings.TrimRight(fmt.Sprintf("%v", v), " ")
	}
}

func privateCreatorFromElements(elements []*Element, tag Tag) string {
	creatorTag := tag.PrivateCreator()
	for i := len(elements) - 1; i >= 0; i-- {
		if elements[i].Tag == creatorTag {
			return creatorStringFromElement(elements[i])
		}
	}
	return ""
}

func privateCreatorFromDataset(ds *Dataset, tag Tag) string {
	if ds == nil {
		return ""
	}
	if elem, ok := ds.elements[tag.PrivateCreator()]; ok {
		return creatorStringFromElement(elem)
	}
	return ""
}

func shouldReadUndefinedLengthAsSequence(vr VR) bool {
	if vr == VRSQ || vr == "" {
		return true
	}
	// PS3.5 6.2.2: undefined-length UN values are encoded as sequences.
	// Private tags resolve to UN via LookupVR and follow the same rule.
	if vr == VRUN {
		return true
	}
	return false
}

// skipUndefinedLengthValue reports where the element after an undefined-length
// value at offset begins, without materialising the value. It mirrors the two
// shapes the reading path handles: a well-formed item stream (PS3.5 A.4), and
// anything else, where the only thing to go on is the Sequence Delimiter.
func skipUndefinedLengthValue(data []byte, offset int64, isLittleEndian bool) int64 {
	if _, endPos, ok := scanEncapsulatedPixelData(data, offset, isLittleEndian); ok {
		return endPos
	}
	return scanUntilDelimiter(data, offset, SequenceDelimiterTag, isLittleEndian)
}

func readBytesUntilDelimiter(data []byte, offset int64, delimiter Tag, isLittleEndian bool) (value []byte, endPos int64) {
	pos := offset
	for pos+4 <= int64(len(data)) {
		if readTagBytes(data, pos, isLittleEndian) == delimiter {
			return append([]byte(nil), data[offset:pos]...), pos + 8
		}
		pos++
	}
	// The scan ran to the end without meeting the delimiter: the value is
	// everything the slice holds and the next element begins after it. The
	// trailing bytes that do not fit a whole tag are part of the value, not
	// the start of a header -- returning short would have the caller parse
	// three bytes of value as an element header.
	return append([]byte(nil), data[offset:]...), int64(len(data))
}

// scanUntilDelimiter is readBytesUntilDelimiter without the copy: it returns
// only where the next element begins.
func scanUntilDelimiter(data []byte, offset int64, delimiter Tag, isLittleEndian bool) int64 {
	pos := offset
	for pos+4 <= int64(len(data)) {
		if readTagBytes(data, pos, isLittleEndian) == delimiter {
			return pos + 8
		}
		pos++
	}
	return int64(len(data))
}

// readEncapsulatedPixelData reads undefined-length encapsulated pixel data
// (PS3.5 A.4) as a contiguous item stream ending before the sequence delimiter.
func readEncapsulatedPixelData(data []byte, offset int64, isLittleEndian bool) (value []byte, endPos int64, ok bool) {
	valueEnd, endPos, ok := scanEncapsulatedPixelData(data, offset, isLittleEndian)
	if !ok {
		return nil, offset, false
	}
	return append([]byte(nil), data[offset:valueEnd]...), endPos, true
}

// scanEncapsulatedPixelData walks the item stream readEncapsulatedPixelData
// decodes and reports where the value ends and where the next element begins,
// without copying the items. Skipping an encapsulated element -- a caller after
// the index tags of a file whose Pixel Data is compressed -- needs the second
// number and nothing else, and that value is the largest in the file.
func scanEncapsulatedPixelData(data []byte, offset int64, isLittleEndian bool) (valueEnd, endPos int64, ok bool) {
	pos := offset
	for pos+4 <= int64(len(data)) {
		tag := readTagBytes(data, pos, isLittleEndian)
		if tag == SequenceDelimiterTag {
			if pos+8 > int64(len(data)) {
				return 0, offset, false
			}
			return pos, pos + 8, true
		}
		if tag != ItemTag {
			return 0, offset, false
		}
		if pos+8 > int64(len(data)) {
			return 0, offset, false
		}
		var itemLen uint32
		if isLittleEndian {
			itemLen = binary.LittleEndian.Uint32(data[pos+4 : pos+8])
		} else {
			itemLen = binary.BigEndian.Uint32(data[pos+4 : pos+8])
		}
		if itemLen == 0xFFFFFFFF {
			return 0, offset, false
		}
		pos += 8 + int64(itemLen)
		if pos > int64(len(data)) {
			return 0, offset, false
		}
	}
	return 0, offset, false
}

func cloneElementBytes(value []byte) []byte {
	return append([]byte(nil), value...)
}

func assignElementBytes(elem *Element, value []byte, vr VR, cc codecContext, rc *readContext, valueStart int64) error {
	return assignElementBytesWithOwnership(elem, value, vr, cc, rc, valueStart, false)
}

// assignOwnedElementBytes is assignElementBytes for a value whose bytes belong
// to this read: the parser allocated them, or copied them out already.
func assignOwnedElementBytes(elem *Element, value []byte, vr VR, cc codecContext, rc *readContext, valueStart int64) error {
	return assignElementBytesWithOwnership(elem, value, vr, cc, rc, valueStart, true)
}

// newRawDataElement describes one element the way pydicom's RawDataElement
// does at conversion time. It returns a value, not a pointer: the default read
// path only hands it to code that reads it, so it stays in the caller's frame,
// while a ConvertValue hook is given its address and may keep it.
func newRawDataElement(elem *Element, value []byte, vr VR, cc codecContext) RawDataElement {
	return RawDataElement{
		Tag:            elem.Tag,
		VR:             vr,
		Length:         uint32(len(value)),
		Value:          value,
		IsImplicitVR:   cc.IsImplicitVR,
		IsLittleEndian: cc.IsLittleEndian,
		IsRaw:          true,
	}
}

// assignElementBytesWithOwnership converts one element and decides what
// RawValue keeps.
//
// RawValue is the encoded bytes of the element. When the value *is* those bytes
// -- every binary VR, and a value whose conversion failed -- RawValue is the
// same slice as Value: a second copy of bytes the element already holds buys
// nothing, and for pixel data it costs the size of the file. Sharing is also
// what makes an in-place edit of a pixel value show up in what Save writes;
// with two arrays the writer's RawValue-first rule silently dropped the edit.
// A value that converted to something else (text, numbers) keeps a separate
// RawValue, which points into the source buffer when this read owns it and is
// cloned when it does not.
//
// A ConvertValue hook overrides both cases: it may edit raw.Value before
// converting, so RawValue is cloned first and stays the record of what the file
// said. That is the one place the element holds two arrays on purpose.
func assignElementBytesWithOwnership(
	elem *Element,
	value []byte,
	vr VR,
	cc codecContext,
	rc *readContext,
	valueStart int64,
	valueOwned bool,
) error {
	hooks := rc.hooksFrom()
	hooked := hooks != nil && hooks.ConvertValue != nil
	owned := valueOwned || (rc != nil && rc.owned)
	if hooked {
		elem.RawValue = cloneElementBytes(value)
	}
	var decodeCharsets []string
	if vrUsesCharacterSet(vr) {
		decodeCharsets = cc.Charsets
	}
	// Two branches, not one, because of where raw lives. A ConvertValue hook
	// takes *RawDataElement and may hold on to it, so that one has to escape;
	// the default path only hands it to a converter that never keeps it, and
	// builds it here in the caller's frame. Written as one variable the escape
	// analysis marks it heap for both paths, which cost one 48-byte object per
	// element -- 257 of them on CT_small, 16% of all objects.
	var (
		converted any
		err       error
		// convertedVR is the VR the value was converted under: the hook is
		// allowed to switch it (RetryValue does), the default path is not.
		convertedVR = vr
	)
	if hooks != nil && hooks.ConvertValue != nil {
		raw := newRawDataElement(elem, value, vr, cc)
		converted, err = hooks.ConvertValue(&raw, decodeCharsets, func() (any, error) {
			return convertValueWithCharsets(&raw, decodeCharsets)
		})
		convertedVR = raw.VR
	} else {
		raw := newRawDataElement(elem, value, vr, cc)
		converted, err = convertValueWithCharsets(&raw, decodeCharsets)
	}
	if err != nil {
		if !hooked {
			// Value is these bytes, so RawValue is too.
			elem.RawValue = value
		}
		// Keep the historical fallback -- the raw bytes as the element value,
		// with RawValue still intact -- but stop pretending the conversion
		// succeeded. A strict caller can now reject the dataset before its
		// text is written back in the wrong encoding.
		elem.Value = value
		if !vrUsesCharacterSet(vr) {
			return nil
		}
		return rc.reportInvalidCharacterData(elem.Tag, vr, valueStart, err)
	}
	if !hooked {
		if _, isBytes := converted.([]byte); isBytes || owned {
			elem.RawValue = value
		} else {
			elem.RawValue = cloneElementBytes(value)
		}
	}
	elem.Value = converted
	// A ConvertValue hook that switched VRs -- RetryValue is the one that
	// ships -- records the VR the value converted under, pydicom's
	// data["VR"] = candidate, so the element and its value agree. Without a
	// hook convertedVR is vr, and the check costs a comparison.
	if convertedVR != vr {
		elem.VR = convertedVR
		vr = convertedVR
	}
	// A mode the caller set has the value checked against PS3.5 Table 6.2-1
	// now that it is a Go value; the wrong-length bytes that never converted
	// are not checked, because what they hold is not a value.
	if err := rc.validateElementValue(elem, vr, valueStart); err != nil {
		return err
	}
	// The value decoded, which for the default repertoire proves nothing: every
	// byte sequence "decodes" when the set is not used at all. Ask the other
	// question, and only when the caller said they want it answered.
	return rc.checkDefaultCharacterSet(elem.Tag, vr, valueStart, value, decodeCharsets)
}
