package godicom

import (
	"strings"
	"testing"

	"github.com/godicom-dev/godicom/tag"
)

// srInstance is a four-level SR instance whose required elements are present,
// so a case can break exactly one of them and watch the recorder refuse it.
func srInstance(t *testing.T, build func(*Dataset)) *FileDataset {
	t.Helper()
	return instanceWith(t, "BasicTextSRStorage", func(ds *Dataset) {
		setStrings(t, ds, map[string]string{
			"PatientID":         "ID-1",
			"StudyDate":         "20260101",
			"StudyTime":         "120000",
			"StudyID":           "S1",
			"Modality":          "SR",
			"SeriesInstanceUID": "1.2.4",
			"SeriesNumber":      "2",
			"InstanceNumber":    "3",
			"CompletionFlag":    "COMPLETE",
			"VerificationFlag":  "UNVERIFIED",
			"ContentDate":       "20260101",
			"ContentTime":       "120000",
		})
		ds.Set(NewElement(tag.ConceptNameCodeSequence, VRSQ, NewSequence([]*Dataset{NewDataset()})))
		build(ds)
	})
}

// TestDirectoryRecordsRefusesAnEmptyStudyInstanceUID covers the optional
// Study Instance UID that is present but empty: it is checked, not copied.
func TestDirectoryRecordsRefusesAnEmptyStudyInstanceUID(t *testing.T) {
	ds := ctInstance(t)
	ds.Set(NewElement(tag.StudyInstanceUID, VRUI, nil))
	_, err := DirectoryRecords(ds)
	if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("err = %v", err)
	}
}

// TestDirectoryRecordsRefusesAnEmptyVerificationDateTime covers the SR branch
// that checks an optional date before copying it.
func TestDirectoryRecordsRefusesAnEmptyVerificationDateTime(t *testing.T) {
	ds := srInstance(t, func(ds *Dataset) {
		ds.Set(NewElement(tag.VerificationDateTime, VRDT, nil))
	})
	_, err := DirectoryRecords(ds)
	if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("err = %v", err)
	}
}

// TestDirectoryRecordsRefusesAnEmptyConceptNameCodeSequence covers a required
// sequence that is present with no items.
func TestDirectoryRecordsRefusesAnEmptyConceptNameCodeSequence(t *testing.T) {
	ds := srInstance(t, func(ds *Dataset) {
		ds.Set(NewElement(tag.ConceptNameCodeSequence, VRSQ, NewSequence(nil)))
	})
	_, err := DirectoryRecords(ds)
	if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("err = %v", err)
	}
}

// TestDirectoryRecordsRefusesAnEmptyContentSequence covers copySequenceIfPresent:
// a sequence that is there with no items is refused, not copied as empty.
func TestDirectoryRecordsRefusesAnEmptyContentSequence(t *testing.T) {
	ds := srInstance(t, func(ds *Dataset) {
		ds.Set(NewElement(tag.ContentSequence, VRSQ, NewSequence(nil)))
	})
	_, err := DirectoryRecords(ds)
	if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("err = %v", err)
	}
}

// TestDirectoryRecordsRefusesAnEmptyHL7InstanceIdentifier covers the ENCAP DOC
// branch that checks HL7 Instance Identifier when the instance carries one.
func TestDirectoryRecordsRefusesAnEmptyHL7InstanceIdentifier(t *testing.T) {
	ds := instanceWith(t, "CTImageStorage", func(ds *Dataset) {
		setStrings(t, ds, map[string]string{
			"PatientID":                      "ID-1",
			"StudyDate":                      "20260101",
			"StudyTime":                      "120000",
			"StudyID":                        "S1",
			"Modality":                       "CT",
			"SeriesInstanceUID":              "1.2.4",
			"SeriesNumber":                   "2",
			"InstanceNumber":                 "3",
			"MIMETypeOfEncapsulatedDocument": "application/pdf",
		})
		ds.Set(NewElement(tag.EncapsulatedDocument, VROB, []byte{1}))
		ds.Set(NewElement(tag.HL7InstanceIdentifier, VRST, nil))
	})
	_, err := DirectoryRecords(ds)
	if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("err = %v", err)
	}
}
