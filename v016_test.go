package godicom

import (
	"strings"
	"testing"
)

// pydicom.tests.test_dataset.TestDataset.test_formatted_lines
func TestDatasetLines(t *testing.T) {
	ds := NewDataset()
	if lines := ds.Lines(nil); len(lines) != 0 {
		t.Fatalf("empty Lines = %v", lines)
	}

	ds.Set(NewElement(MustTag("PatientName"), VRPN, "CITIZEN^Jan"))
	item := NewDataset()
	item.Set(NewElement(MustTag("PatientID"), VRLO, "JAN^Citizen"))
	ds.Set(NewElement(MustTag("BeamSequence"), VRSQ, NewSequence([]*Dataset{item})))

	lines := ds.Lines(&FormatLinesOptions{
		ElementFormat:         "%(tag)s",
		SequenceElementFormat: "%(name)s %(tag)s",
	})
	want := []string{
		"(0010,0010)",
		"Beam Sequence (300A,00B0)",
		"(0010,0020)",
	}
	if len(lines) != len(want) {
		t.Fatalf("Lines = %v, want %v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("Lines[%d] = %q, want %q", i, lines[i], want[i])
		}
	}
}

// pydicom.tests.test_dataset.TestDataset.test_formatted_lines_known_uid
func TestDatasetStringKnownUID(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(MustTag("TransferSyntaxUID"), VRUI, "1.2.840.10008.1.2"))
	got := ds.String()
	if !strings.Contains(got, "Implicit VR Little Endian") {
		t.Fatalf("String = %q, want known UID name", got)
	}
}

// The formatter, not pydicom's test_top: pydicom's .top is the parent
// dataset of a sequence item.
func TestDatasetSummary(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(MustTag("PatientName"), VRPN, "CITIZEN^Jan"))
	item := NewDataset()
	item.Set(NewElement(MustTag("PatientID"), VRLO, "JAN^Citizen"))
	ds.Set(NewElement(MustTag("BeamSequence"), VRSQ, NewSequence([]*Dataset{item})))

	summary := ds.Summary()
	if !strings.Contains(summary, "Patient's Name") {
		t.Fatalf("Summary missing Patient's Name:\n%s", summary)
	}
	if strings.Contains(summary, "Patient ID") {
		t.Fatalf("Summary should not include nested Patient ID:\n%s", summary)
	}
	if !strings.Contains(summary, "Beam Sequence") || !strings.Contains(summary, "1 item(s) ----") {
		t.Fatalf("Summary missing sequence line:\n%s", summary)
	}
}

func TestDatasetStringNestedSequence(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(MustTag("PatientName"), VRPN, "CITIZEN^Jan"))
	item := NewDataset()
	item.Set(NewElement(MustTag("PatientID"), VRLO, "JAN^Citizen"))
	ds.Set(NewElement(MustTag("BeamSequence"), VRSQ, NewSequence([]*Dataset{item})))

	got := ds.String()
	if !strings.Contains(got, "Patient's Name") {
		t.Fatalf("String missing Patient's Name:\n%s", got)
	}
	if !strings.Contains(got, "Patient ID") {
		t.Fatalf("String missing nested Patient ID:\n%s", got)
	}
	if !strings.Contains(got, "---------") {
		t.Fatalf("String missing item delimiter:\n%s", got)
	}
}

func TestDatasetLinesDefault(t *testing.T) {
	ds := NewDataset()
	ds.Set(NewElement(MustTag("PatientName"), VRPN, "CITIZEN^Jan"))
	lines := ds.Lines(nil)
	if len(lines) != 1 {
		t.Fatalf("len = %d", len(lines))
	}
	if !strings.Contains(lines[0], "(0010,0010)") || !strings.Contains(lines[0], "PN:") {
		t.Fatalf("line = %q", lines[0])
	}
}

func TestElementDisplayValueUIString(t *testing.T) {
	elem := NewElement(MustTag("TransferSyntaxUID"), VRUI, "1.2.840.10008.1.2")
	if got := elem.DisplayValue(); got != "Implicit VR Little Endian" {
		t.Fatalf("DisplayValue = %q", got)
	}
}
