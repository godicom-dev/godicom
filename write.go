package godicom

import (
	"bytes"
	"compress/flate"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/godicom-dev/godicom/uid"
)

type writeState struct {
	sqDepth           int
	visitingSequences map[*Sequence]struct{}
	ctx               context.Context

	// onDiag and seqPath are the write side of readContext's diagnostic
	// bookkeeping: the hook to offer a rejected value to, and the sequences
	// enclosing whatever is being written, so a Diagnostic can name its Path.
	onDiag  func(Diagnostic) error
	seqPath []PathStep

	// valueValidation is WriteOptions.ValueValidation, Default for the paths
	// that take no options.
	valueValidation ValidationMode
}

func newWriteState() *writeState {
	return &writeState{visitingSequences: make(map[*Sequence]struct{}), ctx: context.Background()}
}

func newWriteStateCtx(ctx context.Context) *writeState {
	if ctx == nil {
		ctx = context.Background()
	}
	return &writeState{visitingSequences: make(map[*Sequence]struct{}), ctx: ctx}
}

// WriteOptions controls DICOM file writing behavior.
type WriteOptions struct {
	ImplicitVR        *bool
	LittleEndian      *bool
	EnforceFileFormat bool
	// Logger overrides the call-scoped slog logger for this write.
	// When nil, LoggerFromContext / DefaultLogger is used.
	Logger *slog.Logger
	// OnDiagnostic observes values the writer would otherwise encode silently
	// even though godicom's own reader would raise a diagnostic on the result --
	// a fractional float in an IS, a DS longer than the 16 bytes PS3.5 allows.
	// Returning nil keeps the old behaviour (write the value as it stands);
	// returning a non-nil error fails the write with it, so
	//
	//	OnDiagnostic: func(d Diagnostic) error { return d }
	//
	// refuses to produce a file a strict receiver would reject. It mirrors
	// ReadOptions.OnDiagnostic and receives the same Diagnostic type, with Kind
	// DiagnosticInvalidValue and no Offset -- nothing has been read.
	//
	// Values written straight from the bytes they were read as are not offered:
	// re-encoding is skipped for them, and the read that produced them already
	// had its own chance to report. Only write paths that take a *WriteOptions
	// can carry a hook, so EncodeDataset and WriteDataset never call one.
	OnDiagnostic func(Diagnostic) error
	// ValueValidation is pydicom's writing_validation_mode. The zero value is
	// the behaviour godicom has always had: every value checked, every
	// rejection offered to OnDiagnostic, the value written when the hook
	// returns nil -- which is pydicom's WARN, spelled by a hook's return
	// value until an enum was worth having. ValidationIgnore skips the checks
	// entirely, for a caller round-tripping a file at speed. ValidationRaise
	// fails the write with the first rejected value's Diagnostic, hook or no
	// hook, refusing to produce a file a strict receiver would reject:
	//
	//	err := godicom.WriteFile("out.dcm", ds, &godicom.WriteOptions{
	//		ValueValidation: godicom.ValidationRaise,
	//	})
	//
	// The hook is not consulted in a Raise mode: it fails on its own, where a
	// Warn mode leaves the decision to the hook's return value. The paths
	// without a *WriteOptions -- EncodeDataset, WriteDataset, WriteElement --
	// keep the zero value.
	ValueValidation ValidationMode
}

type writeSource struct {
	dataset  *Dataset
	fileMeta *FileMetaDataset
	preamble []byte
}

// validateWriteSource runs every check that can reject a file before its first
// byte is written. writeTo repeats them, because it is also reachable from the
// io.Writer entry points where there is no file to protect -- but a caller that
// names a path gets the refusal while the path is still untouched, which is the
// only version of the failure it can recover from.
func validateWriteSource(source writeSource) error {
	if source.dataset == nil {
		return fmt.Errorf("godicom: missing dataset")
	}
	for _, elem := range source.dataset.Iter() {
		switch elem.Tag.Group() {
		case 0x0000:
			return fmt.Errorf(
				"godicom: Command Set elements (0000,eeee) are not allowed when writing a file; write the dataset alone instead",
			)
		case 0x0002:
			return fmt.Errorf(
				"godicom: File Meta Information group elements (0002,eeee) must be in FileDataset.FileMeta, not the dataset",
			)
		}
	}
	if err := validateCharsetChange(source.dataset); err != nil {
		return err
	}
	return ValidateFileMeta(source.fileMeta, false)
}

