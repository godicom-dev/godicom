package godicom

import (
	"testing"
)

func TestTagConstruction(t *testing.T) {
	// One spelling in one type: a string. A numeric tag is a Tag constant or a
	// NewTag call, so there is nothing to parse and nothing that can fail while
	// the program runs. The dynamic forms this table used to hold -- int, pair
	// of ints, an existing Tag -- are compile-time expressions now.
	want := Tag(0x00100010)
	tests := []struct {
		name string
		got  Tag
	}{
		{"constant", Tag(0x00100010)},
		{"group and element", NewTag(0x0010, 0x0010)},
		{"keyword", MustTag("PatientName")},
		{"hex string", MustTag("00100010")},
		{"tuple string", MustTag("(0010,0010)")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != want {
				t.Errorf("got %s, want %s", tt.got, want)
			}
		})
	}
}

func TestTagProperties(t *testing.T) {
	tag := Tag(0x00100010)
	if tag.Group() != 0x0010 {
		t.Errorf("Group() = %04X, want 0010", tag.Group())
	}
	if tag.Element() != 0x0010 {
		t.Errorf("Element() = %04X, want 0010", tag.Element())
	}
	if tag.IsPrivate() {
		t.Error("IsPrivate() = true, want false")
	}
	if tag.String() != "(0010,0010)" {
		t.Errorf("String() = %s, want (0010,0010)", tag.String())
	}
}

func TestTagPrivate(t *testing.T) {
	tag := Tag(0x00090010)
	if !tag.IsPrivate() {
		t.Error("IsPrivate() = false, want true")
	}
	if !tag.IsPrivateCreator() {
		t.Error("IsPrivateCreator() = false, want true")
	}
}

func TestTagComparison(t *testing.T) {
	a := Tag(0x00100010)
	b := Tag(0x00100020)
	if a >= b {
		t.Error("a should be < b")
	}
	if b <= a {
		t.Error("b should be > a")
	}
	aCopy := a
	if a != aCopy {
		t.Error("a should equal itself")
	}
}

func TestTagSpecialTags(t *testing.T) {
	if ItemTag != 0xFFFEE000 {
		t.Error("ItemTag wrong")
	}
	if ItemDelimiterTag != 0xFFFEE00D {
		t.Error("ItemDelimiterTag wrong")
	}
	if SequenceDelimiterTag != 0xFFFEE0DD {
		t.Error("SequenceDelimiterTag wrong")
	}
}

func TestTagPrivateCreator(t *testing.T) {
	tag := Tag(0x00090020)
	pc := tag.PrivateCreator()
	if pc != Tag(0x00090000) {
		t.Errorf("PrivateCreator() = %v, want (0009,0000)", pc)
	}
}

func TestTagJSONKey(t *testing.T) {
	tag := Tag(0x00100010)
	if tag.JSONKey() != "00100010" {
		t.Errorf("JSONKey() = %s, want 00100010", tag.JSONKey())
	}
}

// A tag is an unsigned 32-bit value, so the hex string form has to reach past
// 0x7FFFFFFF. Parsing it as signed silently lost every group from 8000 up --
// including the three tags the encapsulation and sequence machinery is built
// from, which are also the ones a JSONKey round-trip is most likely to hit.
//
// pydicom accepts all of these (tag.py uses int(arg, 16), which has no width),
// so a Go port that rejects them is a parity break, not a stricter reading.
// Nine hex digits is not a tag, and widening the parse must not start accepting
// one by truncating it.
