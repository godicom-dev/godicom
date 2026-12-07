package dicomjson

import "github.com/godicom-dev/godicom"

func emptyJSONValue(vr godicom.VR) any {
	if vr == godicom.VRSQ {
		return godicom.NewSequence(nil)
	}
	if vr == godicom.VRPN {
		return godicom.PersonName{}
	}
	if vr == godicom.VRDA || vr == godicom.VRTM || vr == godicom.VRDT {
		return ""
	}
	if godicom.IsStringVR(vr) && vr != godicom.VRDS && vr != godicom.VRIS {
		return ""
	}
	return nil
}
