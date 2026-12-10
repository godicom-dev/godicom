package godicom

// VR represents a DICOM Value Representation.
type VR string

// The value representations defined in PS3.5 Section 6.2. The last block holds
// the ambiguous VRs, spelled as "US or SS" and friends, which implicit VR data
// needs until its bytes settle the question.
const (
	VRAE VR = "AE"
	VRAS VR = "AS"
	VRAT VR = "AT"
	VRCS VR = "CS"
	VRDA VR = "DA"
	VRDS VR = "DS"
	VRDT VR = "DT"
	VRFD VR = "FD"
	VRFL VR = "FL"
	VRIS VR = "IS"
	VRLO VR = "LO"
	VRLT VR = "LT"
	VROB VR = "OB"
	VROD VR = "OD"
	VROF VR = "OF"
	VROL VR = "OL"
	VROW VR = "OW"
	VROV VR = "OV"
	VRPN VR = "PN"
	VRSH VR = "SH"
	VRSL VR = "SL"
	VRSQ VR = "SQ"
	VRSS VR = "SS"
	VRST VR = "ST"
	VRSV VR = "SV"
	VRTM VR = "TM"
	VRUC VR = "UC"
	VRUI VR = "UI"
	VRUL VR = "UL"
	VRUN VR = "UN"
	VRUR VR = "UR"
	VRUS VR = "US"
	VRUT VR = "UT"
	VRUV VR = "UV"

	// Ambiguous VRs from DICOM PS3.6 Tables 6-1, 7-1 and 8-1
	VRUsSS   VR = "US or SS"
	VRObOw   VR = "OB or OW"
	VRUsOw   VR = "US or OW"
	VRUsSsOw VR = "US or SS or OW"
)

// vrClass describes what a VR is, as a bit set. A VR can be more than one
// thing -- DS is a float and a text VR -- so a single bit per question is not
// enough, and the alternative of one map per question gave ten package-level
// maps that any caller could write to.
//
// The set is also where the explicit-VR length rule lives: PS3.5 Table 7.1-1
// gives some VRs a 2-byte length field, and it cuts across everything else
// (AT is an int with a short length, SV an int with a long one).
type vrClass uint8

const (
	vrBinary vrClass = 1 << iota
	vrInt
	vrFloat
	vrTextDefaultCharset
	vrTextSpecificCharset
	vrSequence
	vrShortLength
	vrAmbiguous
)

// vrString is the union that IsStringVR reports.
const vrString = vrTextDefaultCharset | vrTextSpecificCharset

// classifyVR returns the classes of vr, or 0 for a VR this package does not
// know. It is a single switch rather than a table so there is one place to
// change when a VR is added, and so a lookup costs no hashing: the previous
// ten map[VR]bool were hit once per element per side of a read or write.
func classifyVR(vr VR) vrClass {
	switch vr {
	case VRAE, VRAS, VRCS, VRDA, VRDT, VRTM, VRUI:
		return vrTextDefaultCharset | vrShortLength
	case VRIS:
		return vrTextDefaultCharset | vrInt | vrShortLength
	case VRDS:
		return vrTextDefaultCharset | vrFloat | vrShortLength
	case VRUR:
		return vrTextDefaultCharset
	case VRLO, VRLT, VRPN, VRSH, VRST:
		return vrTextSpecificCharset | vrShortLength
	case VRUC, VRUT:
		return vrTextSpecificCharset
	case VROB, VROD, VROF, VROL, VROV, VROW, VRUN:
		return vrBinary
	case VRAT, VRSL, VRSS, VRUL, VRUS:
		return vrInt | vrShortLength
	case VRSV, VRUV:
		return vrInt
	case VRFD, VRFL:
		return vrFloat | vrShortLength
	case VRSQ:
		return vrSequence
	case VRUsSS, VRObOw, VRUsOw, VRUsSsOw:
		return vrAmbiguous
	default:
		return 0
	}
}

// standardVRs lists every standard VR, in the order of the constants above.
// Iteration goes through StandardVRs, which copies it: a caller that sorted
// the package's own slice in place would otherwise reorder every later caller.
var standardVRs = [...]VR{
	VRAE, VRAS, VRAT, VRCS, VRDA, VRDS, VRDT, VRFD,
	VRFL, VRIS, VRLO, VRLT, VROB, VROD, VROF, VROL,
	VROW, VROV, VRPN, VRSH, VRSL, VRSQ, VRSS, VRST,
	VRSV, VRTM, VRUC, VRUI, VRUL, VRUN, VRUR, VRUS,
	VRUT, VRUV,
}

// StandardVRs returns every standard VR, in a fresh slice.
func StandardVRs() []VR {
	out := make([]VR, len(standardVRs))
	copy(out, standardVRs[:])
	return out
}

// IsStandardVR reports whether vr is a standard VR -- one of the 34 in PS3.6
// Table 6-1. The four ambiguous VRs of Tables 6-1, 7-1 and 8-1 are not
// standard: they describe a choice the dataset has yet to make.
func IsStandardVR(vr VR) bool {
	c := classifyVR(vr)
	return c != 0 && c&vrAmbiguous == 0
}

// IsBinaryVR returns true if the VR is a binary (bytes-like) VR.
func IsBinaryVR(vr VR) bool { return classifyVR(vr)&vrBinary != 0 }

// IsStringVR returns true if the VR is a string-like VR.
func IsStringVR(vr VR) bool { return classifyVR(vr)&vrString != 0 }

// IsIntVR returns true if the VR is an integer VR.
func IsIntVR(vr VR) bool { return classifyVR(vr)&vrInt != 0 }

// IsFloatVR returns true if the VR is a floating-point VR.
func IsFloatVR(vr VR) bool { return classifyVR(vr)&vrFloat != 0 }

// IsAmbiguousVR reports whether vr is an ambiguous VR from the DICOM dictionary.
func IsAmbiguousVR(vr VR) bool { return classifyVR(vr)&vrAmbiguous != 0 }

// usesExplicitVR16Length reports whether an Explicit VR element of this VR
// carries a 2-byte length field (PS3.5 Table 7.1-1). Every other standard VR
// carries a 4-byte one, with two reserved bytes in between.
func usesExplicitVR16Length(vr VR) bool { return classifyVR(vr)&vrShortLength != 0 }

// usesExplicitVR32Length reports whether an Explicit VR element of this VR
// carries a 4-byte length field.
func usesExplicitVR32Length(vr VR) bool {
	c := classifyVR(vr)
	return c != 0 && c&vrAmbiguous == 0 && c&vrShortLength == 0
}
