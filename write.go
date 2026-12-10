package godicom

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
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

// writeFile writes a Dataset to a DICOM file.
//
// The bytes go to a temporary file beside the target, which is renamed onto it
// only once the whole write has succeeded. Everything the writer can reject --
// a value the VR cannot hold, a strict OnDiagnostic hook, a character set
// changed without re-encoding -- is found part way through the stream, and a
// half-written file is worse than no file: it opens, so nothing downstream
// notices. The rename means a failure leaves the previous file as it was.
func writeFile(ctx context.Context, filename string, source writeSource, opts *WriteOptions) error {
	// Checked before a file is created at all: these need no I/O to fail, and
	// this is the same refusal a caller gets from writeTo.
	if err := validateWriteSource(source); err != nil {
		return err
	}

	perm, replaceable := replaceableMode(filename)
	if !replaceable {
		return writeInPlace(ctx, filename, source, opts)
	}

	f, err := createSibling(filename, perm)
	if err != nil {
		return err
	}
	name := f.Name()
	committed := false
	defer func() {
		// Best effort: the temporary file is a name the caller never asked for,
		// but a failure to remove it must not replace the error being returned.
		if !committed {
			_ = f.Close()
			_ = os.Remove(name)
		}
	}()

	if err := writeTo(ctx, f, source, opts); err != nil {
		return err
	}
	// Close before the rename, not deferred until after it: a Close error is the
	// last chance to hear that the data did not reach the file, and once the
	// name has moved that report would come too late to be acted on.
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, filename); err != nil {
		return err
	}
	committed = true
	return nil
}

// replaceableMode reports the permission bits a replacement file should carry,
// and whether filename can be replaced by a rename at all. Zero means "the mode
// os.Create would have asked for", with the umask deciding the rest.
//
// A path that exists as something other than a regular file is written through
// instead: rename swaps the name, so a symlink would turn into a plain file and
// a device or a pipe would be replaced by one.
func replaceableMode(filename string) (os.FileMode, bool) {
	info, err := os.Lstat(filename)
	if err != nil {
		// Not there, or not stat-able. Let the open decide whether the path is
		// usable -- it gives the better error.
		return 0, true
	}
	if !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Mode().Perm(), true
}

// writeInPlace is the old behaviour, kept for a path whose mode forbids the
// rename: the bytes go straight to the named file, so a failure can leave a
// partial one.
func writeInPlace(ctx context.Context, filename string, source writeSource, opts *WriteOptions) error {
	f, err := os.Create(filename)
	if err != nil {
		return err
	}
	if err := writeTo(ctx, f, source, opts); err != nil {
		// The write error is the one to report; a Close failure after it would
		// only replace it with a less specific error.
		_ = f.Close()
		return err
	}
	return f.Close()
}

