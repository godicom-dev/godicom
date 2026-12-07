package godicom

import (
	"bytes"
	"testing"
)

// benchDataset is a dataset of a size a real instance has: mostly short text
// elements, with numbers and one big value, so the benchmark measures the
// per-element cost rather than setup.
func benchDataset() *Dataset {
	ds := NewDataset()
	for i := 0; i < 200; i++ {
		// A private tag: group 0x0011, element running from 0x1000. Shifting i
		// into the group instead -- 0x00110000 + i<<16 -- produces (gggg,0000)
		// for 200 different groups, which is not an element at all, and pydicom
		// reads such a file as 14 elements rather than 214.
		ds.Set(NewElement(Tag(0x00111000+uint32(i)), VRLO, "SHORT VALUE"))
	}
	ds.Set(NewElement(MustTag("ImageType"), VRCS, NewMultiValue([]string{"ORIGINAL", "PRIMARY"})))
	ds.Set(NewElement(MustTag("Rows"), VRUS, uint16(512)))
	ds.Set(NewElement(MustTag("Columns"), VRUS, uint16(512)))
	ds.Set(NewElement(MustTag("PixelSpacing"), VRDS, NewMultiValue([]float64{0.5, 0.5})))
	ds.Set(NewElement(MustTag("PixelData"), VROB, make([]byte, 512*512*2)))
	return ds
}

func BenchmarkEncodeDataset(b *testing.B) {
	ds := benchDataset()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := EncodeDataset(ds, ExplicitVRLittleEndian); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeDataset(b *testing.B) {
	data, err := EncodeDataset(benchDataset(), ExplicitVRLittleEndian)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DecodeDataset(data, ExplicitVRLittleEndian); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRead covers the Part 10 path -- preamble, meta group, then the
// dataset -- which is what ReadFile runs after opening the file.
func BenchmarkRead(b *testing.B) {
	meta := NewFileMetaDataset()
	meta.SetString(MustTag("MediaStorageSOPClassUID"), "1.2.840.10008.5.1.4.1.1.7")
	meta.SetString(MustTag("MediaStorageSOPInstanceUID"), "1.2.3")
	meta.SetString(MustTag("TransferSyntaxUID"), string(ExplicitVRLittleEndian))
	data, err := EncodeFile(&FileDataset{Dataset: benchDataset(), FileMeta: meta},
		&WriteOptions{EnforceFileFormat: true})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Read(bytes.NewReader(data), nil); err != nil {
			b.Fatal(err)
		}
	}
}
