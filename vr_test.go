package godicom

import (
	"reflect"
	"testing"
)

func TestVRClassification(t *testing.T) {
	if !IsStringVR(VRAE) {
		t.Error("AE should be string VR")
	}
	if !IsBinaryVR(VROB) {
		t.Error("OB should be binary VR")
	}
	if !IsIntVR(VRUS) {
		t.Error("US should be int VR")
	}
	if !IsFloatVR(VRFD) {
		t.Error("FD should be float VR")
	}
	if !usesExplicitVR16Length(VRUL) {
		t.Error("UL should have 16-bit explicit VR length")
	}
	if !usesExplicitVR32Length(VROB) {
		t.Error("OB should have 32-bit explicit VR length")
	}
}

func TestStandardVRs(t *testing.T) {
	if !IsStandardVR(VRAE) {
		t.Error("AE should be standard VR")
	}
	if IsStandardVR("XX") {
		t.Error("XX should not be standard VR")
	}
	if IsStandardVR("") {
		t.Error("the empty VR should not be standard")
	}
}

func TestBytesVR(t *testing.T) {
	byteVRs := []VR{VROB, VROD, VROF, VROL, VROW, VROV, VRUN}
	for _, vr := range byteVRs {
		if !IsBinaryVR(vr) {
			t.Errorf("%s should be a binary VR", vr)
		}
	}
}

func TestStrVR(t *testing.T) {
	if !IsStringVR(VRLO) {
		t.Error("LO should be string VR")
	}
	if !IsStringVR(VRPN) {
		t.Error("PN should be string VR")
	}
}

// The classification used to be ten package-level map[VR]bool, and the point of
// this test is that there is now one table: every question below is answered
// from the same switch, so a VR added to it cannot land in one set and be
// forgotten in another. The sets are written out here, independently of the
// code, from PS3.6 Table 6-1 and PS3.5 Table 7.1-1.
func TestVRClassificationMatchesTheStandard(t *testing.T) {
	cases := []struct {
		name string
		want []VR
		got  func(VR) bool
	}{
		{"binary", []VR{VROB, VROD, VROF, VROL, VROV, VROW, VRUN}, IsBinaryVR},
		{"integer", []VR{VRAT, VRIS, VRSL, VRSS, VRSV, VRUL, VRUS, VRUV}, IsIntVR},
		{"float", []VR{VRDS, VRFD, VRFL}, IsFloatVR},
		{"string", []VR{
			VRAE, VRAS, VRCS, VRDA, VRDS, VRDT, VRIS, VRLO, VRLT,
			VRPN, VRSH, VRST, VRTM, VRUC, VRUI, VRUR, VRUT,
		}, IsStringVR},
		{"16-bit length", []VR{
			VRAE, VRAS, VRAT, VRCS, VRDA, VRDS, VRDT, VRFD, VRFL, VRIS, VRLO,
			VRLT, VRPN, VRSH, VRSL, VRSS, VRST, VRTM, VRUI, VRUL, VRUS,
		}, usesExplicitVR16Length},
	}

	for _, c := range cases {
		inSet := make(map[VR]bool, len(c.want))
		for _, vr := range c.want {
			inSet[vr] = true
			if !c.got(vr) {
				t.Errorf("%s: %s should be in the set", c.name, vr)
			}
		}
		for _, vr := range StandardVRs() {
			if !inSet[vr] && c.got(vr) {
				t.Errorf("%s: %s should not be in the set", c.name, vr)
			}
		}
	}
}

// Every standard VR must have at least one class bit, or IsStandardVR -- which
// reads the bits -- would report it as unknown, and the writer would refuse it.
func TestEveryStandardVRIsClassified(t *testing.T) {
	for _, vr := range StandardVRs() {
		if classifyVR(vr) == 0 {
			t.Errorf("%s is listed as standard but classifies as nothing", vr)
		}
		if !IsStandardVR(vr) {
			t.Errorf("%s is listed as standard but IsStandardVR says no", vr)
		}
		if IsAmbiguousVR(vr) {
			t.Errorf("%s is listed as standard and as ambiguous", vr)
		}
	}
}

// PS3.5 Table 7.1-1 partitions the standard VRs: each one has either a 2-byte
// length field or a 4-byte one, never both and never neither.
func TestExplicitVRLengthIsAPartition(t *testing.T) {
	for _, vr := range StandardVRs() {
		short, long := usesExplicitVR16Length(vr), usesExplicitVR32Length(vr)
		if short == long {
			t.Errorf("%s: 16-bit=%v 32-bit=%v, want exactly one", vr, short, long)
		}
	}
	// The ambiguous VRs are not written in explicit form until resolved, so
	// they belong to neither half.
	for _, vr := range []VR{VRUsSS, VRObOw, VRUsOw, VRUsSsOw} {
		if usesExplicitVR16Length(vr) || usesExplicitVR32Length(vr) {
			t.Errorf("%s is ambiguous and must have neither length form", vr)
		}
		if !IsAmbiguousVR(vr) {
			t.Errorf("%s should be ambiguous", vr)
		}
	}
}

func TestStandardVRsReturnsACopy(t *testing.T) {
	first := StandardVRs()
	if len(first) != 34 {
		t.Fatalf("got %d standard VRs, want 34", len(first))
	}
	first[0] = "XX"
	if second := StandardVRs(); second[0] == "XX" {
		t.Fatal("StandardVRs handed out the package's own slice")
	}
}

func TestUnknownVRClassifiesAsNothing(t *testing.T) {
	for _, vr := range []VR{"", "XX"} {
		if classifyVR(vr) != 0 {
			t.Errorf("%q should classify as nothing", vr)
		}
		if IsStandardVR(vr) || IsBinaryVR(vr) || IsStringVR(vr) || IsIntVR(vr) || IsFloatVR(vr) {
			t.Errorf("%q should be in no set", vr)
		}
	}
}

// StandardVRs must list standardVRs as declared, in order: the write matrix
// test walks it, and a reordered list would silently halve its coverage.
func TestStandardVRsKeepsDeclarationOrder(t *testing.T) {
	if got := StandardVRs(); !reflect.DeepEqual(got, standardVRs[:]) {
		t.Fatalf("StandardVRs() = %v, want %v", got, standardVRs[:])
	}
}
