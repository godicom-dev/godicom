package godicom

import (
	"github.com/godicom-dev/godicom/tag"
)

// Tag represents a DICOM element (group, element) tag as a 32-bit integer.
type Tag = tag.Tag

const (
	ItemTag              Tag = tag.Item
	ItemDelimiterTag     Tag = tag.ItemDelimiter
	SequenceDelimiterTag Tag = tag.SequenceDelimiter
	TagPixelRep          Tag = tag.PixelRepresentation
	TagCharset           Tag = tag.SpecificCharacterSet
)

// tagPixelData is what StopBeforePixels stops before. Unexported because
// tag.PixelData already names it for callers; this spelling only exists so the
// read path does not repeat the literal at each decision.
const tagPixelData Tag = tag.PixelData

// NewTag creates a tag from group and element numbers.
func NewTag(group, element int) Tag {
	return tag.New(group, element)
}

// MustTag returns the tag for a keyword ("PatientName"), a hex string
// ("00100010"), or a tuple string ("(0010,0010)"), and panics when the string
// names no tag.
//
// It is tag.MustParse under the name this package has used since the port. The
// name stays because "tag" is the obvious variable name for a tag inside this
// package -- every accessor here takes a parameter called tag, and datasets are
// walked with `for _, tag := range ...` -- so the qualified form is unavailable
// at exactly the places a literal is written most often. Outside the package,
// prefer tag.MustParse and tag.FromKeyword.
//
// A numeric tag is a Tag constant: Tag(0x00280103), not a call. That form is a
// compile-time constant, so it works in const blocks and switch cases and
// cannot fail at run time. This function used to accept integers as well, and
// turned a type it did not recognise into group 0 without an error.
func MustTag(s string) Tag {
	return tag.MustParse(s)
}
