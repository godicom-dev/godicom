package godicom

import (
	"context"
	"fmt"
)

// ReadBytes parses a Part 10 DICOM file from data (preamble optional when Force).
func ReadBytes(data []byte, opts *ReadOptions) (*FileDataset, error) {
	return ReadBytesContext(context.Background(), data, opts)
}

// ReadBytesContext is like ReadBytes but uses ctx for cancellation and logging.
func ReadBytesContext(ctx context.Context, data []byte, opts *ReadOptions) (*FileDataset, error) {
	if err := validateDeferSize(opts); err != nil {
		return nil, err
	}
	return readBytes(ctx, data, "", 0, opts)
}

// readBytes parses a dataset whose bytes belong to the caller. Elements may
// point into data -- a binary value always does -- so the caller must not reuse
// the slice while the dataset is alive.
func readBytes(ctx context.Context, data []byte, filename string, modTime int64, opts *ReadOptions) (*FileDataset, error) {
	return readBytesOwned(ctx, data, filename, modTime, opts, false)
}

// readBytesOwned is readBytes for a buffer this read allocated and keeps (see
// readContext.owned), which lets a converted value's RawValue point into it
// instead of being cloned.
func readBytesOwned(ctx context.Context, data []byte, filename string, modTime int64, opts *ReadOptions, owned bool) (*FileDataset, error) {
	if opts == nil {
		opts = &ReadOptions{}
	}
	ctx = loggerContext(ctx, opts.Logger, ComponentReader)

	if len(data) < 8 {
		return nil, &InvalidDICOMError{Message: "file too small"}
	}

	var preamble []byte
	pos := int64(0)

	if len(data) >= 132 && string(data[128:132]) == "DICM" {
		preamble = data[:128]
		pos = 132
		logDebug(ctx, "Reading File Meta Information preamble", AttrOffset, int64(0), AttrOffsetHex, offsetHex(0), AttrPath, filename)
		if len(preamble) >= 8 {
			logDebug(ctx, "preamble sample", AttrOffsetHex, offsetHex(0), AttrHex, bytesHex(preamble[:8]))
		}
		logDebug(ctx, "Reading File Meta Information prefix", AttrOffset, int64(128), AttrOffsetHex, offsetHex(128))
		logDebug(ctx, "'DICM' prefix found", AttrOffset, int64(128), AttrOffsetHex, offsetHex(128), AttrPath, filename)
	} else if !opts.Force {
		return nil, &InvalidDICOMError{Message: "missing DICM prefix"}
	} else {
		logDebug(ctx, "reading without DICM prefix", AttrPath, filename)
	}
	cc := codecContext{EncodingInfo: EncodingInfo{IsLittleEndian: true}}
	inFileMeta := true

	if pos+6 <= int64(len(data)) {
		cc.IsImplicitVR = !hasExplicitVRAt(data, pos)
	}

	// Read all elements in one pass, then separate file meta
	allElements := make([]*Element, 0)
	// datasetHeaders counts headers decoded after the file meta, so a forced
	// read that never got past the first one can say so instead of returning
	// an empty dataset.
	var datasetHeaders int
	cc.Charsets = []string{DefaultCharacterSet}
	readCtx := &readContext{
		data:                 data,
		filename:             filename,
		modTime:              modTime,
		owned:                owned,
		ctx:                  ctx,
		onDiag:               diagnosticHook(opts),
		dict:                 readDictionary(opts),
		hooks:                opts.Hooks,
		valueValidation:      opts.ValueValidation,
		invalidCharLimit:     invalidCharLimitFrom(opts),
		reportDefaultCharset: reportsDefaultCharset(opts),
	}
	resolve := elementsResolver(readCtx, &allElements)

	for pos+4 <= int64(len(data)) {
		currentTag := readTagBytes(data, pos, cc.IsLittleEndian)
		if inFileMeta && currentTag.Group() != 0x0002 {
			inFileMeta = false
			if len(allElements) > 0 {
				ts := determineTransferSyntaxFromElements(allElements)
				logDebug(ctx, "transfer syntax", AttrTransferSyntax, string(ts), AttrOffset, pos)
				if ts == DeflatedExplicitVRLittleEndian {
					inflated, err := inflateRaw(data[pos:])
					if err != nil {
						return nil, err
					}
					data = inflated
					// Every offset from here on -- including the ValueTell of a
					// deferred element -- is relative to the inflated bytes, so the
					// deferred source has to follow. Leaving it on the compressed
					// buffer made a deferred load read whatever byte happened to
					// live at that offset before decompression.
					readCtx.data = data
					// The inflated bytes are this read's own allocation, whatever
					// the compressed source was.
					readCtx.owned = true
					pos = 0
					cc.EncodingInfo = EncodingInfo{IsImplicitVR: false, IsLittleEndian: true}
					currentTag = readTagBytes(data, pos, cc.IsLittleEndian)
				} else {
					cc.EncodingInfo = EncodingInfo{
						IsImplicitVR:   ts.IsImplicitVR(),
						IsLittleEndian: ts.IsLittleEndian(),
					}
					currentTag = readTagBytes(data, pos, cc.IsLittleEndian)
				}
			} else {
				littleTag := readTagBytes(data, pos, true)
				bigTag := readTagBytes(data, pos, false)
				switch {
				case hasExplicitVRAt(data, pos) && !dictionaryHasTag(littleTag) && dictionaryHasTag(bigTag):
					cc.EncodingInfo = EncodingInfo{IsImplicitVR: false, IsLittleEndian: false}
					currentTag = bigTag
				case hasExplicitVRAt(data, pos):
					cc.IsImplicitVR = false
					currentTag = littleTag
				default:
					cc.EncodingInfo = EncodingInfo{IsImplicitVR: true, IsLittleEndian: true}
					currentTag = littleTag
				}
			}
		}

		if currentTag == ItemDelimiterTag || currentTag == SequenceDelimiterTag {
			break
		}

		h, need, ok := decodeElementHeader(data, pos, currentTag, cc.EncodingInfo, resolve)
		if !ok {
			if err := readCtx.report(truncatedHeader(currentTag, pos, need, int64(len(data)))); err != nil {
				return nil, err
			}
			// A forced read with no File Meta has nothing but the dataset to
			// go on. If its first element header cannot be decoded, the bytes
			// are not a dataset at all; an empty FileDataset would claim they
			// were an empty one.
			if opts.Force && !inFileMeta && datasetHeaders == 0 {
				return nil, &InvalidDICOMError{Message: fmt.Sprintf("no data element could be parsed at offset %d", pos)}
			}
			break
		}
		if !inFileMeta {
			datasetHeaders++
		}
		vr, length, hdrSize := h.VR, h.Length, h.Size

		action := decideElement(opts, readCtx, h, currentTag, pos+int64(hdrSize), cc.EncodingInfo)
		if action == ElementStop {
			break
		}
		keep := action == ElementKeep

		if err := readCtx.reportVRMismatch(currentTag, vr, pos, cc.IsImplicitVR); err != nil {
			return nil, err
		}

		logElementHeader(ctx, pos, data[pos:pos+int64(hdrSize)], currentTag, vr, length)

		elem := NewDataElement(currentTag, vr, nil)

		if length == 0 {
			elem.Value = emptyValueForVR(vr)
			pos += int64(hdrSize)
			if keep {
				allElements = append(allElements, elem)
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
				logDebug(ctx, "Reading/parsing undefined length sequence",
					AttrOffset, valueStart, AttrOffsetHex, offsetHex(valueStart), AttrTag, currentTag.String())
				readCtx.pushSeq(currentTag)
				seq, newPos, err := readSequenceItems(data, valueStart, cc, opts, readCtx)
				readCtx.popSeq()
				elem.Value = seq
				pos = newPos
				if err != nil {
					return nil, err
				}
			} else if !keep {
				// Step over the item stream without copying it. An undefined-length
				// value has no length field, so finding the end means walking the
				// items either way -- but walking them is cheap and copying them is
				// the whole cost of the element.
				pos = skipUndefinedLengthValue(data, valueStart, cc.IsLittleEndian)
			} else {
				logDebug(ctx, "Reading undefined length data element",
					AttrOffset, valueStart, AttrOffsetHex, offsetHex(valueStart), AttrTag, currentTag.String())
				if encapsulated, endPos, ok := readEncapsulatedPixelData(data, valueStart, cc.IsLittleEndian); ok {
					if shouldDeferElement(currentTag, uint32(len(encapsulated)), readDeferSize(opts)) {
						logDebug(ctx, "Defer size exceeded. Skipping forward to next data element.",
							AttrTag, currentTag.String(), AttrLen, len(encapsulated))
						markElementDeferred(elem, valueStart, uint32(len(encapsulated)), cc)
					} else {
						logElementValue(ctx, valueStart, encapsulated)
						if err := assignElementBytes(elem, encapsulated, vr, cc, readCtx, valueStart); err != nil {
							return nil, err
						}
					}
					pos = endPos
				} else {
					raw, newPos := readBytesUntilDelimiter(data, valueStart, SequenceDelimiterTag, cc.IsLittleEndian)
					logElementValue(ctx, valueStart, raw)
					elem.RawValue = raw
					pos = newPos
				}
			}
			if keep {
				allElements = append(allElements, elem)
			}
			continue
		}

		if vr == VRSQ {
			if keep {
				readCtx.pushSeq(currentTag)
				seq, newPos, err := readDefinedLengthSequence(
					data,
					pos+int64(hdrSize),
					length,
					cc,
					opts,
					readCtx,
				)
				readCtx.popSeq()
				elem.Value = seq
				pos = newPos
				if err != nil {
					return nil, err
				}
				allElements = append(allElements, elem)
			} else {
				// A defined-length sequence declares its own extent, so stepping over
				// it costs nothing at all: no items are walked and no nested element
				// is decoded.
				pos += int64(hdrSize) + int64(length)
			}
			continue
		}

		if pos+int64(hdrSize)+int64(length) > int64(len(data)) {
			if err := readCtx.report(truncatedValue(currentTag, vr, pos+int64(hdrSize), int64(length), int64(len(data)))); err != nil {
				return nil, err
			}
			// Same rule as the undecodable header above: a forced read with no
			// File Meta that cannot get one dataset element out of the bytes
			// has nothing to hand back, and an empty FileDataset would say it
			// did.
			if opts.Force && !inFileMeta && datasetHeaders == 1 && !hasDatasetElement(allElements) {
				return nil, &InvalidDICOMError{Message: fmt.Sprintf("no data element could be parsed at offset %d", pos)}
			}
			break
		}

		if keep {
			value := data[pos+int64(hdrSize) : pos+int64(hdrSize)+int64(length)]
			valueTell := pos + int64(hdrSize)

			if shouldDeferElement(currentTag, length, readDeferSize(opts)) {
				logDebug(ctx, "Defer size exceeded. Skipping forward to next data element.",
					AttrTag, currentTag.String(), AttrLen, length)
				markElementDeferred(elem, valueTell, length, cc)
			} else {
				logElementValue(ctx, valueTell, value)
				if err := assignElementBytes(elem, value, vr, cc, readCtx, valueTell); err != nil {
					return nil, err
				}
			}
			if currentTag == TagCharset {
				if err := readCtx.reportUnknownCharacterSets(elem.Value, valueTell); err != nil {
					return nil, err
				}
			}

			allElements = append(allElements, elem)
		}
		pos += int64(hdrSize) + int64(length)

		if keep && currentTag == TagCharset {
			cc = cc.withCharsets(ParseCharacterSets(elem.Value))
		}
	}

	// Separate file meta (group 0x0002) from dataset
	fileMeta := NewFileMetaDataset()
	ds := NewDataset()

	for _, elem := range allElements {
		if elem.Tag.Group() == 0x0002 {
			fileMeta.Set(elem)
		} else {
			ds.Set(elem)
		}
	}

	if fileMeta.Len() > 0 {
		ts := determineTransferSyntax(fileMeta)
		ds.originalEnc = EncodingInfo{
			IsImplicitVR:   ts.IsImplicitVR(),
			IsLittleEndian: ts.IsLittleEndian(),
		}
	} else {
		ds.originalEnc = cc.EncodingInfo
	}
	propagateEncoding(ds, ds.originalEnc)
	captureOriginalCharsets(ds)

	fd := &FileDataset{
		Dataset:  ds,
		Filename: filename,
		Preamble: preamble,
		FileMeta: fileMeta,
	}
	if modTime != 0 {
		fd.Timestamp = fmt.Sprintf("%d", modTime)
	}
	ds.readCtx = readCtx

	// One element's worth of diagnostics was reported as it was parsed; what the
	// cap held back is reported as a single summary now, while there is still a
	// hook to report through. A strict hook fails the read here, which is the
	// right moment: the dataset is complete and nothing has been handed over.
	if err := readCtx.flushInvalidCharacterData(); err != nil {
		return nil, err
	}

	return fd, nil
}