// createSibling creates an empty file in filename's directory, so the rename
// that follows stays inside one filesystem -- os.Rename fails across devices,
// and a temp directory would usually be a different one.
//
// The permission bits go through os.OpenFile rather than os.CreateTemp because
// the latter always creates 0600, and through Chmod as well when a mode is
// specified, because O_CREATE would run it through the umask and a file that was
// 0600 would come back as 0644 on a permissive system.
func createSibling(filename string, perm os.FileMode) (*os.File, error) {
	dir, base := filepath.Split(filename)
	// A zero mode means the target did not exist, so there is nothing to copy:
	// ask for what os.Create asks for and let the umask narrow it.
	keepMode := perm != 0
	if !keepMode {
		perm = 0o666
	}
	for attempt := 0; ; attempt++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, "."+base+".godicom-"+hex.EncodeToString(b[:]))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			if !keepMode {
				return f, nil
			}
			if err := f.Chmod(perm); err != nil {
				_ = f.Close()
				_ = os.Remove(name)
				return nil, err
			}
			return f, nil
		}
		if !errors.Is(err, fs.ErrExist) || attempt == 4 {
			return nil, err
		}
	}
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

	// For undefined-length SQs, write items + delimiters
	if isSQ && sqBuf == nil {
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
func encodeValue(elem *Element, cc codecContext, st *writeState) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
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

// encodeStringWithCharsets renders a value for one of the text VRs.
//
// It refuses a Go type the VR has no rendering for instead of formatting it with
// fmt's default verb. That fallback is how a LO element holding []int{1,2}
// reached the file as "[1 2]": the validator downstream could not classify the
// value either, so nothing was reported and the caller's type mistake became
// patient data. A type that implements Stringer is still accepted, because such
// a type has declared its own string form -- but reportInvalidStringValue flags
// it, since that form is not something this package can check.
func encodeStringWithCharsets(elem *Element, charsets []string) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	useCharsets := vrUsesCharacterSet(elem.VR) && needsCharsetEncode(charsets)

	// A multi-valued element is walked through the multiValue interface, so
	// every MultiValue[T] is rendered by the per-value rule below, whatever T
	// the caller happened to pick. The per-type cases this replaces listed the
	// handful of T the decoder produces and refused the rest: a UI element
	// holding MultiValue[UID] and a DA element holding MultiValue[string] were
	// rejected for no reason beyond not being on the list.
	if mv, ok := elem.Value.(multiValue); ok {
		return joinValues(mv.Len(), func(i int) ([]byte, error) {
			part, err := stringPart(elem, mv.item(i), useCharsets, charsets)
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			return part, nil
		})
	}

	// The []T forms hold the same values in a slice rather than in a
	// MultiValue, so they go through the same per-value rule.
	switch v := elem.Value.(type) {
	case []string:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []DA:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []TM:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []DT:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	}
	return stringPart(elem, elem.Value, useCharsets, charsets)
}

// stringPart renders one value of a text VR. A value is spelled the same whether
// the element holds one of them or ten, so the scalar and the multi-valued case
// are this one function.
func stringPart(elem *Element, val any, useCharsets bool, charsets []string) ([]byte, error) {
	switch v := val.(type) {
	case string:
		if useCharsets {
			return EncodeBytesWithCharsets(v, charsets), nil
		}
		return []byte(v), nil
	case []byte:
		return v, nil
	case UID:
		return []byte(string(v)), nil
	case PersonName:
		if useCharsets {
			return EncodePersonNameWithCharsets(v, charsets), nil
		}
		return []byte(v.String()), nil
	case DA:
		return []byte(v.String()), nil
	case TM:
		return []byte(v.String()), nil
	case DT:
		return []byte(v.String()), nil
	case DS:
		return []byte(v.String()), nil
	case IS:
		return []byte(v.String()), nil
	case fmt.Stringer:
		if useCharsets {
			return EncodeBytesWithCharsets(v.String(), charsets), nil
		}
		return []byte(v.String()), nil
	}
	return nil, unencodableValue(elem, val)
}

// joinValues renders n values with render and joins them with the backslash
// PS3.5 6.2 uses to separate the values of one element.
func joinValues(n int, render func(int) ([]byte, error)) ([]byte, error) {
	parts := make([][]byte, n)
	for i := 0; i < n; i++ {
		part, err := render(i)
		if err != nil {
			return nil, err
		}
		parts[i] = part
	}
	return bytes.Join(parts, []byte{'\\'}), nil
}

// encodeNumberString renders a DS or IS value.
//
// An integer of any width has a defined integer-string spelling, so it is
// rendered and left to reportInvalidNumberString to judge: an IS holding
// 3000000000 is well-formed but out of the range PS3.5 gives the VR, and that is
// a diagnostic the caller decides about, not an encoding failure. A value with
// no numeric spelling at all is refused here.
//
// Multi-valued elements are walked through the multiValue interface rather than
// one case per MultiValue[T]; the per-type cases this replaced had already
// missed MultiValue[int64] and MultiValue[uint64].
func encodeNumberString(elem *Element) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	if mv, ok := elem.Value.(multiValue); ok {
		parts := make([]string, mv.Len())
		for i := 0; i < mv.Len(); i++ {
			part, err := numberStringPart(elem, mv.item(i))
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			parts[i] = part
		}
		return []byte(strings.Join(parts, "\\")), nil
	}
	part, err := numberStringPart(elem, elem.Value)
	if err != nil {
		return nil, err
	}
	return []byte(part), nil
}

