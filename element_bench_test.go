package godicom

import "testing"

// These benchmarks exist to keep an eye on the one place this package reaches
// for reflect: counting and flattening a plain []T value, which is neither a
// MultiValue[T] nor raw bytes. The multi-valued benchmarks are the ones that
// matter -- that is what the decoder produces -- and they must stay ahead of
// the reflect fallback, since they are the reason it is only a fallback.

var benchLUT = NewMultiValue([]uint64{256, 0, 16})

func BenchmarkVMMultiValue(b *testing.B) {
	e := NewElement(MustTag(0x00283002), VRUS, benchLUT)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if e.VM() != 3 {
			b.Fatal("wrong VM")
		}
	}
}

func BenchmarkVMPlainSlice(b *testing.B) {
	e := NewElement(MustTag(0x00283002), VRUS, []uint64{256, 0, 16})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if e.VM() != 3 {
			b.Fatal("wrong VM")
		}
	}
}

func BenchmarkVMString(b *testing.B) {
	e := NewElement(MustTag(0x00080070), VRLO, "ACME")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if e.VM() != 1 {
			b.Fatal("wrong VM")
		}
	}
}

func BenchmarkGetFloatsMultiValue(b *testing.B) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag(0x00283002), VRUS, benchLUT))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, ok := ds.GetFloats(MustTag(0x00283002)); !ok {
			b.Fatal("GetFloats failed")
		}
	}
}

func BenchmarkGetStringsMultiValue(b *testing.B) {
	ds := NewDataset()
	ds.Set(NewDataElement(MustTag(0x00080008), VRCS, NewMultiValue([]string{"ORIGINAL", "PRIMARY"})))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, ok := ds.GetStrings(MustTag(0x00080008)); !ok {
			b.Fatal("GetStrings failed")
		}
	}
}

func BenchmarkElementEqualMultiValue(b *testing.B) {
	a := NewElement(MustTag(0x00283002), VRUS, benchLUT)
	c := NewElement(MustTag(0x00283002), VRUS, NewMultiValue([]uint64{256, 0, 16}))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !a.Equal(c) {
			b.Fatal("not equal")
		}
	}
}

// Clone deep-copies every value, including the MultiValue ones that used to be
// shared. This measures what that costs on a dataset of the size a report reads:
// 100 elements, half of them multi-valued.
func BenchmarkDatasetClone(b *testing.B) {
	ds := NewDataset()
	for i := 0; i < 50; i++ {
		ds.Set(NewElement(Tag(uint16(0x0010+i)), VRLO, "value"))
		ds.Set(NewElement(Tag(uint16(0x1000+i)), VRCS, NewMultiValue([]string{"A", "B", "C"})))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := ds.Clone(); got.Len() != 100 {
			b.Fatalf("clone has %d elements, want 100", got.Len())
		}
	}
}