// writeTo encodes a Part 10 DICOM file to w.
func writeTo(ctx context.Context, w io.Writer, source writeSource, opts *WriteOptions) error {
	if opts == nil {
		opts = &WriteOptions{}
	}
	ctx = loggerContext(ctx, opts.Logger, ComponentWriter)

	if source.dataset == nil {
		return fmt.Errorf("godicom: missing dataset")
	}

	for _, elem := range source.dataset.Iter() {
		switch elem.Tag.Group() {
		case 0x0000:
			return fmt.Errorf(
				"godicom: Command Set elements (0000,eeee) are not allowed when writing a file; write the dataset alone instead",
			)
		case 0x0002:
			return fmt.Errorf(
				"godicom: File Meta Information group elements (0002,eeee) must be in FileDataset.FileMeta, not the dataset",
			)
		}
	}

	// Before the preamble and File Meta go out: a refusal here leaves no partial
	// file behind, which matters for a caller that writes straight to a path.
	if err := validateCharsetChange(source.dataset); err != nil {
		return err
	}

	fileMeta := source.fileMeta
	if fileMeta != nil {
		fileMeta = cloneFileMeta(fileMeta)
	}

	// Determine encoding (transfer syntax in file meta takes priority over originalEnc).
	enc, encErr := determineWriteEncoding(fileMeta, source.dataset, opts)
	if encErr != nil {
		return encErr
	}
	if ts, ok := transferSyntaxUID(fileMeta); ok && ts != "" {
		logDebug(ctx, "write encoding", AttrTransferSyntax, string(ts))
	} else {
		logDebug(ctx, "write encoding",
			"implicit_vr", enc.IsImplicitVR,
			"little_endian", enc.IsLittleEndian,
		)
	}

	if !opts.EnforceFileFormat && enc.IsImplicitVR && !enc.IsLittleEndian {
		return fmt.Errorf("godicom: implicit VR and big endian is not a valid encoding combination")
	}

	if opts.EnforceFileFormat {
		if fileMeta == nil {
			fileMeta = NewFileMetaDataset()
		}

		// Under EnforceFileFormat, fill TransferSyntaxUID from the resolved
		// encoding when missing. Unlike pydicom (which skips Explicit VR LE),
		// godicom also fills Explicit VR Little Endian because NewDataset
		// defaults to that encoding.
		ts, _ := transferSyntaxUID(fileMeta)
		if ts == "" {
			if enc.IsImplicitVR && enc.IsLittleEndian {
				fileMeta.Set(NewDataElement(MustTag("TransferSyntaxUID"), VRUI, ImplicitVRLittleEndian))
			} else if !enc.IsImplicitVR && enc.IsLittleEndian {
				fileMeta.Set(NewDataElement(MustTag("TransferSyntaxUID"), VRUI, ExplicitVRLittleEndian))
			} else if !enc.IsImplicitVR && !enc.IsLittleEndian {
				fileMeta.Set(NewDataElement(MustTag("TransferSyntaxUID"), VRUI, ExplicitVRBigEndian))
			}
		}

		if sopClass, ok := source.dataset.GetString(MustTag("SOPClassUID")); ok {
			if metaClass, ok := fileMeta.GetString(MustTag("MediaStorageSOPClassUID")); !ok || metaClass == "" || metaClass != sopClass {
				fileMeta.Set(NewDataElement(MustTag("MediaStorageSOPClassUID"), VRUI, UID(sopClass)))
			}
		}
		if sopInstance, ok := source.dataset.GetString(MustTag("SOPInstanceUID")); ok {
			if metaInstance, ok := fileMeta.GetString(MustTag("MediaStorageSOPInstanceUID")); !ok || metaInstance == "" || metaInstance != sopInstance {
				fileMeta.Set(NewDataElement(MustTag("MediaStorageSOPInstanceUID"), VRUI, UID(sopInstance)))
			}
		}

		if err := ValidateFileMeta(fileMeta, true); err != nil {
			return err
		}
	}

	if ts, ok := transferSyntaxUID(fileMeta); ok {
		if ts.IsCompressed() {
			if elem, ok := source.dataset.Get(MustTag("PixelData")); ok {
				elem.IsUndefinedLength = true
			}
		}
	}

	preamble := source.preamble
	writePreamble := len(preamble) > 0
	if opts.EnforceFileFormat && !writePreamble {
		preamble = make([]byte, 128)
		writePreamble = true
	}
	if writePreamble {
		if len(preamble) != 128 {
			return fmt.Errorf("godicom: preamble must be 128 bytes, got %d", len(preamble))
		}
		if _, err := w.Write(preamble); err != nil {
			return err
		}
		if _, err := w.Write([]byte("DICM")); err != nil {
			return err
		}
	}

	// Write File Meta Information (always Explicit VR Little Endian)
	fp := newDicomWriter(w)
	fp.SetByteOrder(true)

	if fileMeta != nil && fileMeta.Len() > 0 {
		if err := writeFileMetaInfo(fp, fileMeta, opts.EnforceFileFormat); err != nil {
			return fmt.Errorf("godicom: error writing file meta: %w", err)
		}
	}

	// Write dataset
	fp.SetByteOrder(enc.IsLittleEndian)

	tsUID := UID("")
	if fileMeta != nil {
		tsUID, _ = transferSyntaxUID(fileMeta)
	}

	cc := codecContext{EncodingInfo: enc}
	reencode := encodingChanged(source.dataset, enc)

	// The write state, not codecContext, carries the diagnostic hook: it is not
	// encoding state, and writeState already exists to hold what spans one write
	// the way readContext does for one parse.
	st := newWriteStateCtx(ctx)
	st.onDiag = opts.OnDiagnostic
	st.valueValidation = opts.ValueValidation

	if tsUID.IsDeflated() {
		var datasetBuf bytes.Buffer
		dsWriter := newDicomWriter(&datasetBuf)
		dsWriter.SetByteOrder(enc.IsLittleEndian)
		if err := writeDatasetState(dsWriter, source.dataset, cc, reencode, st); err != nil {
			return fmt.Errorf("godicom: error writing dataset: %w", err)
		}
		var deflated bytes.Buffer
		fw, err := flate.NewWriter(&deflated, flate.DefaultCompression)
		if err != nil {
			return fmt.Errorf("godicom: error creating deflater: %w", err)
		}
		if _, err := fw.Write(datasetBuf.Bytes()); err != nil {
			return fmt.Errorf("godicom: error deflating dataset: %w", err)
		}
		if err := fw.Close(); err != nil {
			return fmt.Errorf("godicom: error closing deflater: %w", err)
		}
		payload := deflated.Bytes()
		if len(payload)%2 == 1 {
			payload = append(payload, 0)
		}
		if _, err := fp.Write(payload); err != nil {
			return fmt.Errorf("godicom: error writing deflated dataset: %w", err)
		}
		return nil
	}

	if err := writeDatasetState(fp, source.dataset, cc, reencode, st); err != nil {
		return fmt.Errorf("godicom: error writing dataset: %w", err)
	}

	return nil
}

