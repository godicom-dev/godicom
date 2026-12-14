package godicom

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/godicom-dev/godicom/uid"
)

// TestDefinedLengthEmptySequenceHasNoDelimiter guards the empty-sequence
// encoding: the writer used to emit a sequence delimiter after a defined
// length of 0, which is a stray element. pydicom rejected it as tag
// (FFFE,E0DD) with an unknown VR.
func TestDefinedLengthEmptySequenceHasNoDelimiter(t *testing.T) {
	t.Parallel()

	ds := NewDataset()
	ds.Set(NewElement(MustTag("00081115"), VRSQ, NewSequence(nil)))

	b, err := ds.Encode(uid.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	// tag (4) + "SQ" (2) + reserved (2) + length (4)
	if len(b) != 12 {
		t.Fatalf("encoded %d bytes, want 12: % x", len(b), b)
	}
	if bytes.Contains(b, []byte{0xfe, 0xff, 0xdd, 0xe0}) {
		t.Fatalf("defined-length empty sequence wrote a sequence delimiter: % x", b)
	}
	if got, want := b[8:12], []byte{0, 0, 0, 0}; !bytes.Equal(got, want) {
		t.Errorf("length field % x, want % x", got, want)
	}
}

// TestUndefinedLengthEmptySequenceHasDelimiter is the other half: a sequence
// that says undefined length must be closed by a delimiter, so the same empty
// sequence encoded that way keeps one.
func TestUndefinedLengthEmptySequenceHasDelimiter(t *testing.T) {
	t.Parallel()

	ds := NewDataset()
	elem := NewElement(MustTag("00081115"), VRSQ, NewSequence(nil))
	elem.IsUndefinedLength = true
	ds.Set(elem)

	b, err := ds.Encode(uid.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := b[8:12], []byte{0xff, 0xff, 0xff, 0xff}; !bytes.Equal(got, want) {
		t.Errorf("length field % x, want % x", got, want)
	}
	if !bytes.Contains(b, []byte{0xfe, 0xff, 0xdd, 0xe0, 0, 0, 0, 0}) {
		t.Errorf("undefined-length empty sequence has no delimiter: % x", b)
	}
}

// TestTextVRRawBytesRoundTrip guards the other writer fix: a text VR whose
// value the reader could not parse keeps the bytes as []byte, and those bytes
// must be writable in every native syntax. The fixture behind it is badVR.dcm,
// whose IS value is "1A".
func TestTextVRRawBytesRoundTrip(t *testing.T) {
	t.Parallel()

	ds := NewDataset()
	ds.Set(NewElement(MustTag("00280008"), VRIS, []byte("1A")))

	for _, ts := range []uid.UID{
		uid.ImplicitVRLittleEndian,
		uid.ExplicitVRLittleEndian,
		uid.ExplicitVRBigEndian,
		uid.DeflatedExplicitVRLittleEndian,
	} {
		b, err := ds.Encode(ts)
		if err != nil {
			t.Fatalf("%s: encode: %v", ts, err)
		}
		rt, err := DecodeDataset(b, ts)
		if err != nil {
			t.Fatalf("%s: decode: %v", ts, err)
		}
		e, ok := rt.Get(MustTag("00280008"))
		if !ok {
			t.Fatalf("%s: element missing after round trip", ts)
		}
		switch v := e.Value.(type) {
		case []byte:
			if string(v) != "1A" {
				t.Errorf("%s: value %q, want %q", ts, string(v), "1A")
			}
		case string:
			if v != "1A" {
				t.Errorf("%s: value %q, want %q", ts, v, "1A")
			}
		default:
			t.Errorf("%s: value %s, want the raw bytes", ts, fmt.Sprint(e.Value))
		}
	}
}
