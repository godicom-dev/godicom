package godicom

import (
	"encoding"
	"testing"

	"github.com/godicom-dev/godicom/tag"
)

// Ported from pydicom tests/test_tag.py::TestBaseTag. The comparison-operator
// cases (test_le_same_class, test_gt_tuple, ...) are Python operator-overloading
// tests: a Go Tag is a uint32 and uses native ==, so they have no counterpart.

func TestTagParseAcceptsEveryDocumentedForm(t *testing.T) {
	// pydicom: tests/test_tag.py::TestTag::test_constructor_str and friends --
	// every string spelling a caller may hold reaches the same tag.
	tests := []struct {
		name string
		in   string
		want Tag
	}{
		{"hex_string", "00100010", Tag(0x00100010)},
		{"tuple_string", "(0010,0010)", Tag(0x00100010)},
		{"keyword", "PatientName", Tag(0x00100010)},
		{"delimiter_hex_string", "FFFEE000", ItemTag},
		{"delimiter_tuple_string", "(FFFE,E000)", ItemTag},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tag.Parse(tt.in)
			if err != nil {
				t.Fatalf("tag.Parse(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("tag.Parse(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestTagParseRejectsUnknownKeyword(t *testing.T) {
	// pydicom: TestTag::test_constructor_str_invalid
	if _, err := tag.Parse("NotAKeyword"); err == nil {
		t.Fatal("tag.Parse(NotAKeyword) = nil error, want an error")
	}
	// A non-string argument is not a value this API can receive any more: the
	// dynamic parser that accepted one and reported group 0 is gone.
	if _, err := tag.Parse(""); err == nil {
		t.Fatal(`tag.Parse("") = nil error, want an error`)
	}
}

// A tag is an unsigned 32-bit value, so the hex string form has to reach past
// 0x7FFFFFFF. Parsing it as signed silently lost every group from 8000 up --
// including the three tags the encapsulation and sequence machinery is built
// from.
//
// pydicom accepts all of these (tag.py uses int(arg, 16), which has no width),
// so a port that rejected them would be a parity break, not a stricter reading.
func TestTagParseAcceptsHexStringsAboveInt32(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want Tag
	}{
		{"7FE00010", Tag(0x7FE00010)},
		{"80000000", Tag(0x80000000)},
		{"FFFEE000", ItemTag},
		{"FFFEE00D", ItemDelimiterTag},
		{"FFFEE0DD", SequenceDelimiterTag},
		{"FFFFFFFF", Tag(0xFFFFFFFF)},
	} {
		t.Run(tt.in, func(t *testing.T) {
			got, err := tag.Parse(tt.in)
			if err != nil {
				t.Fatalf("tag.Parse(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("tag.Parse(%q) = %08X, want %08X", tt.in, uint32(got), uint32(tt.want))
			}
			// JSONKey is the inverse, so the pair has to round-trip.
			if key := got.JSONKey(); key != tt.in {
				t.Errorf("tag.Parse(%q).JSONKey() = %q", tt.in, key)
			}
		})
	}
}

// Nine hex digits is not a tag, and widening the parse must not start accepting
// one by truncating it.
func TestTagParseRejectsAnOverlongHexString(t *testing.T) {
	if got, err := tag.Parse("1FFFEE000"); err == nil {
		t.Errorf("tag.Parse(%q) = %08X, want an error", "1FFFEE000", uint32(got))
	}
}

func TestTagGroupAndElement(t *testing.T) {
	// pydicom: TestBaseTag::test_group, test_element
	tests := []struct {
		name        string
		tag         Tag
		wantGroup   int
		wantElement int
	}{
		{"patient_name", Tag(0x00100010), 0x0010, 0x0010},
		{"pixel_data", Tag(0x7FE00010), 0x7FE0, 0x0010},
		{"high_group", Tag(0x00090001), 0x0009, 0x0001},
		{"group_length", Tag(0x00100000), 0x0010, 0x0000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tag.Group(); got != tt.wantGroup {
				t.Fatalf("Group() = %04X, want %04X", got, tt.wantGroup)
			}
			if got := tt.tag.Element(); got != tt.wantElement {
				t.Fatalf("Element() = %04X, want %04X", got, tt.wantElement)
			}
		})
	}
}

func TestTagIsPrivate(t *testing.T) {
	// pydicom: TestBaseTag::test_private
	tests := []struct {
		name string
		tag  Tag
		want bool
	}{
		{"even_group_is_public", Tag(0x00100010), false},
		{"odd_group_is_private", Tag(0x00090001), true},
		{"odd_file_meta_group_is_public", Tag(0x00020010), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tag.IsPrivate(); got != tt.want {
				t.Fatalf("IsPrivate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTagPrivateCreatorMapping(t *testing.T) {
	// pydicom: TestBaseTag::test_is_private_creator, test_private_creator
	tests := []struct {
		name        string
		tag         Tag
		wantCreator Tag
		wantIsCreat bool
	}{
		{"creator_element_range", Tag(0x00090010), Tag(0x00090000), true},
		{"data_element_maps_to_creator", Tag(0x00091001), Tag(0x00090010), false},
		{"creator_itself", Tag(0x000900AB), Tag(0x00090000), true},
		{"public_tag_creator_is_not_flagged", Tag(0x00100010), Tag(0x00100000), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tag.PrivateCreator(); got != tt.wantCreator {
				t.Fatalf("PrivateCreator() = %s, want %s", got, tt.wantCreator)
			}
			if got := tt.tag.IsPrivateCreator(); got != tt.wantIsCreat {
				t.Fatalf("IsPrivateCreator() = %v, want %v", got, tt.wantIsCreat)
			}
		})
	}
}

func TestTagStringAndJSONKey(t *testing.T) {
	// pydicom: TestBaseTag::test_str, test_json_key
	tests := []struct {
		name    string
		tag     Tag
		wantStr string
		wantKey string
	}{
		{"patient_name", Tag(0x00100010), "(0010,0010)", "00100010"},
		{"pixel_data", Tag(0x7FE00010), "(7FE0,0010)", "7FE00010"},
		{"item", ItemTag, "(FFFE,E000)", "FFFEE000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tag.String(); got != tt.wantStr {
				t.Fatalf("String() = %q, want %q", got, tt.wantStr)
			}
			if got := tt.tag.JSONKey(); got != tt.wantKey {
				t.Fatalf("JSONKey() = %q, want %q", got, tt.wantKey)
			}
		})
	}
}

func TestTagMarshalText(t *testing.T) {
	// pydicom: TestBaseTag::test_str via JSON serialisation of a tag
	var m encoding.TextMarshaler = Tag(0x00100010)
	got, err := m.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText() error = %v", err)
	}
	if string(got) != "(0010,0010)" {
		t.Fatalf("MarshalText() = %q, want (0010,0010)", got)
	}
}

func TestTagOrdering(t *testing.T) {
	// pydicom: TestBaseTag::test_lt_same_class, test_le_same_class,
	// test_gt_same_class, test_ge_same_class (native Go comparisons)
	small := Tag(0x00100010)
	large := Tag(0x00100020)
	if !(small < large) {
		t.Fatal("small < large should hold")
	}
	if !(large > small) {
		t.Fatal("large > small should hold")
	}
	// Reflexive, reached by two routes rather than one: comparing a value with
	// itself is a constant expression in Go and asserts nothing.
	parsed, err := tag.Parse("00100010")
	if err != nil {
		t.Fatalf("Parse(00100010) error = %v", err)
	}
	if !(small <= parsed) || !(small >= parsed) || small != parsed {
		t.Fatal("the same tag parsed twice should compare equal both ways")
	}
}

func TestTagDelimiterConstants(t *testing.T) {
	// pydicom: module-level ITEM_TAG / ITEM_DELIMITER_TAG / SEQUENCE_DELIMITER_TAG
	if ItemTag != 0xFFFEE000 {
		t.Fatalf("ItemTag = %s, want (FFFE,E000)", ItemTag)
	}
	if ItemDelimiterTag != 0xFFFEE00D {
		t.Fatalf("ItemDelimiterTag = %s, want (FFFE,E00D)", ItemDelimiterTag)
	}
	if SequenceDelimiterTag != 0xFFFEE0DD {
		t.Fatalf("SequenceDelimiterTag = %s, want (FFFE,E0DD)", SequenceDelimiterTag)
	}
}
