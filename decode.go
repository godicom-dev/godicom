package godicom

import (
	"context"
	"fmt"

	"github.com/godicom-dev/godicom/uid"
)

// DecodeDataset decodes a DICOM dataset (no preamble / File Meta) using
// transfer syntax ts. Suitable for DIMSE Identifiers and C-STORE datasets.
//
// A value whose declared length runs past data is dropped along with the rest
// of the dataset, and the call still succeeds. Use DecodeDatasetStrict for
// bytes that came from a peer, where a short value has to be a failed decode.
func DecodeDataset(data []byte, ts UID) (*Dataset, error) {
	return DecodeDatasetContext(context.Background(), data, ts)
}

// DecodeDatasetStrict is DecodeDataset with truncation as an error. A value or
// element header that claims more bytes than data holds fails the decode with
// the Diagnostic (DiagnosticTruncatedValue or DiagnosticTruncatedHeader),
// which errors.As can inspect for the tag, offset and lengths. The dataset
// returned alongside such an error is nil.
func DecodeDatasetStrict(data []byte, ts UID) (*Dataset, error) {
	return DecodeDatasetContextStrict(context.Background(), data, ts)
}

// DecodeDatasetContext is like DecodeDataset but uses ctx for logging.
func DecodeDatasetContext(ctx context.Context, data []byte, ts UID) (*Dataset, error) {
	return decodeDatasetContext(ctx, data, ts, nil)
}

// DecodeDatasetContextStrict is DecodeDatasetContext with truncation as an
// error, as DecodeDatasetStrict is for DecodeDataset.
func DecodeDatasetContextStrict(ctx context.Context, data []byte, ts UID) (*Dataset, error) {
	return decodeDatasetContext(ctx, data, ts, rejectTruncation)
}

func decodeDatasetContext(ctx context.Context, data []byte, ts UID, onDiag func(Diagnostic) error) (*Dataset, error) {
	info, known := uid.Lookup(ts)
	if !known || !info.IsTransferSyntax {
		return nil, fmt.Errorf(
			"godicom: Transfer Syntax UID %q is not a known transfer syntax; use DecodeDatasetEncoding",
			ts,
		)
	}
	logDebug(loggerContext(ctx, nil, ComponentReader), "decode dataset",
		AttrTransferSyntax, string(ts),
		AttrLen, len(data),
	)
	payload := data
	if ts.IsDeflated() {
		inflated, err := inflateRaw(data)
		if err != nil {
			return nil, fmt.Errorf("godicom: error inflating dataset: %w", err)
		}
		payload = inflated
	}
	return decodeDatasetEncodingContext(ctx, payload, info.IsImplicitVR, info.IsLittleEndian, onDiag)
}

// DecodeDatasetEncoding decodes a DICOM dataset with explicit VR/endian flags.
// Like DecodeDataset, a truncated value is dropped and the decode succeeds;
// DecodeDatasetEncodingStrict rejects it instead.
func DecodeDatasetEncoding(data []byte, isImplicitVR, isLittleEndian bool) (*Dataset, error) {
	return DecodeDatasetEncodingContext(context.Background(), data, isImplicitVR, isLittleEndian)
}

// DecodeDatasetEncodingStrict is DecodeDatasetEncoding with truncation as an
// error; see DecodeDatasetStrict.
func DecodeDatasetEncodingStrict(data []byte, isImplicitVR, isLittleEndian bool) (*Dataset, error) {
	return DecodeDatasetEncodingContextStrict(context.Background(), data, isImplicitVR, isLittleEndian)
}

// DecodeDatasetEncodingContext is like DecodeDatasetEncoding but uses ctx for
// logging.
func DecodeDatasetEncodingContext(ctx context.Context, data []byte, isImplicitVR, isLittleEndian bool) (*Dataset, error) {
	return decodeDatasetEncodingContext(ctx, data, isImplicitVR, isLittleEndian, nil)
}

// DecodeDatasetEncodingContextStrict is DecodeDatasetEncodingContext with
// truncation as an error; see DecodeDatasetStrict.
func DecodeDatasetEncodingContextStrict(ctx context.Context, data []byte, isImplicitVR, isLittleEndian bool) (*Dataset, error) {
	return decodeDatasetEncodingContext(ctx, data, isImplicitVR, isLittleEndian, rejectTruncation)
}

func decodeDatasetEncodingContext(ctx context.Context, data []byte, isImplicitVR, isLittleEndian bool, onDiag func(Diagnostic) error) (*Dataset, error) {
	if isImplicitVR && !isLittleEndian {
		return nil, fmt.Errorf("godicom: implicit VR and big endian is not a valid encoding combination")
	}
	ctx = loggerContext(ctx, nil, ComponentReader)
	if len(data) == 0 {
		ds := NewDataset()
		ds.SetOriginalEncoding(isImplicitVR, isLittleEndian, nil)
		return ds, nil
	}
	ds := NewDataset()
	// No dictionary: these entry points take no ReadOptions, so they resolve
	// against PS3.6. A caller with a vendor's private dictionary to apply reads
	// through ReadBytes with Force set, which takes one; giving these functions
	// an options parameter is a wider change than the dictionary alone
	// justifies. The Strict variants change only how truncation is reported.
	rc := &readContext{data: data, ctx: ctx, onDiag: onDiag}
	enc := EncodingInfo{IsImplicitVR: isImplicitVR, IsLittleEndian: isLittleEndian}
	_, err := readDatasetElements(data, 0, int64(len(data)), ds, codecContext{EncodingInfo: enc}, nil, rc)
	if err != nil {
		return nil, fmt.Errorf("godicom: error decoding dataset: %w", err)
	}
	// The tolerant entry points have no hook, so this only emits the summary
	// log line; without it a caller logging the first eight bad elements of a
	// dataset would never learn there were more. The Strict variants receive
	// the same summary through rejectTruncation, which leaves it alone.
	_ = rc.flushInvalidCharacterData()
	ds.originalEnc = enc
	propagateEncoding(ds, ds.originalEnc)
	captureOriginalCharsets(ds)
	return ds, nil
}

// rejectTruncation turns the two diagnostics a short dataset raises into an
// error and leaves every other diagnostic as information. It is the hook the
// Strict entry points install, so a value that was cut short is never silently
// collected into a dataset that looks complete to its caller.
func rejectTruncation(d Diagnostic) error {
	switch d.Kind {
	case DiagnosticTruncatedHeader, DiagnosticTruncatedValue:
		return d
	}
	return nil
}
