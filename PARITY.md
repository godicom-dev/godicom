# godicom ↔ pydicom parity audit

Snapshot of **main** against the `pydicom/` submodule. The latest tag is
**v0.43.0**, and it matches main.

This is a **coverage map**, not a claim of full parity.

| Scale | Count |
|-------|------:|
| pydicom `def test_` | 2334 |
| godicom `Test*` funcs | 1283 |

A "covered" row is a claim about behaviour, not about this table being read as
truth: the row should name the test that would fail if the behaviour regressed.
When the two disagree, the test wins and this file is wrong.

## Verdict

**Main production path is solid enough** for Part 10 read/write, Dataset
access, common pixel decode, pixel encode (native, RLE, Deflated, JPEG,
JPEG-LS, JPEG 2000, HTJ2K), DICOM JSON, and DIMSE/DICOMweb payload bytes
(what [gonetdicom](https://github.com/godicom-dev/gonetdicom) needs).

**It is not full pydicom parity.** Whole domains are missing, and overlapping
areas are thinner on edge fixtures.

## Domain map

| Domain | Status | pydicom | godicom | Note |
|--------|--------|---------|---------|------|
| Tag / standard dictionary | solid | tag, datadict | `tag/` + generated dict | Keyword constants + lookup |
| Private dictionary | solid | `_private_dict` | `Dictionary`, `NewPrivateDictionary`, `PrivateBlock` | Per-read dictionary; blocks reserve a creator |
| UID dictionary | solid | uid, `_uid_dict` | `uid/` | 494 generated constants |
| GenerateUID / register TS | **complete** | `generate_uid`, `register_transfer_syntax` | `uid.GenerateUID` (+ options), `uid.RegisterTransferSyntax` (re-exported by the root package) | A private transfer syntax is registered into the table at run time; see CHANGELOG |
| VR / valuerep | partial | valuerep (~117) | DA/TM/DT/DS/IS/PN | Not full valuerep surface |
| Values conversion | partial | values (~28) | `values.go` | Main paths; thinner edges |
| DataElement | partial | dataelem (~123) | `element.go` + `RawDataElement` | Diagnostics via `OnDiagnostic`, not a mode enum. An explicit UN stays UN unless `ReadOptions.Hooks` supplies a `ResolveVR`; pydicom replaces a public tag's UN with the dictionary VR by default (`config.replace_un_with_known_vr`) |
| Dataset / FileDataset | partial | dataset (~205) | Get*/Set*/Walk/Clone/… | Typed setters; no dynamic attrs (by design). `DecodeDatasetStrict` and its three siblings fail on a truncated value or header (pydicom raises `EOFError` / `IncompleteRead`); the four tolerant entry points keep stopping and returning what was parsed |
| Sequence / MultiValue | solid | sequence, multival | present | Core ops |
| Charset / Unicode | partial | charset (~34) | `charset.go` | Every defined term in pydicom's `python_encoding` (33), incl. GB18030 / GBK / ISO_IR 192 + the CP1234 Chinese terms, plus BIG5; unknown or private terms and invalid byte sequences are reported via `OnDiagnostic` (pydicom: warn + RAISE). Known gaps: IR 159 decodes as JIS X 0208 because x/text has no ISO-2022-JP-2; IR 58 keeps HZGB2312 until the decoder strips the ESC$)A prefix (pydicom fails there too); IR 166 uses Windows-874 rather than TIS-620; `ISO_IR 6` is `encoding.Nop` rather than Latin-1, so high bytes stay undecoded instead of becoming U+0080..U+00FF. A file that declares `ISO_IR 6` and ships national bytes is silent unless `ReadOptions.ReportNonASCIIUnderDefaultCharset` is set, which reports it once per dataset as `DiagnosticMisdeclaredCharacterSet` (pydicom cannot detect it at all, since Latin-1 never fails and its writer turns the name into `?`); `Dataset.ReinterpretCharacterSet` decodes such a value under the declared set, and the writer refuses a plain `(0008,0005)` change that would re-encode the raw bytes into U+FFFD. Not full `chr*` fixture suite; Chinese has four fixtures of its own (`chrGB18030*.dcm`, written by pydicom and regenerable with `scripts/gen-charset-fixtures.py`) covering a four-byte character, all three PN component groups, a multi-valued PN, and undecodable bytes |
| File reader | solid | filereader (~110) | `Read` / `ReadFile` / `ReadBytes` | Seekable skip; deferred values use `io.ReaderAt`; `OnElement` keep / skip / stop; no string `DeferSize` |
| File writer | partial | filewriter (~168) | `WriteFile` / `SaveAs` | Key roundtrips; not full suite |
| Dataset / Part 10 bytes API | solid | (app helpers) | Encode/Decode, EncodeFile/ReadBytes | Network payload path |
| Encapsulation | **complete** | encaps (~164) | `encaps/` | BOT/EOT/frames, `GetFrameFrom` for one frame out of an `io.ReaderAt` (pydicom's `pixel_data_reader` parameter), and the write side: `EncapsulateBuffer` / `EncapsulateExtendedBuffer` / `EncapsulatedBuffer` (an `io.ReadSeeker` over the encapsulated value, so frames in buffers need not be in memory together), plus `ItemizeFrame` / `ParseFragments`. godicom's writer takes value bytes, so the buffer is read out rather than handed to the writer as a stream; the bytes are pydicom's |
| Pixel decode | partial | pixels+handlers (~900) | native/RLE/JPEG/JLS/J2K/HTJ2K | Common TS; fixture depth << |
| Pixel encode | partial | encoders | native/RLE/Deflated/JPEG/JLS/J2K/HTJ2K | |
| Pixel processing | partial | processing.py | Modality/VOI/YBR/planar, `PixelArray`, `DisplayFrame`, `ApplyColorLUT` | Explicit; not auto in PixelBytes. Enhanced multi-frame functional groups (`(5200,9229)`, `(5200,9230)`) are read with per-frame → shared → top-level precedence by `DisplayFrame`, the `...ForFrame` variants and `PixelMeasures(frameIndex)`; the dataset-wide entry points see shared/top-level only. The Supplemental Palette Color LUT Module (PS3.3 C.7.6.19) is applied; see CHANGELOG |
| DICOM JSON | solid | jsonrep (~30) | `dicomjson/` | Main Model + BulkDataURI |
| File-set / DICOMDIR | **complete** | fileset (~124) | `OpenFileSet` (orphans re-filed by default), record tree, `Find`, `DirectoryRecords`, `WriteDICOMDIR`/`EncodeDICOMDIR` (layout byte-identical to pydicom), `NewFileSet`/`Add`/`AddCustom`/`Remove`/`Save`/`CopyTo` | staging semantics differ by design: `Remove` keeps the file, `Save` will not change roots |
| SR / codes | **complete** | sr/ (codedict 348, coding 65 + 88k lines of generated data) | `sr/`: `Code` (+`Equal`), `Scheme`/`CID`/`NewCollection`, `Collection.Dir`/`Lookup`/`Concepts`/`ContainsCode`/`String`, `Codes()` | pydicom reaches a code as an attribute (`codes.SCT.Lung`), which Go has no room for: it is `sr.Scheme("SCT").Lookup("Lung")`. A `Code` is not a map key, because Go's `==` cannot apply the SRT/SCT equivalence that makes two codes one concept -- `Code.Equal` is the comparison. Everything else, data included, is pydicom's: all 45766 (collection, keyword, code) triples agree with 3.1.0.dev0, and `Collection.String()` is its `str()` for 1360 of 1361 collections (CID8134 raises in pydicom) |
| Overlays | **partial** | overlays/ | `OverlayArray` | 1-bit `(60xx,3000)`; not bits embedded in pixel data |
| Waveforms | **complete** | waveforms/ (numpy_handler 216) | `waveforms/`: `MultiplexArray`/`Multiplexes` (+`WithChannelSensitivity`, `RawAt`/`At`/`Sample`) | pydicom reaches the handler as `pydicom.waveforms.numpy_handler` when numpy is installed; here it is one pure Go package. The raw samples come back as exact integers (`RawAt`), corrected ones as float64. Waveform Data is read little endian, which is what pydicom's hardcoded dtypes do even for a big endian file |
| Config / hooks | **complete** | config, hooks | slog + `OnDiagnostic` | The raw element hooks are `ReadOptions.Hooks` middleware (`ResolveVR` / `ConvertValue`, with `FixSeparatorValue` / `RetryValue`), per read rather than pydicom 3.0's global singleton. The validation-mode enum is `ReadOptions.ValueValidation` / `WriteOptions.ValueValidation`; on a read the zero value does what pydicom's `dcmread` does (nothing -- its mode governs the `DataElement` a caller constructs afterwards), and on a write it is the check-and-offer the `OnDiagnostic` hook's return value already spelled, with `Ignore` and `Raise` added |
| CLI | partial | cli (~17) | show/read/readcopy | Minimal |
| Networking | out of scope | → pynetdicom | → gonetdicom | Separate library |

## Transfer syntax

| | Read | Write / pixel encode |
|--|------|----------------------|
| Native Explicit/Implicit LE/BE | yes | yes (dataset) |
| Deflated Explicit VR LE | yes | yes |
| RLE Lossless | yes | yes |
| JPEG Baseline / Extended / Lossless | yes | yes |
| JPEG-LS | yes | yes |
| JPEG 2000 | yes | yes |
| HTJ2K | yes | yes (.201–.203) |

## Suggested next cuts (only with a consumer)

| Priority | Item | Why |
|----------|------|-----|
| P2 | Thicker writer/charset fixtures | Confidence, not new APIs |
| P3 | — | File-sets, SR codes, waveforms and overlay planes are in |
| done | `uid.GenerateUID` | SCU / store paths invent SOP Instance UIDs |
| done | `Read` streaming / seekable skip | Large studies without full RAM |
| done | `ReadOptions.OnElement` | Per-element keep / skip / stop, since v0.31.0 |

## Method

- Inventory: `pydicom/src/pydicom` modules. The parenthetical pydicom counts in the domain map are the 2026-07-18 pass and were not re-counted. `pydicom/tests` `def test_` was re-counted on 2026-10-20 (2334).
- Module coverage is machine-checked by `TestParityLedgerNamesEveryPydicomModule`: every module under `pydicom/src/pydicom` must be named in the domain map or classified in that test's `ignoredPydicomModules` with a reason. A new module in an upgraded submodule fails the test instead of leaving a domain unclassified. Test-file coverage is not mapped one-to-one — this file is a domain map, not a test table.
- Probe: godicom non-test `.go` for APIs / packages, `Test*` funcs (1283, re-counted 2026-12-13; the 2026-10-20 pass said 619 and the table above said 1171 — both were stale), and `uid/generated.go` constants (494). The old "~698 passed" figure was a `go test` run at v0.23.0 and is not repeated here.
- Tag-name hits (`OverlayData`, `WaveformData`, `CodeValue`) are **not**
  treated as implementations.

## Validation

Three machines keep this file honest, all checked in:

- `TestParityLedgerNamesEveryPydicomModule` (see Method) fails when a pydicom
  module is neither in the domain map nor classified with a reason.
- `TestDifferentialPydicomDecode` dumps every `.dcm` under
  `pydicom/src/pydicom/data` with pydicom and with godicom into the same
  canonical form — tag, VR, value, sequences nested, binary values hashed,
  FL/FD as IEEE-754 bits — and fails on any element where the two disagree. It
  needs a Python with pydicom (`PYDICOM_PYTHON`, or the venv gonetdicom's
  interop tests create) and skips without one.
- `TestDifferentialPydicomWrite` reads each fixture, re-encodes it in each
  native transfer syntax — implicit little endian, explicit little endian,
  explicit big endian and deflated — and hands both writers' bytes to the same
  reader: pydicom's dump of godicom's bytes must equal its dump of its own,
  and godicom's dump of pydicom's bytes must equal its dump of its own. It
  skips compressed transfer syntaxes (transcoding an encapsulated pixel value
  to a native one is not the writers' job here), drops `(gggg,0000)` group
  lengths, which carry no data, and records one fixture's odd-length UN value
  as a writer-policy difference: godicom pads it as PS3.5 6.2 requires while
  pydicom re-emits the odd length it read.

The differential test's allowlist is the record of the differences that are
policy, not bugs: pydicom replaces an explicit UN on a public tag with the
dictionary VR by default and applies its built-in private dictionaries, while
godicom keeps the file's UN unless a `ResolveVR` hook supplies another and
reads private dictionaries per call; and two fixtures are truncated on
purpose, where godicom's tolerant read stops at the truncation and pydicom
returns whatever it could.

See also [TODO.md](TODO.md) and [README.md](README.md).
