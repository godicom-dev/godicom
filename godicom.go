// Package godicom provides DICOM file reading, writing, and data manipulation.
//
// Usage:
//
//	ds, err := godicom.ReadFile("file.dcm", nil)
//	if err != nil { ... }
//
//	// 带选项：godicom.ReadFile("file.dcm", &godicom.ReadOptions{Force: true})
//	fmt.Println(ds)
//
//	ds.Set(godicom.NewElement(godicom.MustTag(0x00100010), godicom.VRPN, "Test^Patient"))
//	ds.SaveAs("output.dcm", nil)
//
// # Concurrency
//
// A Dataset is not safe for concurrent use, and neither is a Sequence or a
// MultiValue reached through one. This is not a missing lock: a read can write.
// Dataset.Get loads a deferred value the first time the tag is asked for and
// stores it in the element it returns, so two goroutines reading the same tag
// race on that element's fields. Read a file on one goroutine and hand the
// dataset on when the read is done; share one between workers only with a lock
// of your own around every call.
//
// # Ownership
//
// Dataset.Set takes ownership of the element it is given: the dataset stores
// the pointer, so a caller that keeps editing the element afterwards is editing
// the dataset. Use SetCopy to store an isolated copy instead.
//
// Dataset.Get returns the dataset's own element. Setting a field on it, or
// calling Set on a MultiValue it holds, changes the dataset; Clone returns a
// dataset that shares nothing with the original.
//
// MultiValue.Slice and Sequence.ItemsCopy return copies of the value list, so a
// caller can sort or reshape one without touching the element. The values and
// items in those copies are the same Go values, not copies of them: an Item is
// still the dataset's *Dataset, and Clone is how to modify one in isolation.
package godicom
