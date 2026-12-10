package godicom_test

import (
	"testing"

	"github.com/godicom-dev/godicom"
)

// TestPrivateTransferSyntaxRoundTrip registers a private implicit VR little
// endian syntax and writes and reads a file stored under it. Without the
// registration the writer would have no encoding to choose and the reader
// would treat the bytes as the default explicit VR.
func TestPrivateTransferSyntaxRoundTrip(t *testing.T) {
	const privateTS = godicom.UID("1.2.826.0.1.3680043.8.498.9999.6")
	if err := godicom.RegisterTransferSyntax(privateTS, godicom.TransferSyntaxInfo{
		Name:           "ACME Implicit VR Little Endian",
		IsImplicitVR:   true,
		IsLittleEndian: true,
	}); err != nil {
		t.Fatal(err)
	}

	ds := godicom.NewDataset()
	ds.Set(godicom.NewElement(godicom.MustTag("PatientID"), godicom.VRLO, "P1"))
	ds.Set(godicom.NewElement(godicom.MustTag("Rows"), godicom.VRUS, uint16(1)))

	meta := godicom.NewFileMetaDataset()
	if err := meta.SetString(godicom.MustTag("MediaStorageSOPClassUID"), "1.2.840.10008.5.1.4.1.1.7"); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetString(godicom.MustTag("MediaStorageSOPInstanceUID"), "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetString(godicom.MustTag("TransferSyntaxUID"), string(privateTS)); err != nil {
		t.Fatal(err)
	}

	data, err := godicom.EncodeFile(
		&godicom.FileDataset{Dataset: ds, FileMeta: meta},
		&godicom.WriteOptions{EnforceFileFormat: true},
	)
	if err != nil {
		t.Fatalf("EncodeFile: %v", err)
	}

	fd, err := godicom.ReadBytes(data, nil)
	if err != nil {
		t.Fatalf("ReadBytes: %v", err)
	}
	if ts, ok := fd.TransferSyntaxUID(); !ok || ts != privateTS {
		t.Fatalf("TransferSyntaxUID = %q, %v", ts, ok)
	}
	if id, ok := fd.GetString(godicom.MustTag("PatientID")); !ok || id != "P1" {
		t.Fatalf("PatientID = %q, %v", id, ok)
	}
	if rows, ok := fd.GetInt(godicom.MustTag("Rows")); !ok || rows != 1 {
		t.Fatalf("Rows = %d, %v", rows, ok)
	}
}

// TestRegisterTransferSyntaxRefusesStandard is the root-package side of the
// refusal: redefining a standard syntax has to fail here too.
func TestRegisterTransferSyntaxRefusesStandard(t *testing.T) {
	err := godicom.RegisterTransferSyntax(godicom.ExplicitVRLittleEndian, godicom.TransferSyntaxInfo{
		Name:           "redefined",
		IsLittleEndian: true,
	})
	if err == nil {
		t.Fatal("registering a standard transfer syntax must be refused")
	}
}