// hasDatasetElement reports whether elements holds anything outside the File
// Meta group, which is what a forced read has to produce to be a read at all.
func hasDatasetElement(elements []*Element) bool {
	for _, elem := range elements {
		if elem != nil && elem.Tag.Group() != 0x0002 {
			return true
		}
	}
	return false
}

// both walk the elements looking for sequences and none of their results depend
// on order, so they read the map instead of Iter(): Iter sorts every tag, and
// that sort showed up as 11% of a read in the CPU profile.
func captureOriginalCharsets(ds *Dataset) {
	if ds == nil {
		return
	}
	ds.originalCharsets = datasetCharacterSets(ds)
	for _, elem := range ds.elements {
		if elem.VR != VRSQ {
			continue
		}
		seq, ok := elem.Value.(*Sequence)
		if !ok || seq == nil {
			continue
		}
		for idx := 0; idx < seq.Len(); idx++ {
			item := seq.Get(idx)
			captureOriginalCharsets(item)
		}
	}
}

func datasetCharacterSets(ds *Dataset) []string {
	if ds == nil {
		return []string{DefaultCharacterSet}
	}
	if elem, ok := ds.elements[TagCharset]; ok {
		return ParseCharacterSets(elem.Value)
	}
	return []string{DefaultCharacterSet}
}