// numberStringPart renders one DS or IS value by its own Go type. DS and IS both
// hold text on the wire, so a string passes through untouched and is measured by
// the validator; every numeric type is spelled the way its VR spells it.
func numberStringPart(elem *Element, val any) (string, error) {
	switch x := val.(type) {
	case string:
		return x, nil
	case int:
		return strconv.FormatInt(int64(x), 10), nil
	case int8:
		return strconv.FormatInt(int64(x), 10), nil
	case int16:
		return strconv.FormatInt(int64(x), 10), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		return formatDecimalString(elem.VR, float64(x))
	case float64:
		return formatDecimalString(elem.VR, x)
	case DS:
		return x.String(), nil
	case IS:
		return x.String(), nil
	}
	return "", unencodableValue(elem, val)
}

// formatDecimalString renders a float for a DS element the way the DS type
// already does, so a value stored as a plain float64 reaches the file
// identically to the same value stored as a DS.
//
// fmt's %g has no length bound, but PS3.5 caps DS at 16 bytes, so %g overran it
// for anything needing more than 16 significant characters: SetFloat with 1.0/3.0
// wrote "0.3333333333333333" (18 bytes), which godicom's own IsValidDS rejects
// and a strict receiver is entitled to refuse. FormatNumberAsDS is the same
// truncation pydicom's format_number_as_ds applies.
//
// A non-finite float has no DS or IS spelling at all -- %g renders it "NaN",
// "+Inf" or "-Inf", none of which is a decimal or integer string -- so it is
// refused rather than written. Refusing is the only honest option: the DS the
// caller asked for does not exist.
//
// Only VRDS gets the DS length and precision rules. A fractional float in an IS
// is invalid too, but it has no correct spelling to fall back on -- rounding it
// would silently change the value -- so it keeps its %g form and is reported to
// WriteOptions.OnDiagnostic, which is where the caller decides between writing
// it and failing. See reportInvalidNumberString.
func formatDecimalString(vr VR, val float64) (string, error) {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return "", fmt.Errorf("%g has no valid %s representation", val, vr)
	}
	if vr != VRDS {
		return fmt.Sprintf("%g", val), nil
	}
	return FormatNumberAsDS(val)
}

// reportInvalidNumberString offers every part of an encoded DS or IS value that
// godicom's own reader would raise a diagnostic on to the write-side hook.
//
// The writer used to hand these to the file with nothing said. A float64 of 1.5
// in an IS was formatted "1.5", which no IS parser accepts. A DS handed in as an
// 18-character string went out at 18 characters, over the 16 PS3.5 allows. An
// int of 3000000000 in an IS is spelled correctly but outside the range PS3.5
// gives the VR.
//
// The value is still written when the hook returns nil, or when there is no hook
// at all, which is what every existing caller gets: a caller round-tripping a
// file it did not create should not be forced to repair values it never chose.
// Returning the diagnostic makes it a write failure instead. This is the same
// three-way choice pydicom spells IGNORE / WARN / RAISE in
// config.settings.writing_validation_mode, without a mode enum: the hook's
// presence and its return value say which one the caller wants.
//
// The parts are split on the value multiplicity backslash, which neither a DS
// nor an IS may contain, and each is checked on its own -- the joined string
// would fail every check for the separator alone. An empty part is not reported:
// PS3.5 allows an absent value in a multi-valued element, and pydicom's
// validators skip it too.
func reportInvalidNumberString(elem *Element, encoded []byte, st *writeState) error {
	if len(encoded) == 0 || (elem.VR != VRDS && elem.VR != VRIS) {
		return nil
	}
	if st != nil && st.valueValidation == ValidationIgnore {
		return nil
	}
	for _, part := range strings.Split(string(encoded), "\\") {
		reason := numberStringReason(elem.VR, part)
		if reason == nil {
			continue
		}
		d := Diagnostic{
			Kind: DiagnosticInvalidValue,
			Tag:  elem.Tag,
			VR:   elem.VR,
			Err:  reason,
		}
		if st != nil && st.valueValidation == ValidationRaise {
			return d
		}
		if err := st.report(d); err != nil {
			return err
		}
	}
	return nil
}