func writeFileMetaInfo(fp *dicomIO, fileMeta *FileMetaDataset, enforceStandard bool) error {
	if fileMeta == nil {
		return nil
	}
	if err := ValidateFileMeta(fileMeta, false); err != nil {
		return err
	}

	if enforceStandard {
		if _, ok := fileMeta.Get(MustTag("FileMetaInformationGroupLength")); !ok {
			fileMeta.Set(NewDataElement(MustTag("FileMetaInformationGroupLength"), VRUL, uint32(0)))
		}
	}

	var buf bytes.Buffer
	metaWriter := newDicomWriter(&buf)
	metaWriter.SetByteOrder(true)
	for _, elem := range fileMeta.Iter() {
		if elem.Tag.Group() != 0x0002 {
			continue
		}
		if err := writeElement(metaWriter, elem, fileMetaCodec, false); err != nil {
			return err
		}
	}

	if enforceStandard {
		if elem, ok := fileMeta.Get(MustTag("FileMetaInformationGroupLength")); ok {
			elem.Value = uint32(buf.Len() - 12)
			elem.RawValue = nil
			buf.Reset()
			metaWriter = newDicomWriter(&buf)
			metaWriter.SetByteOrder(true)
			for _, e := range fileMeta.Iter() {
				if e.Tag.Group() != 0x0002 {
					continue
				}
				if err := writeElement(metaWriter, e, fileMetaCodec, false); err != nil {
					return err
				}
			}
		}
	}

	if _, err := fp.Write(buf.Bytes()); err != nil {
		return err
	}
	return nil
}

