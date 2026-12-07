package godicom

import (
	"bytes"
	"testing"
)

// A C-STORE receiver parses whatever a peer sends, so every byte below is
// attacker-controlled. These targets assert the one thing a parser must never
// do -- panic, or return a dataset it cannot then walk -- and nothing else: a
// decode that stops with an error is the correct answer for most inputs, and
// asserting more would make the corpus mostly false positives.
//
// fuzzMaxInput bounds one run. Without it the mutator spends its time on inputs
// large enough that a single case is a slow test, which the go fuzz engine
// then reports as a hang rather than a finding.
const fuzzMaxInput = 1 << 20

// fuzzSeedDataset is small, valid, and covers the four value shapes that reach
// different decoder paths: a single string, a multi-valued string, a number,
// and raw bytes.
func fuzzSeedDataset() *Dataset {
	ds := NewDataset()
	ds.Set(NewElement(MustTag("PatientID"), VRLO, "12345"))
	ds.Set(NewElement(MustTag("StudyDate"), VRDA, "20240101"))
	ds.Set(NewElement(MustTag("ImageType"), VRCS, NewMultiValue([]string{"ORIGINAL", "PRIMARY"})))
	ds.Set(NewElement(MustTag("Rows"), VRUS, uint16(2)))
	ds.Set(NewElement(MustTag("PixelData"), VROB, []byte{1, 2, 3, 4}))
	return ds
}

func FuzzDecodeDataset(f *testing.F) {
	for _, ts := range []UID{ExplicitVRLittleEndian, ImplicitVRLittleEndian} {
		seed, err := EncodeDataset(fuzzSeedDataset(), ts)
		if err != nil {
			f.Fatalf("seeding %s: %v", ts.Name(), err)
		}
		f.Add(seed)
	}
	f.Add([]byte{})
	f.Add([]byte{0x08, 0x00})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > fuzzMaxInput {
			t.Skip()
		}
		for _, ts := range []UID{ExplicitVRLittleEndian, ImplicitVRLittleEndian} {
			ds, err := DecodeDataset(data, ts)
			if err != nil {
				continue
			}
			// Anything the decoder accepted has to be walkable: an element
			// whose length lies about the buffer shows up here as a panic in
			// the value readers, not in the decode that built it.
			for _, elem := range ds.Iter() {
				_ = elem.VM()
				_ = elem.ReprValue()
			}
			// And encodable, or at least refused. The bytes may be garbage
			// that no VR can spell; the writer must say so rather than panic.
			_, _ = EncodeDataset(ds, ts)
		}
	})
}

// FuzzRead covers the Part 10 path: preamble, "DICM", the file meta group and
// the dataset behind it. ReadFile is os.Open followed by Read, so fuzzing the
// reader reaches the same parser without a file per input.
func FuzzRead(f *testing.F) {
	meta := NewFileMetaDataset()
	meta.SetString(MustTag("MediaStorageSOPClassUID"), "1.2.840.10008.5.1.4.1.1.7")
	meta.SetString(MustTag("MediaStorageSOPInstanceUID"), "1.2.3")
	meta.SetString(MustTag("TransferSyntaxUID"), string(ExplicitVRLittleEndian))
	seed, err := EncodeFile(&FileDataset{Dataset: fuzzSeedDataset(), FileMeta: meta},
		&WriteOptions{EnforceFileFormat: true})
	if err != nil {
		f.Fatalf("seeding: %v", err)
	}
	f.Add(seed)
	f.Add([]byte{})
	f.Add(append(make([]byte, 128), []byte("DICM")...))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > fuzzMaxInput {
			t.Skip()
		}
		fd, err := Read(bytes.NewReader(data), nil)
		if err != nil {
			return
		}
		// Walking the dataset forces the deferred values to load, which is
		// the half of the parser a caller reaches later and no seed decoding
		// alone exercises.
		for _, elem := range fd.Iter() {
			_ = elem.VM()
			_ = elem.ReprValue()
		}
	})
}