// numberStringReason returns why part is not a valid value for a DS or IS
// element, or nil when it is one. The checks are the ones godicom already
// applies when reading: IsValidDS and IsValidIS for length and spelling, plus
// ISInRange for the range PS3.5 gives an IS but its spelling does not.
func numberStringReason(vr VR, part string) error {
	if part == "" {
		return nil
	}
	if vr == VRDS {
		if IsValidDS(part) {
			return nil
		}
		if len(part) > maxDSLength {
			return fmt.Errorf("%q is %d bytes, over the %d a DS allows", part, len(part), maxDSLength)
		}
		return fmt.Errorf("%q is not a decimal string", part)
	}
	if !IsValidIS(part) {
		if len(part) > maxISLength {
			return fmt.Errorf("%q is %d bytes, over the %d an IS allows", part, len(part), maxISLength)
		}
		return fmt.Errorf("%q is not an integer string", part)
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && !ISInRange(n) {
		return fmt.Errorf("%q is outside [%d, %d], the range an IS allows", part, minISValue, maxISValue)
	}
	return nil
}

// reportInvalidStringValue offers every value of a string-VR element that
// violates PS3.5 Table 6.2-1 to the write-side hook -- wrong length, characters
// the VR does not define, a date that is not a date, a UID with a leading zero
// in a component, a PN with four component groups.
//
// DS and IS are not handled here: they have range rules on top of the spelling
// rules, and reportInvalidNumberString already applies both.
//
// Nothing about the output changes on a nil return, or with no hook set, which
// is what every existing caller gets: a caller re-writing a file it did not
// create must not be forced to repair values it never chose, and godicom's
// promise has always been that a round trip preserves what was read. Returning
// the diagnostic turns it into a failure instead. pydicom spells the same
// three-way choice IGNORE / WARN / RAISE in
// config.settings.writing_validation_mode.
//
// Validation runs on the Go value, not on the encoded bytes: a LO in a
// GB18030-declared dataset would otherwise be measured in the wrong units, and
// counting its characters after encoding is not possible without decoding it
// back with a character set this function is not given.
func reportInvalidStringValue(elem *Element, st *writeState) error {
	if st == nil || elem.Value == nil {
		return nil
	}
	if st.valueValidation == ValidationIgnore {
		return nil
	}
	if !hasValueValidator(elem.VR) {
		return nil
	}

	parts, ok := stringValueParts(elem)
	if !ok {
		return reportUnstringableValue(elem, st)
	}
	for _, part := range parts {
		if err := ValidateValue(elem.VR, part); err != nil {
			var verr *ValueValidationError
			if !errors.As(err, &verr) {
				return err
			}
			d := Diagnostic{
				Kind: DiagnosticInvalidValue,
				Tag:  elem.Tag,
				VR:   elem.VR,
				Err:  verr,
			}
			if st.valueValidation == ValidationRaise {
				return d
			}
			if err := st.report(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// reportUnstringableValue reports a value whose Go type this package has no
// string rendering for, but which an encoder nevertheless accepted. Today that
// is only a caller's own fmt.Stringer, since encodeStringWithCharsets and
// encodePNWithCharsets refuse everything else.
//
// Before this, such a value was encoded and then skipped by the validator,
// silently: stringValueParts could not split it into values, so it was left
// alone. Being unable to check a value is a reason to say so, not a reason to
// say nothing -- the caller is the only one who can decide whether that Stringer
// produces DICOM text.
func reportUnstringableValue(elem *Element, st *writeState) error {
	d := Diagnostic{
		Kind: DiagnosticInvalidValue,
		Tag:  elem.Tag,
		VR:   elem.VR,
		Err:  fmt.Errorf("%T has no string form this package can validate", elem.Value),
	}
	if st.valueValidation == ValidationRaise {
		return d
	}
	return st.report(d)
}

// stringValueParts flattens elem.Value into the individual values PS3.5 lets a
// string VR hold, so each can be measured and pattern-checked on its own. A
// multi-valued element is one element holding several values, and it is the
// values the standard bounds -- a three-valued LO of 60 characters each is
// legal, a single 65-character one is not.
//
// The ok return is false when the value is stored as raw bytes: those carry no
// claim about which VR semantic they follow, and guessing would produce
// diagnostics about a value godicom never interpreted. It is also false for a
// value whose Go type has no text form at all, which is what
// reportUnstringableValue reports.
func stringValueParts(elem *Element) ([]string, bool) {
	if mv, ok := elem.Value.(multiValue); ok {
		return stringsOf(mv)
	}
	switch v := elem.Value.(type) {
	case string:
		if valueAllowsBackslash(elem.VR) {
			return []string{v}, true
		}
		return strings.Split(v, "\\"), true
	case []string:
		return v, true
	case []DA:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	case []TM:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	case []DT:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	}
	if part, ok := textPart(elem.Value); ok {
		return []string{part}, true
	}
	return nil, false
}

// textPart returns the text of one value, as the validator measures and
// pattern-checks it. The bool is false for a value with no text form this
// package knows: a number (a US element is not validated as text), a caller's
// own Stringer -- whose text this package cannot vouch for, which is what
// reportUnstringableValue says -- a struct, or a pointer to something else.
func textPart(val any) (string, bool) {
	switch v := val.(type) {
	case string:
		return v, true
	case UID:
		return string(v), true
	case PersonName:
		return v.String(), true
	case DA:
		return v.String(), true
	case TM:
		return v.String(), true
	case DT:
		return v.String(), true
	case DS:
		return v.String(), true
	case IS:
		return v.String(), true
	}
	return "", false
}

// stringsOf returns every value of mv as text, and false for an item whose text
// this package cannot vouch for (see textPart).
//
// It is the multi-value half of stringValueParts, and the character-set reader
// uses it too: both ask "what do these values say", and both need the same
// answer for a PersonName, a UID or a plain string.
func stringsOf(mv multiValue) ([]string, bool) {
	out := make([]string, mv.Len())
	for i := range out {
		part, ok := textPart(mv.item(i))
		if !ok {
			return nil, false
		}
		out[i] = part
	}
	return out, true
}

// dateTimeParts collects the spelled forms of a multi-valued DA, TM or DT slice.
func dateTimeParts(n int, at func(int) string) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = at(i)
	}
	return out
}

// encodePNWithCharsets renders a Person Name value. Like
// encodeStringWithCharsets it refuses an unrenderable Go type rather than
// formatting it: a PN element holding an int used to reach the file as "42",
// which reads back as a patient name nobody wrote.
func encodePNWithCharsets(elem *Element, charsets []string) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	useCharsets := needsCharsetEncode(charsets)
	// Same rule as the other text VRs: one MultiValue[T], walked through the
	// interface, so MultiValue[string] encodes like MultiValue[PersonName].
	if mv, ok := elem.Value.(multiValue); ok {
		return joinValues(mv.Len(), func(i int) ([]byte, error) {
			part, err := pnPart(elem, mv.item(i), useCharsets, charsets)
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			return part, nil
		})
	}
	return pnPart(elem, elem.Value, useCharsets, charsets)
}

// pnPart renders one Person Name value.
func pnPart(elem *Element, val any, useCharsets bool, charsets []string) ([]byte, error) {
	switch v := val.(type) {
	case PersonName:
		if useCharsets {
			return EncodePersonNameWithCharsets(v, charsets), nil
		}
		return []byte(v.String()), nil
	case string:
		if useCharsets {
			return EncodeBytesWithCharsets(v, charsets), nil
		}
		return []byte(v), nil
	case []byte:
		// Already-encoded PN bytes (mirrors pydicom write_PN raw path).
		return v, nil
	}
	return nil, unencodableValue(elem, val)
}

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

// Ensure binary is used
var _ = binary.BigEndian
var _ = io.Discard