func transferSyntaxUID(fileMeta *FileMetaDataset) (UID, bool) {
	if fileMeta == nil {
		return "", false
	}
	s, ok := fileMeta.GetString(MustTag("TransferSyntaxUID"))
	return UID(s), ok
}

// determineWriteEncoding selects implicit VR and endianness for writing.
// Mirrors pydicom.filewriter._determine_encoding (non-force path).
func determineWriteEncoding(fileMeta *FileMetaDataset, ds *Dataset, opts *WriteOptions) (EncodingInfo, error) {
	if opts == nil {
		opts = &WriteOptions{}
	}

	var (
		hasFallback bool
		fallbackImp bool
		fallbackLit bool
	)
	if opts.ImplicitVR != nil {
		fallbackImp = *opts.ImplicitVR
		fallbackLit = true
		hasFallback = true
		if opts.LittleEndian != nil {
			fallbackLit = *opts.LittleEndian
		}
	} else if opts.LittleEndian != nil {
		fallbackImp = ds.originalEnc.IsImplicitVR
		fallbackLit = *opts.LittleEndian
		hasFallback = true
	} else {
		fallbackImp = ds.originalEnc.IsImplicitVR
		fallbackLit = ds.originalEnc.IsLittleEndian
		hasFallback = true
	}

	ts, hasTS := transferSyntaxUID(fileMeta)
	if !hasTS || ts == "" {
		if !hasFallback {
			return EncodingInfo{}, fmt.Errorf(
				"godicom: unable to determine the encoding to use for writing the dataset; set FileMeta TransferSyntaxUID or WriteOptions ImplicitVR/LittleEndian",
			)
		}
		return EncodingInfo{IsImplicitVR: fallbackImp, IsLittleEndian: fallbackLit}, nil
	}

	info, known := uid.Lookup(ts)
	if known && info.IsTransferSyntax {
		if opts.ImplicitVR != nil && *opts.ImplicitVR != info.IsImplicitVR {
			return EncodingInfo{}, fmt.Errorf(
				"godicom: ImplicitVR=%t is inconsistent with transfer syntax %q",
				*opts.ImplicitVR, ts,
			)
		}
		if opts.LittleEndian != nil && *opts.LittleEndian != info.IsLittleEndian {
			return EncodingInfo{}, fmt.Errorf(
				"godicom: LittleEndian=%t is inconsistent with transfer syntax %q",
				*opts.LittleEndian, ts,
			)
		}
		return EncodingInfo{IsImplicitVR: info.IsImplicitVR, IsLittleEndian: info.IsLittleEndian}, nil
	}

	if known && !info.IsTransferSyntax {
		return EncodingInfo{}, fmt.Errorf(
			"godicom: Transfer Syntax UID %q is not a valid transfer syntax",
			ts,
		)
	}

	// Private / unknown UID: require both encoding options.
	if opts.ImplicitVR == nil || opts.LittleEndian == nil {
		return EncodingInfo{}, fmt.Errorf(
			"godicom: ImplicitVR and LittleEndian are required when using a private transfer syntax",
		)
	}
	return EncodingInfo{IsImplicitVR: *opts.ImplicitVR, IsLittleEndian: *opts.LittleEndian}, nil
}

func encodingChanged(ds *Dataset, enc EncodingInfo) bool {
	return enc != ds.originalEnc
}

// charsetChanged reports whether SpecificCharacterSet differs from the value
// captured when the dataset was read. Changing the character set requires
// re-encoding text/PN values from decoded Unicode (pydicom test_changed_character_set).
func charsetChanged(ds *Dataset) bool {
	if ds == nil || ds.originalCharsets == nil {
		return false
	}
	current := ConvertCharacterSets(datasetCharacterSets(ds))
	original := ConvertCharacterSets(ds.originalCharsets)
	if len(current) != len(original) {
		return true
	}
	for i := range current {
		if current[i] != original[i] {
			return true
		}
	}
	return false
}

