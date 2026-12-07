package dicomjson_test

import (
	"testing"

	"github.com/godicom-dev/godicom/dicomjson"
)

// The DICOM JSON model is the other wire format this module parses from an
// untrusted peer. Parse what you can, re-emit it, and let either side report an
// error -- the failure this guards against is a panic, which is not something a
// caller can recover from in a request handler.
func FuzzParseDataset(f *testing.F) {
	f.Add([]byte(`{"00100020":{"vr":"LO","Value":["12345"]}}`))
	f.Add([]byte(`{"00280010":{"vr":"US","Value":["512"]}}`))
	f.Add([]byte(`{"00080018":{"vr":"UI","Value":["1.2.3"]},"00400275":{"vr":"SQ","Value":[]}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Add([]byte(`{"00280010":{"vr":"ZZ","Value":["1"]}}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		ds, err := dicomjson.ParseDataset(data)
		if err != nil {
			return
		}
		// A dataset that parsed must re-emit without panicking. It may well
		// re-emit differently: the JSON model is lossy about InlineBinary and
		// about a value whose VR the dictionary retypes.
		_, _ = dicomjson.MarshalDataset(ds)
	})
}
