# godicom TODO

Working notes for *godicom*. The public overview lives in [README.md](README.md);
this file tracks deferred work and known gaps.

## Status

*godicom* reads, modifies and writes DICOM datasets, pixel data, and DICOM JSON.
As of **v0.42.1** the released surface covers Part 10 and dataset encode/decode,
transfer syntaxes through HTJ2K, pixel decode and encode (native, RLE, Deflated,
JPEG, JPEG-LS, JPEG 2000, HTJ2K), `PixelArray` / `DisplayFrame`, a single
encapsulated frame read out of an `io.ReaderAt` (`encaps.GetFrameFrom`), the
encapsulation of frames held in buffers (`EncapsulateBuffer` / `EncapsulatedBuffer`), palette
color lookup (`ApplyColorLUT`), `dicomjson` (a declined BulkDataURI is inlined),
`uid.GenerateUID`, typed getters and setters, PS3.5 value validation
(`ValidateValue`), `Dictionary` with a per-read
private dictionary, `PrivateBlock`, read/write diagnostic hooks, `ReadOptions.Hooks` raw element middleware (`ResolveVR` / `ConvertValue`, `FixSeparatorValue` / `RetryValue`), validation modes (`ReadOptions.ValueValidation` / `WriteOptions.ValueValidation`), streaming
`Read`, `ReadOptions.OnElement`, File-sets (`OpenFileSet` / `LoadFileSet`,
`NewFileSet` / `Add` / `AddCustom` / `Remove` / `Save` / `CopyTo`,
`WriteDICOMDIR`), the coded terminology (`sr.Scheme` / `sr.CID` / `sr.Codes`, backed by `sr/codes.txt`), `waveforms.MultiplexArray` / `Multiplexes` / `WithChannelSensitivity`, `Dataset.OverlayArray`, and enhanced multi-frame functional
groups — resolved per frame → shared → top
level by `DisplayFrame`, the `...ForFrame` entry points and
`PixelMeasures(frameIndex)`, while the dataset-wide calls keep reading shared
and top level only.

Networking (DIMSE / DICOMweb) is **out of scope** — see
[gonetdicom](https://github.com/godicom-dev/gonetdicom).

## Deferred (need a concrete use case)

Nothing is deferred. The string-form `DeferSize`, `RegisterTransferSyntax` and
the Supplemental Palette Color LUT Module are implemented; see CHANGELOG.

Do not add a feature without a real consumer. Prefer fixing gaps that block
gonetdicom or an application over expanding the matrix for its own sake.

## Known gaps (lower priority)

- Deeper per-feature parity with the pydicom test suite: the breadth test
  parses every fixture, but a feature's edge cases are only as covered as its
  own test

## Out of scope

| Concern | Where |
|---------|-------|
| DIMSE (C-ECHO, C-STORE, C-FIND, C-MOVE, C-GET, DIMSE-N) | [gonetdicom](https://github.com/godicom-dev/gonetdicom) |
| DICOMweb (WADO-RS / QIDO-RS / STOW-RS) | gonetdicom |
| HTTP servers / PACS integration | gonetdicom |

## Engineering notes

- Prefer Go-idiomatic APIs: typed getters + [`tag`](./tag) constants, not dynamic attribute names.
- Keep dictionaries generated from authoritative sources (`generate_*.py`); do not hand-edit generated tables.
- When behaviour is ambiguous, validate with golden bytes / value-level roundtrips, not “it opens without error”.
- If godicom is blocking a consumer (especially gonetdicom), fix godicom first.

## See also

- [README.md](README.md)
- [CHANGELOG.md](CHANGELOG.md)
- [PARITY.md](PARITY.md) — domain-level coverage vs pydicom (not full parity)