// validateCharsetChange refuses to write a dataset whose (0008,0005) was changed
// while text values still hold the undecoded bytes of the source. Those bytes
// were never text, so re-encoding them replaces every non-ASCII run with U+FFFD:
// the value is destroyed, and the file looks fine afterwards. Dataset.
// ReinterpretCharacterSet decodes the bytes under the declared set instead, and
// leaves the dataset consistent so this passes. A dataset read under a set that
// does decode is unaffected -- its values are Unicode, and re-encoding them is
// the documented behaviour of a charset change.
func validateCharsetChange(ds *Dataset) error {
	if !charsetChanged(ds) || charsetDecodesText(ds.originalCharsets) {
		return nil
	}
	tag, found, err := firstUndecodedTextTag(ds)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	return fmt.Errorf(
		"%w: %s holds bytes that were read as %q and never decoded; call Dataset.ReinterpretCharacterSet with the new %s before changing it",
		ErrCharsetChangeLosesText, tagName(tag), strings.Join(ds.originalCharsets, `\`), TagCharset,
	)
}

// writeDataset writes ds with a fresh write state, and so with no diagnostic
// hook. Callers that have a *WriteOptions build the state themselves and use
// writeDatasetState, so their hook survives the recursion into sequence items.
func writeDataset(ctx context.Context, fp *dicomIO, ds *Dataset, cc codecContext, reencodeValues bool) error {
	return writeDatasetState(fp, ds, cc, reencodeValues, newWriteStateCtx(ctx))
}

func writeDatasetState(fp *dicomIO, ds *Dataset, cc codecContext, reencodeValues bool, st *writeState) error {
	if st == nil {
		st = newWriteState()
	}
	if len(cc.Charsets) == 0 {
		cc.Charsets = []string{DefaultCharacterSet}
	}
	cc.Charsets = append([]string(nil), cc.Charsets...)

	// A dataset read under a set that does not decode (ISO_IR 6 or absent) keeps
	// the file's bytes as its text values. Changing (0008,0005) then re-encodes
	// those bytes as if they were text, and every non-ASCII run becomes U+FFFD.
	// Refuse instead of writing a corrupted name; ReinterpretCharacterSet is the
	// repair, and it leaves the dataset consistent so this check passes.
	if err := validateCharsetChange(ds); err != nil {
		return err
	}

	reencode := reencodeValues || charsetChanged(ds)
	if !cc.IsImplicitVR || reencode {
		if err := CorrectAmbiguousVR(ds, cc.IsLittleEndian, nil); err != nil {
			return err
		}
	} else if err := CorrectAmbiguousVRPreservingRaw(ds, cc.IsLittleEndian, nil); err != nil {
		return err
	}

	for _, elem := range ds.Iter() {
		if elem.Tag.Group() == 0x0002 {
			continue // Already written as file meta
		}
		// Do not write retired Group Length (see PS3.5, 7.2)
		if elem.Tag.Element() == 0 && elem.Tag.Group() > 6 {
			continue
		}
		if err := writeElementState(fp, elem, cc, reencode, st); err != nil {
			return err
		}
		if elem.Tag == TagCharset {
			cc = cc.withCharsets(ParseCharacterSets(elem.Value))
		}
	}
	return nil
}

// WriteFile writes a Dataset to a DICOM file.
func WriteFile(filename string, ds *Dataset, opts *WriteOptions) error {
	return WriteFileContext(context.Background(), filename, ds, opts)
}

// WriteFileContext is like WriteFile but uses ctx for cancellation and logging.
func WriteFileContext(ctx context.Context, filename string, ds *Dataset, opts *WriteOptions) error {
	return writeFile(ctx, filename, writeSource{dataset: ds}, opts)
}

// EncodeFile encodes fd as a Part 10 DICOM file (preamble + DICM + File Meta + dataset).
func EncodeFile(fd *FileDataset, opts *WriteOptions) ([]byte, error) {
	return EncodeFileContext(context.Background(), fd, opts)
}

// EncodeFileContext is like EncodeFile but uses ctx for cancellation and logging.
func EncodeFileContext(ctx context.Context, fd *FileDataset, opts *WriteOptions) ([]byte, error) {
	if fd == nil {
		return nil, fmt.Errorf("godicom: missing FileDataset")
	}
	var buf bytes.Buffer
	if err := WriteContext(ctx, &buf, fd, opts); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Write encodes fd as a Part 10 DICOM file to w.
func Write(w io.Writer, fd *FileDataset, opts *WriteOptions) error {
	return WriteContext(context.Background(), w, fd, opts)
}

// WriteContext is like Write but uses ctx for cancellation and logging.
func WriteContext(ctx context.Context, w io.Writer, fd *FileDataset, opts *WriteOptions) error {
	if fd == nil {
		return fmt.Errorf("godicom: missing FileDataset")
	}
	return writeTo(ctx, w, writeSource{
		dataset:  fd.Dataset,
		fileMeta: fd.FileMeta,
		preamble: fd.Preamble,
	}, opts)
}

// EncodeDataset encodes ds as a DICOM dataset only (no preamble / File Meta),
// using ts for VR, endianness, and Deflated compression when applicable.
// Suitable for DIMSE C-STORE / C-FIND payloads.
func EncodeDataset(ds *Dataset, ts UID) ([]byte, error) {
	info, known := uid.Lookup(ts)
	if !known || !info.IsTransferSyntax {
		return nil, fmt.Errorf(
			"godicom: Transfer Syntax UID %q is not a known transfer syntax; use EncodeDatasetEncoding",
			ts,
		)
	}
	if ts.IsCompressed() {
		if elem, ok := ds.Get(MustTag("PixelData")); ok {
			elem.IsUndefinedLength = true
		}
	}
	return encodeDataset(ds, info.IsImplicitVR, info.IsLittleEndian, ts.IsDeflated())
}

// EncodeDatasetEncoding encodes ds with explicit VR/endian flags (no preamble /
// File Meta). Matches pynetdicom.dsutils.encode / pydicom write_dataset.
func EncodeDatasetEncoding(ds *Dataset, isImplicitVR, isLittleEndian bool) ([]byte, error) {
	if isImplicitVR && !isLittleEndian {
		return nil, fmt.Errorf("godicom: implicit VR and big endian is not a valid encoding combination")
	}
	return encodeDataset(ds, isImplicitVR, isLittleEndian, false)
}

// WriteDataset encodes ds with transfer syntax ts and writes the result to w.
func WriteDataset(w io.Writer, ds *Dataset, ts UID) error {
	b, err := EncodeDataset(ds, ts)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func encodeDataset(ds *Dataset, isImplicit, isLittleEndian, deflated bool) ([]byte, error) {
	if ds == nil {
		return nil, fmt.Errorf("godicom: missing dataset")
	}
	for _, elem := range ds.Iter() {
		switch elem.Tag.Group() {
		case 0x0000:
			return nil, fmt.Errorf(
				"godicom: Command Set elements (0000,eeee) are not allowed in EncodeDataset",
			)
		case 0x0002:
			return nil, fmt.Errorf(
				"godicom: File Meta Information group elements (0002,eeee) are not allowed in EncodeDataset; encode the dataset alone",
			)
		}
	}

	var datasetBuf bytes.Buffer
	fp := newDicomWriter(&datasetBuf)
	fp.SetByteOrder(isLittleEndian)
	enc := EncodingInfo{IsImplicitVR: isImplicit, IsLittleEndian: isLittleEndian}
	if err := writeDataset(context.Background(), fp, ds, codecContext{EncodingInfo: enc}, encodingChanged(ds, enc)); err != nil {
		return nil, fmt.Errorf("godicom: error encoding dataset: %w", err)
	}

	if !deflated {
		return datasetBuf.Bytes(), nil
	}

	var deflatedBuf bytes.Buffer
	fw, err := flate.NewWriter(&deflatedBuf, flate.DefaultCompression)
	if err != nil {
		return nil, fmt.Errorf("godicom: error creating deflater: %w", err)
	}
	if _, err := fw.Write(datasetBuf.Bytes()); err != nil {
		return nil, fmt.Errorf("godicom: error deflating dataset: %w", err)
	}
	if err := fw.Close(); err != nil {
		return nil, fmt.Errorf("godicom: error closing deflater: %w", err)
	}
	payload := deflatedBuf.Bytes()
	if len(payload)%2 == 1 {
		payload = append(payload, 0)
	}
	return payload, nil
}
