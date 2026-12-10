package godicom

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// Read parses a DICOM Part 10 dataset from r.
//
// Prefer a seekable source (*os.File, io.ReadSeeker, io.ReaderAt): the parser
// then knows the extent up front, which is what lets StopBeforePixels /
// DeferSize / SpecificTags skip large values without buffering them. Deferred
// elements are reloaded later by reopening the path when r is an *os.File (see
// ReadFile).
//
// A seekable source that can be held whole -- and an *os.File -- is read once
// into one buffer and parsed from it, the same way ReadFile treats a small
// file: the byte parser copies nothing per element and copies no sequence
// region per nesting level, which is several times cheaper than walking the
// source through atView. Sources above residentParseMax, and options that can
// leave a value unread, keep the streaming path.
//
// For any other seekable reader there is no path to reopen, so the returned
// dataset retains r itself for deferred loads: keep it open until every deferred
// value has been loaded. When r is only an io.ReadSeeker that also means not
// moving its offset or reading from it concurrently, because each deferred load
// seeks it. A reader that already offers io.ReaderAt plus Size() int64
// (*bytes.Reader, *strings.Reader, *io.SectionReader) is used as-is and carries
// neither restriction.
//
// Non-seekable readers fall back to buffering the stream (then ReadBytes).
func Read(r io.Reader, opts *ReadOptions) (*FileDataset, error) {
	return ReadContext(context.Background(), r, opts)
}

// ReadContext is like Read but uses ctx for cancellation and logging.
func ReadContext(ctx context.Context, r io.Reader, opts *ReadOptions) (*FileDataset, error) {
	if r == nil {
		return nil, fmt.Errorf("godicom: nil reader")
	}
	if err := validateDeferSize(opts); err != nil {
		return nil, err
	}
	if f, ok := r.(*os.File); ok {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if isResidentEligible(info.Size(), opts) {
			data, err := residentBytes(f, info.Size())
			if err != nil {
				return nil, err
			}
			return readBytesOwned(ctx, data, f.Name(), info.ModTime().Unix(), opts, true)
		}
		return readReaderAt(ctx, f, info.Size(), f.Name(), info.ModTime().Unix(), opts)
	}
	if sized, ok := r.(interface {
		io.ReaderAt
		Size() int64
	}); ok {
		// *bytes.Reader, *strings.Reader and *io.SectionReader already offer
		// random access over a known extent, which is all the parser wants. Using
		// them directly skips the seekerReaderAt wrapper below, so parsing and
		// deferred loads leave the caller's offset alone.
		if isResidentEligible(sized.Size(), opts) {
			data, err := residentBytes(sized, sized.Size())
			if err != nil {
				return nil, err
			}
			return readBytesOwned(ctx, data, "", 0, opts, true)
		}
		return readReaderAt(ctx, sized, sized.Size(), "", 0, opts)
	}
	if rs, ok := r.(io.ReadSeeker); ok {
		size, err := rs.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, err
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if isResidentEligible(size, opts) {
			data := make([]byte, size)
			if _, err := io.ReadFull(rs, data); err != nil {
				return nil, err
			}
			return readBytesOwned(ctx, data, "", 0, opts, true)
		}
		return readReaderAt(ctx, seekerReaderAt{rs: rs}, size, "", 0, opts)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return readBytesOwned(ctx, data, "", 0, opts, true)
}

// seekerReaderAt adapts a ReadSeeker to ReaderAt via Seek+Read.
// Not safe for concurrent ReadAt.
type seekerReaderAt struct {
	rs io.ReadSeeker
}

func (s seekerReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if _, err := s.rs.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.ReadFull(s.rs, p)
}

// residentParseMax is the size up to which ReadFile hands the byte parser one
// resident buffer instead of walking the file through atView.
//
// The byte parser is defined on a slice, so a file source must be copied into
// one before any sequence can be parsed: readUndefinedSequenceAt copies the
// region of every undefined-length sequence, and each nesting level copies the
// levels inside it again. Reading the file once removes all of that, and turns
// every element value into a slice of the buffer instead of a copy of a cache
// block. Above this size the streaming path is the only option; the parts that
// would fix it there are the cursor rework, not this constant.
const residentParseMax = 8 << 20

func readFile(ctx context.Context, filename string, opts *ReadOptions) (*FileDataset, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	// A read-only file has nothing to flush: a Close error here would not mean
	// the data was lost.
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if isResidentEligible(info.Size(), opts) {
		data, err := residentBytes(f, info.Size())
		if err != nil {
			return nil, err
		}
		return readBytesOwned(ctx, data, filename, info.ModTime().Unix(), opts, true)
	}
	return readReaderAt(ctx, f, info.Size(), filename, info.ModTime().Unix(), opts)
}

// isResidentEligible reports whether a source of this size should be read into
// one buffer and handed to the byte parser rather than walked through atView.
func isResidentEligible(size int64, opts *ReadOptions) bool {
	return size > 0 && size <= residentParseMax && !optsSkipsValues(opts)
}

// residentBytes reads the whole extent of src into one buffer. The buffer
// belongs to the read that asked for it, so values may point into it.
func residentBytes(src io.ReaderAt, size int64) ([]byte, error) {
	data := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(src, 0, size), data); err != nil {
		return nil, err
	}
	return data, nil
}

