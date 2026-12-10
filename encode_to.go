package godicom

import (
	"bytes"
	"fmt"
	"io"

	"github.com/godicom-dev/godicom/pixels"
	"github.com/godicom-dev/godicom/tag"
	"github.com/godicom-dev/godicom/uid"
)

// EncodeTo writes the dataset to w in transfer syntax ts, transcoding the pixel
// data when the stored syntax differs from ts. It is the body of a C-STORE:
// a bare dataset, with no preamble and no File Meta.
//
// The receiver is not modified. The transcode happens on a clone, so one
// dataset can be streamed under more than one syntax and the stored one keeps
// its values and bytes.
//
// The direction of every pixel conversion is the stored syntax to ts: native
// to a compressed syntax runs the pixel encoder, a compressed syntax to native
// decodes the frames, and compressed to compressed decodes and re-encodes.
// Photometric Interpretation is left as it is; a target that needs a different
// colour space is the caller's decision, not a silent rewrite.
//
// Changing the byte order of multi-byte pixel data is refused rather than
// written with samples in the wrong order: the element writer preserves raw
// bytes, so a 16-bit image moved between little and big endian would come out
// corrupted. A dataset without Pixel Data, or one whose samples are 8-bit, is
// unaffected and encodes to big endian normally.
func (fd *FileDataset) EncodeTo(w io.Writer, ts UID) error {
	if fd == nil || fd.Dataset == nil {
		return fmt.Errorf("godicom: nil dataset")
	}
	if w == nil {
		return fmt.Errorf("godicom: nil writer")
	}
	info, known := uid.Lookup(ts)
	if !known || !info.IsTransferSyntax {
		return fmt.Errorf("godicom: Transfer Syntax UID %q is not a known transfer syntax", ts)
	}

	cur, hasCur := fd.TransferSyntaxUID()
	if hasCur && cur == ts {
		return WriteDataset(w, fd.Dataset, ts)
	}
	if ts.IsCompressed() && !hasCur {
		return fmt.Errorf("godicom: cannot transcode to %q without the stored transfer syntax", ts)
	}

	if err := checkPixelByteOrder(fd.Dataset, cur, hasCur, info.IsLittleEndian); err != nil {
		return err
	}

	clone := &FileDataset{Dataset: fd.Clone(), FileMeta: cloneFileMeta(fd.FileMeta)}
	if ts.IsCompressed() {
		if err := clone.CompressPixelData(ts); err != nil {
			return fmt.Errorf("godicom: transcode pixel data: %w", err)
		}
		return WriteDataset(w, clone.Dataset, ts)
	}
	if hasCur && cur.IsCompressed() {
		if err := decodeFramesToNative(clone, ts); err != nil {
			return err
		}
	}
	return WriteDataset(w, clone.Dataset, ts)
}

// checkPixelByteOrder refuses a native byte-order change for multi-byte pixel
// data, where the writer would otherwise copy the raw bytes unchanged.
func checkPixelByteOrder(ds *Dataset, cur UID, hasCur, targetLittleEndian bool) error {
	if _, ok := ds.Get(tag.PixelData); !ok {
		return nil
	}
	bits, ok := ds.GetInt(tag.BitsAllocated)
	if !ok || bits <= 8 {
		return nil
	}
	sourceLittleEndian := true
	if hasCur {
		sourceLittleEndian = cur.IsLittleEndian()
	}
	if sourceLittleEndian == targetLittleEndian {
		return nil
	}
	return fmt.Errorf("godicom: cannot change the byte order of %d-bit pixel data; transcode through a compressed syntax instead", bits)
}

// decodeFramesToNative turns encapsulated pixel data into the native bytes of
// ts, so the element writer can emit it under the target syntax.
func decodeFramesToNative(fd *FileDataset, ts UID) error {
	frames, err := fd.PixelFrames(pixels.WithRaw(true))
	if err != nil {
		return fmt.Errorf("godicom: decode pixel data: %w", err)
	}
	var buf bytes.Buffer
	for _, frame := range frames {
		buf.Write(frame)
	}
	desc, err := pixels.DescriptorFromFile(fd)
	if err != nil {
		return err
	}
	vr := VROW
	if desc.BitsAllocated <= 8 {
		vr = VROB
	}
	fd.Set(NewDataElement(tag.PixelData, vr, buf.Bytes()))
	fd.Delete(tag.ExtendedOffsetTable)
	fd.Delete(tag.ExtendedOffsetTableLengths)

	if fd.FileMeta == nil {
		fd.FileMeta = NewFileMetaDataset()
	}
	if err := fd.FileMeta.SetString(tag.TransferSyntaxUID, string(ts)); err != nil {
		return err
	}
	return nil
}
