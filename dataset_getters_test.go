package godicom

import (
	"testing"

	"github.com/godicom-dev/godicom/tag"
)

// The typed getters share one shape: a value the parser stored as that type, a
// value stored as its source string, and everything else refused. These tests
// walk all three so a change to one getter does not silently change the rest.

func TestGetStringFromEveryStoredType(t *testing.T) {
	ds := NewDataset()
	cases := []struct {
		name  string
		tg    Tag
		vr    VR
		value interface{}
		want  string
	}{
		{"plain string", tag.PatientID, VRLO, "ID1", "ID1"},
		{"person name", tag.PatientName, VRPN, PersonName{Alphabetic: "CITIZEN^Jan"}, "CITIZEN^Jan"},
		{"date", tag.StudyDate, VRDA, DA{Original: "20240102"}, "20240102"},
		{"time", tag.StudyTime, VRTM, TM{Original: "120000"}, "120000"},
		{"datetime", tag.AcquisitionDateTime, VRDT, DT{Original: "20240102120000"}, "20240102120000"},
		{"decimal", tag.PatientWeight, VRDS, DS{Value: 1.5, Original: "1.5"}, "1.5"},
		{"integer", tag.NumberOfFrames, VRIS, IS{Value: 3, Original: "3"}, "3"},
		{"uid", tag.SOPInstanceUID, VRUI, UID("1.2.3"), "1.2.3"},
		{"fallback", tag.Rows, VRUS, 512, "512"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds.Set(NewDataElement(tc.tg, tc.vr, tc.value))
			got, ok := ds.GetString(tc.tg)
			if !ok || got != tc.want {
				t.Fatalf("got %q %v, want %q", got, ok, tc.want)
			}
		})
	}
	ds.Set(NewDataElement(tag.PatientID, VRLO, nil))
	if _, ok := ds.GetString(tag.PatientID); ok {
		t.Fatal("an element with no value should not report a string")
	}
}