const (
	atViewCacheBlockSize          = 64 * 1024
	atViewSelectiveCacheBlockSize = 4 * 1024
	atViewCacheMaxRead            = 128 // Larger values bypass read-ahead.
)

// atViewCache shares one bounded source block across copies of an atView.
// Deferred reloads retain the original ReaderAt and do not depend on this cache.
// The cache belongs to one parse and is not safe for concurrent access.
type atViewCache struct {
	start int64
	n     int
	valid bool
	err   error
	data  []byte
}

// optsSkipsValues reports whether the options can leave a value unread. Those
// callers asked for the bytes *not* to be held, so a resident copy of the whole
// file is the wrong shape for them no matter how small the file is.
func optsSkipsValues(opts *ReadOptions) bool {
	return opts != nil && (opts.DeferSize > 0 ||
		opts.StopBeforePixels ||
		len(opts.SpecificTags) > 0 ||
		opts.OnElement != nil ||
		opts.OnDiagnostic != nil)
}

// newAtViewCache avoids large speculative reads whenever options can skip,
// defer, stop at, or reject an element before its value is consumed.
func newAtViewCache(opts *ReadOptions, size int64) *atViewCache {
	blockSize := atViewCacheBlockSize
	if optsSkipsValues(opts) {
		blockSize = atViewSelectiveCacheBlockSize
	}
	if size > 0 && size < int64(blockSize) {
		blockSize = int(size)
	}
	return &atViewCache{data: make([]byte, blockSize)}
}

type atView struct {
	ra    io.ReaderAt
	size  int64
	cache *atViewCache
}

func (v atView) inRange(pos, n int64) bool {
	return pos >= 0 && n >= 0 && pos+n <= v.size
}

func (v atView) bytes(pos, n int64) ([]byte, error) {
	if n == 0 {
		return nil, nil
	}
	if !v.inRange(pos, n) {
		return nil, io.ErrUnexpectedEOF
	}
	buf := make([]byte, n)
	if n <= atViewCacheMaxRead {
		_, err := v.readCached(pos, buf)
		return buf, err
	}
	_, err := io.ReadFull(io.NewSectionReader(v.ra, pos, n), buf)
	return buf, err
}