func propagateEncoding(ds *Dataset, enc EncodingInfo) {
	ds.originalEnc = enc
	// Unsorted for the same reason as captureOriginalCharsets: this only
	// recurses into sequences, and which one it visits first changes nothing.
	for _, elem := range ds.elements {
		if elem.VR != VRSQ {
			continue
		}
		seq, ok := elem.Value.(*Sequence)
		if !ok {
			continue
		}
		for idx := 0; idx < seq.Len(); idx++ {
			item := seq.Get(idx)
			propagateEncoding(item, enc)
		}
	}
}

func determineTransferSyntaxFromElements(elements []*Element) UID {
	for _, elem := range elements {
		if elem.Tag == MustTag(0x00020010) {
			if uid, ok := elem.Value.(UID); ok {
				return uid
			}
			if s, ok := elem.Value.(string); ok {
				return UID(s)
			}
		}
	}
	return ImplicitVRLittleEndian
}

func determineTransferSyntax(fileMeta *FileMetaDataset) UID {
	if elem, ok := fileMeta.Get(MustTag(0x00020010)); ok {
		if uid, ok2 := elem.Value.(UID); ok2 {
			return uid
		}
		if s, ok2 := elem.Value.(string); ok2 {
			return UID(s)
		}
	}
	return ImplicitVRLittleEndian
}

// ReadFile reads a DICOM file from filename.
func ReadFile(filename string, opts *ReadOptions) (*FileDataset, error) {
	return ReadFileContext(context.Background(), filename, opts)
}

// ReadFileContext is like ReadFile but uses ctx for cancellation and logging.
func ReadFileContext(ctx context.Context, filename string, opts *ReadOptions) (*FileDataset, error) {
	if err := validateDeferSize(opts); err != nil {
		return nil, err
	}
	return readFile(ctx, filename, opts)
}
