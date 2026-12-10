package godicom

import "encoding/binary"

// readSequenceItems reads an undefined-length sequence, stopping at a Sequence
// Delimiter or the first non-Item tag. An error means a diagnostic hook rejected
// something inside the sequence and the whole parse is being abandoned; the
// partial sequence is still returned so callers need not special-case it.
func readSequenceItems(data []byte, offset int64, cc codecContext, opts *ReadOptions, ctx *readContext) (*Sequence, int64, error) {
	seq, newPos, err := readSequenceItemsUntil(data, offset, int64(len(data)), true, cc, opts, ctx)
	seq.IsUndefinedLength = true
	return seq, newPos, err
}

func readDefinedLengthSequence(data []byte, offset int64, length uint32, cc codecContext, opts *ReadOptions, ctx *readContext) (*Sequence, int64, error) {
	return readSequenceItemsUntil(
		data,
		offset,
		offset+int64(length),
		false,
		cc,
		opts,
		ctx,
	)
}

func readSequenceItemsUntil(
	data []byte,
	offset int64,
	end int64,
	undefinedLength bool,
	cc codecContext,
	opts *ReadOptions,
	ctx *readContext,
) (*Sequence, int64, error) {
	seq := NewSequence(nil)
	seq.IsUndefinedLength = undefinedLength
	pos := offset

	for pos+8 <= end && pos+4 <= int64(len(data)) {
		currentTag := readTagBytes(data, pos, cc.IsLittleEndian)

		if currentTag == SequenceDelimiterTag {
			logDebug(ctx.logCtx(), "End of Sequence", AttrOffset, pos, AttrOffsetHex, offsetHex(pos))
			pos += 8
			break
		}

		if currentTag != ItemTag {
			break
		}

		// The Item tag's file offset. DICOMDIR (0004,1400) and (0004,1420) point
		// here. A streaming read parses a copied chunk, so the index in that
		// chunk is shifted back by the same base the diagnostics use.
		itemOffset := pos
		if ctx != nil {
			itemOffset += ctx.baseOffset
		}

		// Everything from here to the end of this iteration belongs to one item of
		// this sequence: the one about to be appended, so its index is the count
		// already there. Naming it is the difference between "something in this
		// forty-item sequence is wrong" and knowing which one.
		ctx.setItem(seq.Len())

		if pos+8 > int64(len(data)) {
			// The item header runs past the buffer: the enclosing element's
			// length claimed more bytes than the file holds.
			err := ctx.report(Diagnostic{
				Kind:   DiagnosticTruncatedItem,
				Tag:    currentTag,
				Offset: pos,
				Need:   8,
				Have:   int64(len(data)) - pos,
			})
			return seq, pos, err
		}

		var itemLength uint32
		if cc.IsLittleEndian {
			itemLength = binary.LittleEndian.Uint32(data[pos+4 : pos+8])
		} else {
			itemLength = binary.BigEndian.Uint32(data[pos+4 : pos+8])
		}
		pos += 8

		logDebug(ctx.logCtx(), "Found Item tag (start of item)",
			AttrOffset, pos-8,
			AttrOffsetHex, offsetHex(pos-8),
			AttrHex, bytesHex(data[pos-8:pos]),
			AttrLen, itemLength,
			AttrUndefined, itemLength == 0xFFFFFFFF,
		)

		item := NewDataset()
		item.parent = seq
		item.readCtx = ctx
		item.ItemOffset = itemOffset

		if itemLength == 0xFFFFFFFF {
			item.IsUndefinedLengthSequenceItem = true
			var err error
			pos, err = readDatasetElements(data, pos, int64(len(data)), item, cc, opts, ctx)
			if err != nil {
				return seq, pos, err
			}
		} else if itemLength > 0 {
			itemEnd := pos + int64(itemLength)
			var err error
			pos, err = readDatasetElements(data, pos, itemEnd, item, cc, opts, ctx)
			if err != nil {
				return seq, pos, err
			}
			if pos < itemEnd {
				pos = itemEnd
			}
			logDebug(ctx.logCtx(), "Finished sequence item", AttrOffset, pos, AttrOffsetHex, offsetHex(pos))
		} else {
			logDebug(ctx.logCtx(), "Finished sequence item", AttrOffset, pos, AttrOffsetHex, offsetHex(pos))
		}

		seq.Append(item)
	}

	return seq, pos, nil
}
