package godicom

func readDatasetElements(data []byte, offset int64, end int64, ds *Dataset, cc codecContext, opts *ReadOptions, ctx *readContext) (int64, error) {
	ds.readCtx = ctx
	if len(cc.Charsets) == 0 {
		cc.Charsets = []string{DefaultCharacterSet}
	}
	pos := offset
	resolve := datasetResolver(ctx, ds)

	for pos+4 <= end && pos+4 <= int64(len(data)) {
		currentTag := readTagBytes(data, pos, cc.IsLittleEndian)

		if currentTag == ItemDelimiterTag || currentTag == SequenceDelimiterTag {
			return pos + 8, nil
		}

		h, need, ok := decodeElementHeader(data, pos, currentTag, cc.EncodingInfo, resolve)
		if !ok {
			if err := ctx.report(truncatedHeader(currentTag, pos, need, int64(len(data)))); err != nil {
				return pos, err
			}
			break
		}
		vr, length, hdrSize := h.VR, h.Length, h.Size

		action := decideElement(opts, ctx, h, currentTag, pos+int64(hdrSize), cc.EncodingInfo)
		if action == ElementStop {
			return pos, nil
		}
		keep := action == ElementKeep

		if err := ctx.reportVRMismatch(currentTag, vr, pos, cc.IsImplicitVR); err != nil {
			return pos, err
		}

		logElementHeader(ctx.logCtx(), pos, data[pos:pos+int64(hdrSize)], currentTag, vr, length)

		elem := NewDataElement(currentTag, vr, nil)

		if length == 0 {
			elem.Value = emptyValueForVR(vr)
			pos += int64(hdrSize)
			if keep {
				ds.Set(elem)
			}
			continue
		}

		if length == 0xFFFFFFFF {
			elem.IsUndefinedLength = true
			valueStart := pos + int64(hdrSize)
			if shouldReadUndefinedLengthAsSequence(vr) {
				if vr == VRUN {
					elem.VR = VRSQ
				}
				logDebug(ctx.logCtx(), "Reading/parsing undefined length sequence",
					AttrOffset, valueStart, AttrOffsetHex, offsetHex(valueStart), AttrTag, currentTag.String())
				ctx.pushSeq(currentTag)
				seq, newPos, err := readSequenceItems(data, valueStart, cc, opts, ctx)
				ctx.popSeq()
				elem.Value = seq
				pos = newPos
				if err != nil {
					return pos, err
				}
			} else if !keep {
				pos = skipUndefinedLengthValue(data, valueStart, cc.IsLittleEndian)
			} else {
				logDebug(ctx.logCtx(), "Reading undefined length data element",
					AttrOffset, valueStart, AttrOffsetHex, offsetHex(valueStart), AttrTag, currentTag.String())
				if encapsulated, endPos, ok := readEncapsulatedPixelData(data, valueStart, cc.IsLittleEndian); ok {
					if shouldDeferElement(currentTag, uint32(len(encapsulated)), readDeferSize(opts)) {
						logDebug(ctx.logCtx(), "Defer size exceeded. Skipping forward to next data element.",
							AttrTag, currentTag.String(), AttrLen, len(encapsulated))
						markElementDeferred(elem, valueStart, uint32(len(encapsulated)), cc)
					} else {
						logElementValue(ctx.logCtx(), valueStart, encapsulated)
						if err := assignElementBytes(elem, encapsulated, vr, cc, ctx, valueStart); err != nil {
							return pos, err
						}
					}
					pos = endPos
				} else {
					raw, newPos := readBytesUntilDelimiter(data, valueStart, SequenceDelimiterTag, cc.IsLittleEndian)
					logElementValue(ctx.logCtx(), valueStart, raw)
					elem.RawValue = raw
					pos = newPos
				}
			}
			if keep {
				ds.Set(elem)
			}
			continue
		}

		if vr == VRSQ {
			if keep {
				ctx.pushSeq(currentTag)
				seq, newPos, err := readDefinedLengthSequence(
					data,
					pos+int64(hdrSize),
					length,
					cc,
					opts,
					ctx,
				)
				ctx.popSeq()
				elem.Value = seq
				pos = newPos
				if err != nil {
					return pos, err
				}
				ds.Set(elem)
			} else {
				pos += int64(hdrSize) + int64(length)
			}
			continue
		}

		if pos+int64(hdrSize)+int64(length) > int64(len(data)) {
			if err := ctx.report(truncatedValue(currentTag, vr, pos+int64(hdrSize), int64(length), int64(len(data)))); err != nil {
				return pos, err
			}
			break
		}

		if keep {
			value := data[pos+int64(hdrSize) : pos+int64(hdrSize)+int64(length)]
			valueTell := pos + int64(hdrSize)

			if shouldDeferElement(currentTag, length, readDeferSize(opts)) {
				logDebug(ctx.logCtx(), "Defer size exceeded. Skipping forward to next data element.",
					AttrTag, currentTag.String(), AttrLen, length)
				markElementDeferred(elem, valueTell, length, cc)
			} else {
				logElementValue(ctx.logCtx(), valueTell, value)
				if err := assignElementBytes(elem, value, vr, cc, ctx, valueTell); err != nil {
					return pos, err
				}
			}
			if currentTag == TagCharset {
				if err := ctx.reportUnknownCharacterSets(elem.Value, valueTell); err != nil {
					return pos, err
				}
			}
			ds.Set(elem)
		}
		pos += int64(hdrSize) + int64(length)

		if keep && currentTag == TagCharset {
			cc = cc.withCharsets(ParseCharacterSets(elem.Value))
		}
	}

	return pos, nil
}
