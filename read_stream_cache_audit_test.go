package godicom

import (
	"bytes"
	"io"
	"os"
	"testing"
)

type plainRA struct{ b []byte }

func (p plainRA) ReadAt(dst []byte, off int64) (int, error) {
	if off >= int64(len(p.b)) {
		return 0, io.EOF
	}
	n := copy(dst, p.b[off:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}

// Every (pos, n) around a block boundary must return the same bytes the
// uncached path returns, for both the small-value cache path and the
// large-value direct path.
func TestAtViewCacheMatchesDirectReadEveryBoundary(t *testing.T) {
	const block = atViewCacheBlockSize
	size := 3*block + 37
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*7 + i/13)
	}
	src := plainRA{b: data}

	positions := []int64{}
	for _, base := range []int64{0, block - 16, block, 2*block - 16, 2 * block, 3 * block} {
		for d := int64(-4); d <= 16; d++ {
			p := base + d
			if p >= 0 && p <= int64(size) {
				positions = append(positions, p)
			}
		}
	}

	for _, pos := range positions {
		for _, n := range []int64{1, 2, 4, 6, 8, 11, 12, 13, 100, 127, 128, 129, 130, 300} {
			view := atView{ra: src, size: int64(size), cache: newAtViewCache(nil, int64(size))}
			got, err := view.bytes(pos, n)
			want := make([]byte, n)
			_, wantErr := io.ReadFull(io.NewSectionReader(src, pos, n), want)
			if (err != nil) != (wantErr != nil) {
				t.Fatalf("pos=%d n=%d: err=%v, direct err=%v", pos, n, err, wantErr)
			}
			if err == nil && !bytes.Equal(got, want) {
				t.Fatalf("pos=%d n=%d: cached bytes differ from direct read", pos, n)
			}
		}
	}
}

// A cache reused across many reads must never serve stale bytes after a jump
// backwards, forwards, or to the same block.
func TestAtViewCacheReuseReturnsNoStaleBytes(t *testing.T) {
	const block = atViewCacheBlockSize
	size := 4*block + 11
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 251)
	}
	src := plainRA{b: data}
	view := atView{ra: src, size: int64(size), cache: newAtViewCache(nil, int64(size))}

	order := []int64{0, 2 * block, block, 2*block + 5, 0, 4 * block, 1, 3*block - 3, block + block - 1}
	for _, pos := range order {
		n := min(int64(40), int64(size)-pos)
		got, err := view.bytes(pos, n)
		if err != nil {
			t.Fatalf("pos=%d: %v", pos, err)
		}
		if !bytes.Equal(got, data[pos:pos+n]) {
			t.Fatalf("pos=%d: stale or wrong bytes after reuse", pos)
		}
	}
}

// readBytes (the non-seekable path, no cache) and readReaderAt (cached) must
// produce the same dataset for the same bytes, including element count, values
// and raw bytes.
func TestReadFromReaderAtMatchesReadBytes(t *testing.T) {
	original, err := os.ReadFile("/tmp/bench_input.dcm")
	if err != nil {
		t.Skipf("probe file missing: %v", err)
	}
	fromCached, err := Read(bytes.NewReader(original), nil)
	if err != nil {
		t.Fatal(err)
	}
	fromBytes, err := readBytes(t.Context(), original, "", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := fromCached.Iter()
	b := fromBytes.Iter()
	if len(a) != len(b) {
		t.Fatalf("element count %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Tag != b[i].Tag || a[i].VR != b[i].VR {
			t.Fatalf("element %d: %v/%v vs %v/%v", i, a[i].Tag, a[i].VR, b[i].Tag, b[i].VR)
		}
		if !a[i].Equal(b[i]) {
			t.Fatalf("element %d %v: value differs", i, a[i].Tag)
		}
		if !bytes.Equal(a[i].RawValue, b[i].RawValue) {
			t.Fatalf("element %d %v: RawValue differs (%d vs %d bytes)", i, a[i].Tag, len(a[i].RawValue), len(b[i].RawValue))
		}
	}
}
