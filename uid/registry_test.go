package uid

import "testing"

func TestRegisterTransferSyntax(t *testing.T) {
	const private UID = "1.2.826.0.1.3680043.8.498.9999.1"
	if err := RegisterTransferSyntax(private, TransferSyntaxInfo{
		Name:           "ACME Explicit VR Little Endian",
		IsLittleEndian: true,
	}); err != nil {
		t.Fatal(err)
	}

	if !private.IsTransferSyntax() {
		t.Fatal("a registered private UID must be a transfer syntax")
	}
	if private.IsCompressed() || private.IsEncapsulated() {
		t.Fatal("a native private syntax must not be compressed")
	}
	if private.IsImplicitVR() {
		t.Fatal("explicit VR was registered")
	}
	if !private.IsLittleEndian() {
		t.Fatal("little endian was registered")
	}
	if got := private.Name(); got != "ACME Explicit VR Little Endian" {
		t.Fatalf("Name = %q", got)
	}
	if got := private.Type(); got != "Transfer Syntax" {
		t.Fatalf("Type = %q", got)
	}

	info, ok := Lookup(private)
	if !ok {
		t.Fatal("Lookup did not find the registered UID")
	}
	if !info.IsTransferSyntax || info.IsCompressed || info.IsImplicitVR || !info.IsLittleEndian {
		t.Fatalf("Lookup flags = %+v", info)
	}
	if info.Name != "ACME Explicit VR Little Endian" {
		t.Fatalf("Lookup name = %q", info.Name)
	}
}

func TestRegisterTransferSyntaxImplicitBigEndian(t *testing.T) {
	const private UID = "1.2.826.0.1.3680043.8.498.9999.2"
	if err := RegisterTransferSyntax(private, TransferSyntaxInfo{
		Name:           "ACME Implicit VR Big Endian",
		IsImplicitVR:   true,
		IsLittleEndian: false,
	}); err != nil {
		t.Fatal(err)
	}

	if !private.IsImplicitVR() {
		t.Fatal("implicit VR was registered")
	}
	if private.IsLittleEndian() {
		t.Fatal("big endian was registered")
	}
}

func TestRegisterTransferSyntaxCompressed(t *testing.T) {
	const private UID = "1.2.826.0.1.3680043.8.498.9999.3"
	if err := RegisterTransferSyntax(private, TransferSyntaxInfo{
		Name:         "ACME Encapsulated",
		IsCompressed: true,
	}); err != nil {
		t.Fatal(err)
	}

	if !private.IsCompressed() || !private.IsEncapsulated() {
		t.Fatal("a registered compressed syntax must be encapsulated")
	}
	info, ok := Lookup(private)
	if !ok || !info.IsCompressed {
		t.Fatalf("Lookup = %+v, %v", info, ok)
	}
}

func TestRegisterTransferSyntaxRefusesStandardUIDs(t *testing.T) {
	err := RegisterTransferSyntax(ExplicitVRLittleEndian, TransferSyntaxInfo{
		Name:           "redefined",
		IsLittleEndian: true,
	})
	if err == nil {
		t.Fatal("registering a standard transfer syntax must be refused")
	}
}

func TestRegisterTransferSyntaxRefusesBadUID(t *testing.T) {
	err := RegisterTransferSyntax("1.02.3", TransferSyntaxInfo{Name: "bad", IsLittleEndian: true})
	if err == nil {
		t.Fatal("an invalid UID must be refused")
	}
}

func TestRegisterTransferSyntaxRequiresAName(t *testing.T) {
	err := RegisterTransferSyntax("1.2.826.0.1.3680043.8.498.9999.4", TransferSyntaxInfo{IsLittleEndian: true})
	if err == nil {
		t.Fatal("a nameless transfer syntax must be refused")
	}
}

func TestRegisterTransferSyntaxReplaces(t *testing.T) {
	const private UID = "1.2.826.0.1.3680043.8.498.9999.5"
	if err := RegisterTransferSyntax(private, TransferSyntaxInfo{
		Name:           "first",
		IsLittleEndian: true,
	}); err != nil {
		t.Fatal(err)
	}
	if private.IsImplicitVR() {
		t.Fatal("the first registration was explicit VR")
	}

	if err := RegisterTransferSyntax(private, TransferSyntaxInfo{
		Name:           "second",
		IsImplicitVR:   true,
		IsLittleEndian: true,
	}); err != nil {
		t.Fatal(err)
	}
	if !private.IsImplicitVR() {
		t.Fatal("the second registration should replace the first")
	}
	if got := private.Name(); got != "second" {
		t.Fatalf("Name = %q", got)
	}
}
