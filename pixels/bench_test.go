package pixels_test

import (
	"testing"

	"github.com/godicom-dev/godicom/pixels"
	"github.com/godicom-dev/godicom/tag"
)

// benchSource512 is a 512x512 16-bit MONOCHROME2 frame, which is the shape most
// instances in a study actually have. The pixel data is not compressed, so what
// this times is the unpack and the descriptor handling rather than a codec.
func benchSource512(b *testing.B) *fakeSource {
	b.Helper()
	f := newFakeSource()
	f.ints[tag.Rows] = 512
	f.ints[tag.Columns] = 512
	f.ints[tag.SamplesPerPixel] = 1
	f.ints[tag.BitsAllocated] = 16
	f.ints[tag.BitsStored] = 16
	f.ints[tag.HighBit] = 15
	f.ints[tag.PixelRepresentation] = 0
	f.strs[tag.PhotometricInterpretation] = "MONOCHROME2"
	data := make([]byte, 512*512*2)
	for i := range data {
		data[i] = byte(i)
	}
	f.byts[tag.PixelData] = data
	return f
}

func BenchmarkDecodePixelData512x512(b *testing.B) {
	src := benchSource512(b)
	b.SetBytes(512 * 512 * 2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := pixels.DecodePixelData(src, pixels.WithRaw(true)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUnpackSamples16(b *testing.B) {
	data := make([]byte, 512*512*2)
	for i := range data {
		data[i] = byte(i)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := pixels.UnpackSamples(data, 16, 0, true); err != nil {
			b.Fatal(err)
		}
	}
}