// readCached serves small ranges from one block at a time, filling another block
// only when a request crosses a boundary or jumps to a new offset.
func (v atView) readCached(pos int64, dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if !v.inRange(pos, int64(len(dst))) {
		return 0, io.ErrUnexpectedEOF
	}
	if v.cache == nil {
		return io.ReadFull(io.NewSectionReader(v.ra, pos, int64(len(dst))), dst)
	}

	read := 0
	for read < len(dst) {
		current := pos + int64(read)
		cache := v.cache
		cacheBlockSize := int64(len(cache.data))
		if cacheBlockSize == 0 {
			return read, io.ErrUnexpectedEOF
		}
		if !cache.valid || current < cache.start || current >= cache.start+int64(cache.n) {
			blockStart := current / cacheBlockSize * cacheBlockSize
			blockLen := min(cacheBlockSize, v.size-blockStart)
			n, err := v.ra.ReadAt(cache.data[:blockLen], blockStart)
			if n == int(blockLen) {
				err = nil
			} else if err == nil || (err == io.EOF && n > 0) {
				err = io.ErrUnexpectedEOF
			}
			cache.start = blockStart
			cache.n = n
			cache.valid = true
			cache.err = err
		}

		blockEnd := cache.start + int64(cache.n)
		if current >= blockEnd {
			if cache.err != nil {
				return read, cache.err
			}
			return read, io.ErrUnexpectedEOF
		}
		n := min(len(dst)-read, int(blockEnd-current))
		start := int(current - cache.start)
		copy(dst[read:read+n], cache.data[start:start+n])
		read += n

		if read < len(dst) && current+int64(n) < cache.start+cacheBlockSize {
			if cache.err != nil {
				return read, cache.err
			}
			return read, io.ErrUnexpectedEOF
		}
	}
	return read, nil
}

func (v atView) tag(pos int64, littleEndian bool) (Tag, error) {
	b, err := v.bytes(pos, 4)
	if err != nil {
		return 0, err
	}
	var order binary.ByteOrder = binary.LittleEndian
	if !littleEndian {
		order = binary.BigEndian
	}
	return NewTag(int(order.Uint16(b[0:2])), int(order.Uint16(b[2:4]))), nil
}

func (v atView) header(pos int64, dst []byte) ([]byte, error) {
	n := min(int64(len(dst)), v.size-pos)
	if n <= 0 {
		return nil, io.ErrUnexpectedEOF
	}
	buf := dst[:n]
	read, err := v.readCached(pos, buf)
	return buf[:read], err
}