func TestGetTMAndDTFromValuesAndStrings(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(tag.StudyTime, VRTM, TM{Original: "120000"}))
	if v, ok := ds.GetTM(tag.StudyTime); !ok || v.Original != "120000" {
		t.Fatalf("TM from TM = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.StudyTime, VRTM, "130000"))
	if v, ok := ds.GetTM(tag.StudyTime); !ok || v.Original != "130000" {
		t.Fatalf("TM from string = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.StudyTime, VRTM, "bad"))
	if _, ok := ds.GetTM(tag.StudyTime); ok {
		t.Fatal("an unparsable TM string should be refused")
	}
	ds.Set(NewDataElement(tag.StudyTime, VRTM, 5))
	if _, ok := ds.GetTM(tag.StudyTime); ok {
		t.Fatal("an integer is not a TM")
	}

	ds.Set(NewDataElement(tag.AcquisitionDateTime, VRDT, DT{Original: "20240102120000"}))
	if v, ok := ds.GetDT(tag.AcquisitionDateTime); !ok || v.Original != "20240102120000" {
		t.Fatalf("DT from DT = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.AcquisitionDateTime, VRDT, "20240102130000"))
	if v, ok := ds.GetDT(tag.AcquisitionDateTime); !ok || v.Original != "20240102130000" {
		t.Fatalf("DT from string = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.AcquisitionDateTime, VRDT, "bad"))
	if _, ok := ds.GetDT(tag.AcquisitionDateTime); ok {
		t.Fatal("an unparsable DT string should be refused")
	}
	ds.Set(NewDataElement(tag.AcquisitionDateTime, VRDT, 5))
	if _, ok := ds.GetDT(tag.AcquisitionDateTime); ok {
		t.Fatal("an integer is not a DT")
	}
}

func TestGetPNFromValueAndString(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(tag.PatientName, VRPN, PersonName{Alphabetic: "A^B"}))
	if v, ok := ds.GetPN(tag.PatientName); !ok || v.Alphabetic != "A^B" {
		t.Fatalf("PN from PN = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.PatientName, VRPN, "C^D=E^F"))
	pn, ok := ds.GetPN(tag.PatientName)
	if !ok || pn.Alphabetic != "C^D" || pn.Ideographic != "E^F" {
		t.Fatalf("PN from string = %+v %v", pn, ok)
	}
	ds.Set(NewDataElement(tag.PatientName, VRPN, 5))
	if _, ok := ds.GetPN(tag.PatientName); ok {
		t.Fatal("an integer is not a PN")
	}
}

func TestGetISFromEverySpelling(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, IS{Value: 3, Original: "03"}))
	if v, ok := ds.GetIS(tag.NumberOfFrames); !ok || v.Original != "03" {
		t.Fatalf("IS from IS = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, 4))
	if v, ok := ds.GetIS(tag.NumberOfFrames); !ok || v.Value != 4 || v.String() != "4" {
		t.Fatalf("IS from int = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, int64(5)))
	if v, ok := ds.GetIS(tag.NumberOfFrames); !ok || v.Value != 5 {
		t.Fatalf("IS from int64 = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, "6"))
	if v, ok := ds.GetIS(tag.NumberOfFrames); !ok || v.Value != 6 {
		t.Fatalf("IS from string = %+v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, "6.5"))
	if _, ok := ds.GetIS(tag.NumberOfFrames); ok {
		t.Fatal("a fractional string is not an IS")
	}
	ds.Set(NewDataElement(tag.NumberOfFrames, VRIS, 5.0))
	if _, ok := ds.GetIS(tag.NumberOfFrames); ok {
		t.Fatal("a float is not an IS")
	}
}

func TestGetFloatsFromFloat32(t *testing.T) {
	// dicomjson stores FL values as float32 and FL multiples as
	// MultiValue[float32]; both have to reach the float64 accessor or a parsed
	// JSON dataset reads as if it had no values.
	ds := NewDataset()
	ds.Set(NewDataElement(tag.PatientWeight, VRFL, float32(1.5)))
	if v, ok := ds.GetFloat(tag.PatientWeight); !ok || v != 1.5 {
		t.Fatalf("float32 = %v %v", v, ok)
	}
	ds.Set(NewDataElement(tag.PatientWeight, VRFL, NewMultiValue([]float32{1.5, 2.5})))
	vals, ok := ds.GetFloats(tag.PatientWeight)
	if !ok || len(vals) != 2 || vals[1] != 2.5 {
		t.Fatalf("MultiValue[float32] = %v %v", vals, ok)
	}
}

func TestGetStringOnMissingAndEmptyElements(t *testing.T) {
	ds := NewDataset()
	if _, ok := ds.GetString(tag.PatientID); ok {
		t.Fatal("missing element reported a value")
	}
	if _, ok := ds.GetDA(tag.StudyDate); ok {
		t.Fatal("missing element reported a DA")
	}
	if _, ok := ds.GetTM(tag.StudyTime); ok {
		t.Fatal("missing element reported a TM")
	}
	if _, ok := ds.GetDT(tag.AcquisitionDateTime); ok {
		t.Fatal("missing element reported a DT")
	}
	if _, ok := ds.GetPN(tag.PatientName); ok {
		t.Fatal("missing element reported a PN")
	}
	if _, ok := ds.GetIS(tag.NumberOfFrames); ok {
		t.Fatal("missing element reported an IS")
	}
	if _, ok := ds.GetFloats(tag.PatientWeight); ok {
		t.Fatal("missing element reported floats")
	}
}

// GetString has to answer with DICOM data or say it cannot. The fallback this
// pins down used to be fmt's default verb, which answered a multi-valued element
// with "&{[ORIGINAL PRIMARY]}" -- Go's print format for the container -- and
// reported ok=true, as if that were the value. A caller reading ImageType got
// text no other DICOM implementation would produce.
func TestGetStringRefusesCompositeValues(t *testing.T) {
	cases := []struct {
		name  string
		tg    Tag
		value interface{}
	}{
		{"multi-valued string", tag.ImageType, NewMultiValue([]string{"ORIGINAL", "PRIMARY"})},
		{"multi-valued number", tag.LUTDescriptor, NewMultiValue([]uint64{256, 0, 16})},
		{"raw bytes", tag.PixelData, []byte{1, 2, 3}},
		{"sequence", tag.ReferencedStudySequence, NewSequence([]*Dataset{NewDataset()})},
		{"unknown struct", tag.Manufacturer, struct{ X int }{1}},
	}
	ds := NewDataset()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds.Set(NewDataElement(tc.tg, VRLO, tc.value))
			got, ok := ds.GetString(tc.tg)
			if ok {
				t.Fatalf("GetString(%s) = %q, true; want false for %T", tc.tg, got, tc.value)
			}
		})
	}
}

// A single numeric value does have a DICOM spelling -- DICOM JSON writes a US as
// "512" too -- so refusing it would break a use the format supports. This is the
// line the blanket fallback was standing in for.
func TestGetStringRendersScalarNumbers(t *testing.T) {
	cases := []struct {
		value interface{}
		want  string
	}{
		{512, "512"},
		{uint16(512), "512"},
		{uint64(512), "512"},
		{int64(-3), "-3"},
		{float32(1.5), "1.5"},
		{float64(1.5), "1.5"},
		{true, "true"},
	}
	for _, tc := range cases {
		ds := NewDataset()
		ds.Set(NewDataElement(tag.Rows, VRUS, tc.value))
		got, ok := ds.GetString(tag.Rows)
		if !ok || got != tc.want {
			t.Errorf("GetString(%T %v) = %q, %v; want %q", tc.value, tc.value, got, ok, tc.want)
		}
	}
}

// GetStrings is the plural of GetString, and exists because refusing a
// multi-valued element left ImageType -- CS, VM 2, present in almost every
// image -- readable only by asserting on the container type. Every value the
// decoder can produce has to come back in order, and anything with no string
// form has to be refused rather than printed.
func TestGetStrings(t *testing.T) {
	cases := []struct {
		name  string
		tg    Tag
		value interface{}
		want  []string
		ok    bool
	}{
		{"multi-valued text", tag.ImageType, NewMultiValue([]string{"ORIGINAL", "PRIMARY"}), []string{"ORIGINAL", "PRIMARY"}, true},
		{"multi-valued US", tag.LUTDescriptor, NewMultiValue([]uint64{256, 0, 16}), []string{"256", "0", "16"}, true},
		{"plain string slice", tag.ImageType, []string{"A", "B"}, []string{"A", "B"}, true},
		{"single number", tag.Rows, uint16(512), []string{"512"}, true},
		{"single text", tag.Manufacturer, "ACME", []string{"ACME"}, true},
		{"single UID", tag.SOPInstanceUID, UID("1.2.3"), []string{"1.2.3"}, true},
		{"raw bytes", tag.PixelData, []byte{1, 2, 3}, nil, false},
		{"sequence", tag.ReferencedStudySequence, NewSequence([]*Dataset{NewDataset()}), nil, false},
		{"unknown struct", tag.Manufacturer, struct{ X int }{1}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := NewDataset()
			ds.Set(NewDataElement(tc.tg, VRLO, tc.value))
			got, ok := ds.GetStrings(tc.tg)
			if ok != tc.ok {
				t.Fatalf("GetStrings(%s) ok = %v, want %v (got %q)", tc.tg, ok, tc.ok, got)
			}
			if !tc.ok {
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("GetStrings(%s) = %q, want %q", tc.tg, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("GetStrings(%s) = %q, want %q", tc.tg, got, tc.want)
				}
			}
		})
	}
}

func TestGetStringsMissingAndEmpty(t *testing.T) {
	ds := NewDataset()
	if got, ok := ds.GetStrings(tag.ImageType); ok || got != nil {
		t.Errorf("missing element: got %q, %v; want nil, false", got, ok)
	}
	ds.Set(NewDataElement(tag.ImageType, VRCS, nil))
	if got, ok := ds.GetStrings(tag.ImageType); ok || got != nil {
		t.Errorf("empty element: got %q, %v; want nil, false", got, ok)
	}
}

// The returned slice is the caller's. Mutating it must not reach the element,
// or a caller sorting or trimming a value would corrupt the dataset it read
// from.
func TestGetStringsReturnsCopy(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewDataElement(tag.ImageType, VRCS, NewMultiValue([]string{"ORIGINAL", "PRIMARY"})))
	got, ok := ds.GetStrings(tag.ImageType)
	if !ok {
		t.Fatal("GetStrings failed")
	}
	got[0] = "CHANGED"
	again, _ := ds.GetStrings(tag.ImageType)
	if again[0] != "ORIGINAL" {
		t.Fatalf("mutating the returned slice changed the element: %q", again)
	}
}

// GetString and GetStrings share one renderer, so a value readable by one is
// readable by the other as its single element.
func TestGetStringsAgreesWithGetString(t *testing.T) {
	values := []interface{}{"ACME", uint64(512), 1.5, true, UID("1.2.3"), PersonName{Alphabetic: "Doe^John"}}
	for _, v := range values {
		ds := NewDataset()
		ds.Set(NewDataElement(tag.Manufacturer, VRLO, v))
		single, ok1 := ds.GetString(tag.Manufacturer)
		plural, ok2 := ds.GetStrings(tag.Manufacturer)
		if ok1 != ok2 {
			t.Fatalf("%T: GetString ok=%v, GetStrings ok=%v", v, ok1, ok2)
		}
		if ok1 && (len(plural) != 1 || plural[0] != single) {
			t.Fatalf("%T: GetString = %q, GetStrings = %q", v, single, plural)
		}
	}
}
