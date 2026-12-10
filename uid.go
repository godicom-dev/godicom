package godicom

import "github.com/godicom-dev/godicom/uid"

// UID represents a DICOM Unique Identifier.
type UID = uid.UID

// Transfer syntax and SOP Class UIDs re-exported from the uid package, named
// the way the common codecs and storage classes are in PS3.6.
const (
	ImplicitVRLittleEndian         UID = uid.ImplicitVRLittleEndian
	ExplicitVRLittleEndian         UID = uid.ExplicitVRLittleEndian
	DeflatedExplicitVRLittleEndian UID = uid.DeflatedExplicitVRLittleEndian
	ExplicitVRBigEndian            UID = uid.ExplicitVRBigEndian
	JPEGBaseline                   UID = uid.JPEGBaseline
	JPEGExtended                   UID = uid.JPEGExtended
	JPEGLossless                   UID = uid.JPEGLossless
	JPEGLosslessSV1                UID = uid.JPEGLosslessSV1
	JPEGLSLossless                 UID = uid.JPEGLSLossless
	JPEGLSLossy                    UID = uid.JPEGLSLossy
	JPEG2000Lossless               UID = uid.JPEG2000Lossless
	JPEG2000                       UID = uid.JPEG2000
	RLELossless                    UID = uid.RLELossless
	NativePixels                   UID = uid.NativePixels
	VerificationSOPClass           UID = uid.VerificationSOPClass
	CTImageStorage                 UID = uid.CTImageStorage
	PYDICOMImplementationUID       UID = uid.PYDICOMImplementationUID
	GodicomImplementationUID       UID = uid.GodicomImplementationUID
)

// UIDInfo holds metadata about a UID, as returned by [uid.Lookup].
type UIDInfo = uid.Info

// TransferSyntaxInfo is what a private transfer syntax means to the reader and
// the writer; see [uid.RegisterTransferSyntax].
type TransferSyntaxInfo = uid.TransferSyntaxInfo

// RegisterTransferSyntax teaches the UID dictionary a private transfer syntax
// at run time, for a UID PS3.6 does not know.
//
// Registration is process-global and intended to happen once, before any read
// or write that uses the syntax. Only the encoding facts are recorded: a
// compressed private syntax still has no pixel codec, so its pixel data cannot
// be decoded. A UID that is already in the dictionary is refused.
func RegisterTransferSyntax(u UID, info TransferSyntaxInfo) error {
	return uid.RegisterTransferSyntax(u, info)
}

// LookupUID returns the UID for a dictionary keyword.
func LookupUID(keyword string) (UID, bool) {
	return uid.LookupKeyword(keyword)
}

// ValidateUID checks if the UID string conforms to DICOM rules.
func ValidateUID(s string) error {
	return uid.Validate(s)
}