func readReaderAt(ctx context.Context, ra io.ReaderAt, size int64, filename string, modTime int64, opts *ReadOptions) (*FileDataset, error) {
	if opts == nil {
		opts = &ReadOptions{}
	}
	ctx = loggerContext(ctx, opts.Logger, ComponentReader)
	if size < 8 {
		return nil, &InvalidDICOMError{Message: "file too small"}
	}

	v := atView{ra: ra, size: size, cache: newAtViewCache(opts, size)}
	var preamble []byte
	pos := int64(0)

	if size >= 132 {
		magic, err := v.bytes(128, 4)
		if err != nil {
			return nil, err
		}
		if string(magic) == "DICM" {
			preamble, err = v.bytes(0, 128)
			if err != nil {
				return nil, err
			}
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
	} else if !opts.Force {
		return nil, &InvalidDICOMError{Message: "missing DICM prefix"}
	}

	cc := codecContext{EncodingInfo: EncodingInfo{IsLittleEndian: true}}
	inFileMeta := true
	firstHeader := true

	allElements := make([]*Element, 0)
	cc.Charsets = []string{DefaultCharacterSet}
	// No in-memory copy of the file: deferred loads reopen filename, or re-read
	// through ra when there is no path to reopen (a non-*os.File ReadSeeker).
	readCtx := &readContext{
		filename:             filename,
		modTime:              modTime,
		size:                 size,
		src:                  ra,
		ctx:                  ctx,
		onDiag:               diagnosticHook(opts),
		dict:                 readDictionary(opts),
		hooks:                opts.Hooks,
		valueValidation:      opts.ValueValidation,
		invalidCharLimit:     invalidCharLimitFrom(opts),
		reportDefaultCharset: reportsDefaultCharset(opts),
	}
	resolve := elementsResolver(readCtx, &allElements)

	// Hoisted out of the loop: header() takes the destination as a parameter and
	// returns a slice into it, which escape analysis cannot prove, so declaring
	// it inside allocated a new 12-byte object for every element -- 256 of them
	// per CT_small read, a sixth of all allocations. The slice is used up within
	// the iteration, so one buffer serves every element.
	var headerBuf [12]byte
	for pos+4 <= size {
		// The tag and element header share this slice; the cache amortizes source
		// reads across nearby small fields while larger values remain direct reads.
		header, headerErr := v.header(pos, headerBuf[:])
		if len(header) < 4 {
			break
		}
		currentTag := readTagBytes(header, 0, cc.IsLittleEndian)
		if firstHeader {
			if pos+6 <= size {
				cc.IsImplicitVR = !hasExplicitVRAt(header, 0)
			}
			firstHeader = false
		}

		if inFileMeta && currentTag.Group() != 0x0002 {
			inFileMeta = false
			if len(allElements) > 0 {
				ts := determineTransferSyntaxFromElements(allElements)
				logDebug(ctx, "transfer syntax", AttrTransferSyntax, string(ts), AttrOffset, pos)
				if ts == DeflatedExplicitVRLittleEndian {
					rest, err := v.bytes(pos, size-pos)
					if err != nil {
						return nil, err
					}
					inflated, err := inflateRaw(rest)
					if err != nil {
						return nil, err
					}
					// Remainder is an in-memory dataset; keep buffer for deferred.
					return finishDeflated(ctx, inflated, preamble, allElements, filename, modTime, opts)
				}
				cc.EncodingInfo = EncodingInfo{
					IsImplicitVR:   ts.IsImplicitVR(),
					IsLittleEndian: ts.IsLittleEndian(),
				}
				currentTag = readTagBytes(header, 0, cc.IsLittleEndian)
			} else {
				littleTag := readTagBytes(header, 0, true)
				bigTag := readTagBytes(header, 0, false)
				explicitVR := hasExplicitVRAt(header, 0)
				switch {
				case explicitVR && !dictionaryHasTag(littleTag) && dictionaryHasTag(bigTag):
					cc.EncodingInfo = EncodingInfo{IsImplicitVR: false, IsLittleEndian: false}
					currentTag = bigTag
				case explicitVR:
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

		h, need, ok := readElementHeaderAt(header, headerErr, cc.EncodingInfo, currentTag, resolve)
		if !ok {
			if err := readCtx.report(truncatedHeader(currentTag, pos, need, size)); err != nil {
				return nil, err
			}
			break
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
		logElementHeader(ctx, pos, header[:hdrSize], currentTag, vr, length)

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
				seq, endPos, err := readUndefinedSequenceAt(v, valueStart, cc, opts, readCtx)
				readCtx.popSeq()
				if err != nil {
					return nil, err
				}
				if keep {
					elem.Value = seq
					allElements = append(allElements, elem)
				}
				pos = endPos
			} else {
				logDebug(ctx, "Reading undefined length data element",
					AttrOffset, valueStart, AttrOffsetHex, offsetHex(valueStart), AttrTag, currentTag.String())
				// Encapsulated / undefined-length OB/OW (typically Pixel Data).
				endPos, encapsulated, err := readOrSkipEncapsulated(v, valueStart, cc.IsLittleEndian, keep)
				if err != nil {
					return nil, err
				}
				if keep {
					if shouldDeferElement(currentTag, uint32(len(encapsulated)), readDeferSize(opts)) {
						logDebug(ctx, "Defer size exceeded. Skipping forward to next data element.",
							AttrTag, currentTag.String(), AttrLen, len(encapsulated))
						markElementDeferred(elem, valueStart, uint32(len(encapsulated)), cc)
					} else {
						logElementValue(ctx, valueStart, encapsulated)
						if err := assignOwnedElementBytes(elem, encapsulated, vr, cc, readCtx, valueStart); err != nil {
							return nil, err
						}
					}
					allElements = append(allElements, elem)
				}
				pos = endPos
			}
			continue
		}

		valueStart := pos + int64(hdrSize)
		next := valueStart + int64(length)

		if vr == VRSQ {
			if keep {
				// The declared length can run past the end of the file. Hand the item
				// loop the bytes that are there but keep the declared length as its
				// end bound, so it walks the items that are present and reports the
				// shortfall as a truncated item: the diagnostic ReadBytes already
				// raises from the same bytes, and the point pydicom fails at
				// (read_sequence_item, "No tag to read at file position"). Asking for
				// the declared length instead got ErrUnexpectedEOF and dropped the
				// whole element without a word.
				chunk, err := v.bytes(valueStart, min(int64(length), size-valueStart))
				if err != nil {
					break
				}
				restore := readCtx.setBase(valueStart)
				readCtx.pushSeq(currentTag)
				seq, _, err := readDefinedLengthSequence(chunk, 0, length, cc, opts, readCtx)
				readCtx.popSeq()
				restore()
				if err != nil {
					return nil, err
				}
				elem.Value = seq
				allElements = append(allElements, elem)
			}
			pos = next
			continue
		}

		if next > size {
			if err := readCtx.report(truncatedValue(currentTag, vr, valueStart, int64(length), size)); err != nil {
				return nil, err
			}
			break
		}

		if keep {
			if shouldDeferElement(currentTag, length, readDeferSize(opts)) {
				logDebug(ctx, "Defer size exceeded. Skipping forward to next data element.",
					AttrTag, currentTag.String(), AttrLen, length)
				markElementDeferred(elem, valueStart, length, cc)
			} else {
				value, err := v.bytes(valueStart, int64(length))
				if err != nil {
					break
				}
				logElementValue(ctx, valueStart, value)
				if err := assignOwnedElementBytes(elem, value, vr, cc, readCtx, valueStart); err != nil {
					return nil, err
				}
			}
			allElements = append(allElements, elem)
			if currentTag == TagCharset {
				if err := readCtx.reportUnknownCharacterSets(elem.Value, valueStart); err != nil {
					return nil, err
				}
				cc = cc.withCharsets(ParseCharacterSets(elem.Value))
			}
		}
		// Skip: advance without allocating the value (Go win vs ReadAll).
		pos = next
		continue
	}

	fd := assembleFileDataset(allElements, preamble, filename, modTime, cc.EncodingInfo, readCtx)
	if err := readCtx.flushInvalidCharacterData(); err != nil {
		return nil, err
	}
	return fd, nil
}

// readElementHeaderAt decodes a header already read by the ReaderAt loop through
// the shared decoder, so the streaming and in-memory readers agree on malformed
// cases. readErr preserves the streaming reader's truncated-read behavior.
func readElementHeaderAt(
	header []byte,
	readErr error,
	enc EncodingInfo,
	currentTag Tag,
	vr vrResolver,
) (h elementHeader, need int64, ok bool) {
	if readErr != nil {
		return elementHeader{}, 8, false
	}
	h, need, ok = decodeElementHeader(header, 0, currentTag, enc, vr)
	if !ok {
		return elementHeader{}, need, false
	}
	return h, need, true
}

func readUndefinedSequenceAt(
	v atView,
	offset int64,
	cc codecContext,
	opts *ReadOptions,
	ctx *readContext,
) (*Sequence, int64, error) {
	// Walk defined-length items without buffering the rest of the file. Stop at
	// SequenceDelimiter or the next non-Item tag (same rule as readSequenceItems).
	// Every chunk below is copied from offset, so diagnostics raised by the byte
	// parser are shifted back into source coordinates.
	defer ctx.setBase(offset)()
	pos := offset
	for pos+8 <= v.size {
		tag, err := v.tag(pos, cc.IsLittleEndian)
		if err != nil {
			return nil, pos, err
		}
		if tag == SequenceDelimiterTag {
			chunk, err := v.bytes(offset, pos-offset)
			if err != nil {
				return nil, pos, err
			}
			seq, _, err := readSequenceItems(chunk, 0, cc, opts, ctx)
			return seq, pos + 8, err
		}
		if tag != ItemTag {
			chunk, err := v.bytes(offset, pos-offset)
			if err != nil {
				return nil, pos, err
			}
			seq, _, err := readSequenceItems(chunk, 0, cc, opts, ctx)
			return seq, pos, err
		}
		b, err := v.bytes(pos+4, 4)
		if err != nil {
			return nil, pos, err
		}
		var itemLen uint32
		if cc.IsLittleEndian {
			itemLen = binary.LittleEndian.Uint32(b)
		} else {
			itemLen = binary.BigEndian.Uint32(b)
		}
		if itemLen == 0xFFFFFFFF {
			// Nested undefined item. The byte parser needs one contiguous chunk,
			// and it only needs it up to the delimiter that closes this sequence:
			// handing it everything to the end of the file made each nesting
			// level copy the whole remainder, so a 1 MB dataset nested three
			// deep copied 5.9 MB per read (69% of everything it allocated).
			chunk, err := undefinedSequenceChunk(v, offset, cc.EncodingInfo)
			if err != nil {
				return nil, pos, err
			}
			seq, parsed, err := readSequenceItems(chunk, 0, cc, opts, ctx)
			return seq, offset + parsed, err
		}
		pos += 8 + int64(itemLen)
	}
	chunk, err := v.bytes(offset, pos-offset)
	if err != nil {
		return nil, pos, err
	}
	seq, end, err := readSequenceItems(chunk, 0, cc, opts, ctx)
	return seq, offset + end, err
}

// undefinedSequenceChunk reads the undefined-length sequence at offset into one
// buffer that ends at the delimiter closing it, which is the chunk the byte
// parser wants.
//
// Headers are walked as the bytes arrive, so every byte of the sequence is read
// from the source exactly once and nothing past its end is read at all. Scanning
// first and copying afterwards -- the obvious shape, and the one that regressed
// file reads by 2x before this comment existed -- reads the whole region twice,
// because a block read costs the same whether it answers a 12-byte header or a
// whole value.
//
// depth counts the undefined-length constructs still open: the sequence itself,
// plus every nested undefined item or undefined-length value. Either delimiter
// closes one of them, which is the balance readDatasetElements keeps when it
// stops on ItemDelimiterTag or SequenceDelimiterTag.
func undefinedSequenceChunk(v atView, offset int64, enc EncodingInfo) ([]byte, error) {
	limit := v.size - offset
	if limit < 0 {
		return nil, io.ErrUnexpectedEOF
	}
	buf := make([]byte, 0, min(limit, atViewCacheBlockSize))

	// grow makes buf cover [offset, upTo). Reads are whole blocks so that the
	// values between two headers -- bytes the parser is going to be handed
	// anyway -- come in with the header instead of costing a read of their own.
	grow := func(upTo int64) error {
		upTo = min(upTo, v.size)
		for offset+int64(len(buf)) < upTo {
			have := int64(len(buf))
			want := min(have+max(have, atViewCacheBlockSize), limit)
			if want <= have {
				return io.ErrUnexpectedEOF
			}
			if int64(cap(buf)) < want {
				next := make([]byte, have, want)
				copy(next, buf)
				buf = next
			}
			buf = buf[:want]
			if _, err := io.ReadFull(io.NewSectionReader(v.ra, offset+have, want-have), buf[have:want]); err != nil {
				buf = buf[:have]
				return err
			}
		}
		return nil
	}

	depth := 1
	pos := offset
	for pos+8 <= v.size {
		// One read serves the tag, an item length and a data element header: 12
		// bytes is the widest any header can be.
		if err := grow(pos + 12); err != nil {
			return nil, err
		}
		b := buf[pos-offset : min(pos-offset+12, int64(len(buf)))]
		tag := readTagBytes(b, 0, enc.IsLittleEndian)
		if tag == SequenceDelimiterTag || tag == ItemDelimiterTag {
			depth--
			pos += 8
			if depth == 0 {
				return buf[:pos-offset], nil
			}
			continue
		}
		var (
			hdrSize int64
			length  uint32
		)
		if tag == ItemTag {
			hdrSize, length = 8, uint32At(b, 4, enc.IsLittleEndian)
		} else {
			// Only the header width matters here, and that comes from the wire:
			// implicit is always 8 bytes, explicit is 12 exactly when the
			// encoded VR carries a 32-bit length. The VR itself is irrelevant,
			// which is why the resolver is the zero value.
			h, _, ok := decodeElementHeader(b, 0, tag, enc, vrResolver{})
			if !ok {
				// Truncated header: hand over everything that is there and let
				// the parser report it the way it always has.
				if err := grow(v.size); err != nil {
					return nil, err
				}
				return buf, nil
			}
			hdrSize, length = int64(h.Size), h.Length
		}
		if length == 0xFFFFFFFF {
			depth++
			pos += hdrSize
			continue
		}
		pos += hdrSize + int64(length)
	}
	// Ran out of bytes before the delimiter: same chunk the caller used to hand
	// over unconditionally, so the truncation is diagnosed as before.
	if err := grow(v.size); err != nil {
		return nil, err
	}
	return buf, nil
}

// readOrSkipEncapsulated finds the end of encapsulated pixel data.
// If keep is true, returns the encaps bytes; otherwise only advances.
func readOrSkipEncapsulated(v atView, offset int64, littleEndian, keep bool) (endPos int64, value []byte, err error) {
	pos := offset
	for pos+8 <= v.size {
		tag, err := v.tag(pos, littleEndian)
		if err != nil {
			return pos, nil, err
		}
		if tag == SequenceDelimiterTag {
			end := pos + 8
			if !keep {
				return end, nil, nil
			}
			val, err := v.bytes(offset, pos-offset) // exclude sequence delimiter
			return end, val, err
		}
		if tag != ItemTag {
			break
		}
		b, err := v.bytes(pos+4, 4)
		if err != nil {
			return pos, nil, err
		}
		var itemLen uint32
		if littleEndian {
			itemLen = binary.LittleEndian.Uint32(b)
		} else {
			itemLen = binary.BigEndian.Uint32(b)
		}
		pos += 8
		if itemLen == 0xFFFFFFFF {
			rest, err := v.bytes(offset, v.size-offset)
			if err != nil {
				return pos, nil, err
			}
			enc, end, ok := readEncapsulatedPixelData(rest, 0, littleEndian)
			if !ok {
				raw, newPos := readBytesUntilDelimiter(rest, 0, SequenceDelimiterTag, littleEndian)
				if keep {
					return offset + newPos, raw, nil
				}
				return offset + newPos, nil, nil
			}
			if keep {
				return offset + end, enc, nil
			}
			return offset + end, nil, nil
		}
		pos += int64(itemLen)
	}
	if keep {
		val, err := v.bytes(offset, v.size-offset)
		return v.size, val, err
	}
	return v.size, nil, nil
}

func finishDeflated(
	ctx context.Context,
	inflated []byte,
	preamble []byte,
	metaElems []*Element,
	filename string,
	modTime int64,
	opts *ReadOptions,
) (*FileDataset, error) {
	sub := &ReadOptions{Force: true}
	if opts != nil {
		sub.DeferSize = opts.DeferSize
		sub.StopBeforePixels = opts.StopBeforePixels
		sub.SpecificTags = opts.SpecificTags
		sub.Logger = opts.Logger
		sub.OnDiagnostic = opts.OnDiagnostic
		sub.MaxInvalidCharacterDataDiagnostics = opts.MaxInvalidCharacterDataDiagnostics
		sub.ReportNonASCIIUnderDefaultCharset = opts.ReportNonASCIIUnderDefaultCharset
		// Every field the caller set has to be carried across, and this one decides
		// what the elements past the File Meta *mean*: dropping it would read the
		// inflated dataset against PS3.6 alone, so a Deflated file would resolve a
		// vendor's private elements to UN while the same file undeflated resolved
		// them properly.
		sub.Dictionary = opts.Dictionary
	}
	rest, err := readBytesOwned(ctx, inflated, filename, modTime, sub, true)
	if err != nil {
		return nil, err
	}
	fileMeta := NewFileMetaDataset()
	for _, elem := range metaElems {
		if elem.Tag.Group() == 0x0002 {
			fileMeta.Set(elem)
		}
	}
	if fileMeta.Len() > 0 {
		rest.FileMeta = fileMeta
		ts := determineTransferSyntax(fileMeta)
		rest.originalEnc = EncodingInfo{IsImplicitVR: ts.IsImplicitVR(), IsLittleEndian: ts.IsLittleEndian()}
		propagateEncoding(rest.Dataset, rest.originalEnc)
	}
	if len(preamble) > 0 {
		rest.Preamble = preamble
	}
	return rest, nil
}

func assembleFileDataset(
	allElements []*Element,
	preamble []byte,
	filename string,
	modTime int64,
	enc EncodingInfo,
	readCtx *readContext,
) *FileDataset {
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
		ds.originalEnc = EncodingInfo{IsImplicitVR: ts.IsImplicitVR(), IsLittleEndian: ts.IsLittleEndian()}
	} else {
		ds.originalEnc = enc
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
	return fd
}
