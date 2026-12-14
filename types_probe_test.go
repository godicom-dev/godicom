package godicom

import (
	"fmt"
	"testing"

	"github.com/godicom-dev/godicom/uid"
)

func TestProbeNestedPrivSQ(t *testing.T) {
	const path = "pydicom/src/pydicom/data/test_files/nested_priv_SQ.dcm"
	ds, err := ReadFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	print := func(ds *Dataset, label string) {
		ds.Walk(func(_ *Dataset, e *Element) {
			if e.VR == VRSQ {
				seq, _ := e.Value.(*Sequence)
				fmt.Printf("%s %s %s undefined=%v items=%d\n", label, e.Tag.JSONKey(), e.VR, e.IsUndefinedLength, seq.Len())
				return
			}
			fmt.Printf("%s %s %s undefined=%v raw=%d %x\n", label, e.Tag.JSONKey(), e.VR, e.IsUndefinedLength, len(e.RawValue), trunc(e.RawValue, 16))
		}, true)
	}
	print(ds.Dataset, "orig")
	b, err := ds.Encode(uid.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := DecodeDataset(b, uid.ExplicitVRLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	print(rt, "goRt")
}

func trunc(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}
