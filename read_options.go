package godicom

import "log/slog"

// ElementAction is what a read should do with an element whose header has just
// been decoded, returned by ReadOptions.OnElement. Its zero value keeps the
// element, so a hook that falls off the end of its own logic parses the file the
// way godicom always has.
type ElementAction int

const (
	// ElementKeep parses the value and stores the element. This is the zero
	// value, and what every element gets when no hook is set.
	ElementKeep ElementAction = iota

	// ElementSkip advances past the value without decoding or allocating it, and
	// stores nothing. The parse continues with the next element.
	//
	// Skipping is not the same as deferring: a deferred element keeps its place
	// in the dataset and loads its value on Get, while a skipped one is not in
	// the dataset at all.
	ElementSkip

	// ElementStop abandons the parse at this element, which is not stored, and
	// returns what was read before it. The rest of the stream is never touched.
	ElementStop
)

// ReadOptions configures [Read] and [ReadFile]. The zero value reads a
// conforming file in full: it stops at nothing, defers nothing by size, and
// validates values only when ValueValidation says to.
type ReadOptions struct {
	// DeferSize is the value length above which an element's value stays on
	// the source until it is read. DeferSizeText spells the same threshold the
	// way pydicom also accepts, "2 kB", and takes precedence when set.
	DeferSize        uint32
	DeferSizeText    string
	StopBeforePixels bool
	Force            bool
	SpecificTags     []Tag
	// Hooks carries the ResolveVR and ConvertValue callbacks pydicom spells
	// "raw_element_vr" and "raw_element_value", per read rather than on a
	// process-global singleton. Both are middleware: each receives the function
	// godicom would otherwise call, and calls it when it wants the default.
	// FixSeparatorValue and RetryValue build the two fix-ups pydicom ships.
	//
	//	A bad separator in the DS and IS values of a device's files:
	//		opts.Hooks = &godicom.Hooks{ConvertValue: godicom.FixSeparatorValue(":", godicom.VRDS, godicom.VRIS)}
	//
	//	A file whose DS elements hold binary US data:
	//		opts.Hooks = &godicom.Hooks{ConvertValue: godicom.RetryValue(map[godicom.VR][]godicom.VR{godicom.VRDS: {godicom.VRUS, godicom.VRSS}})}
	//
	// ResolveVR fires when the encoding did not name a VR -- implicit VR, or
	// explicit VR bytes that are not letters -- and not for the elements whose
	// VR the wire carried. ConvertValue fires for every element converted
	// during the read, but not on a deferred reload, which keeps the
	// historical fallback so a reload never behaves differently from the
	// original read.
	Hooks *Hooks
	// ValueValidation is pydicom's reading_validation_mode, opt-in: the
	// zero value is the quiet path godicom has always run, where values are
	// never checked against PS3.5 Table 6.2-1 on the way in. ValidationWarn
	// offers every value a text VR cannot hold -- a DA that is not a date, a
	// UI with a leading zero in a component, a PN with five component groups
	// -- to OnDiagnostic as DiagnosticInvalidValue, named element, offset and
	// reason, and keeps the value when the hook returns nil. ValidationRaise
	// fails the read with the first such diagnostic, hook or no hook, the
	// way pydicom's RAISE raises out of dcmread:
	//
	//	ds, err := godicom.ReadFile("ct.dcm", &godicom.ReadOptions{
	//		ValueValidation: godicom.ValidationRaise,
	//	})
	//
	// Only the text VRs are checked -- the numeric and byte VRs cannot be
	// wrong in Go the way they can in Python -- and the same Diagnostic kind
	// the writer reports is reported here, with an Offset, since on this side
	// the element has a position in the file. A deferred reload, which runs
	// after the read returned, keeps the historical fallback.
	ValueValidation ValidationMode
	// OnElement decides, per element, whether to parse its value, step over it,
	// or stop reading -- the whole point being that a caller who wants seven index
	// tags out of a 200 MB file should not pay to decode the other 199:
	//
	//	want := map[godicom.Tag]bool{tag.PatientID: true, tag.StudyInstanceUID: true}
	//	ds, err := godicom.ReadFile("ct.dcm", &godicom.ReadOptions{
	//		OnElement: func(h godicom.RawDataElement, path []godicom.PathStep) godicom.ElementAction {
	//			if len(path) > 0 || want[h.Tag] {
	//				return godicom.ElementKeep
	//			}
	//			return godicom.ElementSkip
	//		},
	//	})
	//
	// It is called once per element, after the header is decoded and before the
	// value is read, so h carries the Tag, the VR in effect, the declared Length
	// and the ValueTell the value would start at -- but not the value itself,
	// which is the saving. h.Value is always nil.
	//
	// path names the enclosing sequences and the item of each, outermost first,
	// and is nil at the top level. The hook is called at every depth, so an
	// oversized nested sequence can be stepped over element by element; the
	// example above keeps everything inside a sequence it decided to parse.
	//
	// path is the reader's own slice and is only valid for the duration of the
	// call -- the reader overwrites it as it descends and returns. Copy it to keep
	// it. It is not copied for you because the hook is called once per element and
	// most hooks only read it.
	//
	// The skipping is real on a seekable source, where the value bytes are never
	// read. On a non-seekable reader godicom has already buffered the stream, so
	// skipping saves the decode and the allocation but not the I/O.
	//
	// Two elements are exempt and never offered: group 0x0002, which is the File
	// Meta the transfer syntax is read from, and (0008,0005) Specific Character
	// Set, which decides how every text value after it is decoded. Skipping
	// either would change what the rest of the file means rather than merely how
	// much of it is kept.
	//
	// StopBeforePixels and SpecificTags are the two hooks godicom shipped before
	// this one and are implemented on top of it. A hook set here runs after them,
	// and can only narrow what they kept: an element they skipped is already gone.
	OnElement func(RawDataElement, []PathStep) ElementAction
	// Logger overrides the call-scoped slog logger for this read.
	// When nil, LoggerFromContext / DefaultLogger is used.
	Logger *slog.Logger
	// OnDiagnostic observes parse anomalies the reader would otherwise recover
	// from silently, such as a file that ends inside an element. Returning nil
	// keeps the old behaviour (stop parsing, return what was read); returning a
	// non-nil error fails the read with it, so
	//
	//	OnDiagnostic: func(d Diagnostic) error { return d }
	//
	// rejects anything a strict parser would reject.
	//
	// It is also called after the read returns, when a deferred value fails to
	// load. Deferred loads are triggered by Dataset.Get, so a hook must be safe
	// to call from wherever the dataset is used.
	OnDiagnostic func(Diagnostic) error
	// MaxInvalidCharacterDataDiagnostics caps how many
	// DiagnosticInvalidCharacterData the reader reports element by element for a
	// single dataset. Once the cap is reached the reader stops reporting them
	// individually and, when the dataset finishes, reports one more carrying the
	// count in Diagnostic.Count and the tag, offset and path of the first element
	// it stands for.
	//
	// Zero means DefaultMaxInvalidCharacterDataDiagnostics, which is eight. A
	// negative value removes the cap and reports every element, for a caller
	// building a per-element report rather than a summary. The option only
	// changes how much is reported: what gets parsed, and what a value holds,
	// is the same either way.
	MaxInvalidCharacterDataDiagnostics int
	// ReportNonASCIIUnderDefaultCharset makes the reader report a text value
	// whose bytes leave the default repertoire -- 0x00-0x7F, which is what
	// ISO_IR 6 declares and what an absent (0008,0005) implies -- through
	// DiagnosticMisdeclaredCharacterSet, once per dataset.
	//
	// This is off by default on purpose. The bytes it catches are two
	// populations: text from older Chinese and Japanese equipment, which ships a
	// national encoding without declaring it and reads as mojibake today, and
	// Latin-1 free text that has been archived unremarked for twenty years. There
	// is no way to tell them apart from the bytes, so a reader that reported them
	// by default would start failing studies that read exactly as they always
	// did under any hook that rejects diagnostics.
	//
	//	A scan that wants to find these files, without changing what it stores:
	//	opts := &ReadOptions{ReportNonASCIIUnderDefaultCharset: true,
	//		OnDiagnostic: func(d Diagnostic) error {
	//			if d.Kind == DiagnosticMisdeclaredCharacterSet {
	//				log.Println(d) // names the element and how many bytes are above 0x7F
	//			}
	//			return nil
	//		}}
	//
	// The reporting is not the repair: Dataset.ReinterpretCharacterSet decodes the
	// same bytes under the set the caller names, whether or not this was on.
	ReportNonASCIIUnderDefaultCharset bool
	// Dictionary resolves tags to their data dictionary entries for this read.
	// When nil, Standard is used.
	//
	// It changes what an element means, not merely how it is described. An
	// implicit VR file carries no VRs, so every element's VR is whatever the
	// dictionary says it is -- and for a private element that answer depends on
	// the vendor. Compose rather than replace, or the standard elements lose
	// their VRs too:
	//
	//	vendor := godicom.NewPrivateDictionary()
	//	if err := vendor.Add("ACME 3.2", tag, godicom.VRUS, "Some Number"); err != nil {
	//		return err
	//	}
	//	ds, err := godicom.ReadFile("ct.dcm", &godicom.ReadOptions{
	//		Dictionary: godicom.NewDictionary(vendor, godicom.Standard()),
	//	})
	//
	// The dictionary is retained by the dataset that comes back, because a
	// deferred value is decoded on Get, long after the read returned, and has to
	// resolve to the VR it was first read under.
	//
	// This is a read option and has no counterpart on the way out. The write path
	// resolves an ambiguous VR from the dataset's own values -- Pixel
	// Representation decides between US and SS -- and never asks the dictionary,
	// so a WriteOptions field would have nothing to do. The typed setters
	// (SetString, SetInt, ...) resolve against PS3.6 too: they take the tag alone,
	// and a caller with a vendor's element to store passes the VR explicitly
	// through Set(NewDataElement(tag, vr, value)).
	Dictionary Dictionary
}

func readDictionary(opts *ReadOptions) Dictionary {
	if opts == nil {
		return nil
	}
	return opts.Dictionary
}

func diagnosticHook(opts *ReadOptions) func(Diagnostic) error {
	if opts == nil {
		return nil
	}
	return opts.OnDiagnostic
}

// invalidCharLimitFrom carries ReadOptions.MaxInvalidCharacterDataDiagnostics
// into a parse unchanged, including its zero value: the reader resolves zero to
// DefaultMaxInvalidCharacterDataDiagnostics when it counts, so the zero value of
// readContext behaves the same as the default option.
func invalidCharLimitFrom(opts *ReadOptions) int {
	if opts == nil {
		return 0
	}
	return opts.MaxInvalidCharacterDataDiagnostics
}

func reportsDefaultCharset(opts *ReadOptions) bool {
	return opts != nil && opts.ReportNonASCIIUnderDefaultCharset
}

func readDeferSize(opts *ReadOptions) uint32 {
	if opts == nil {
		return 0
	}
	if opts.DeferSizeText != "" {
		n, err := ParseSize(opts.DeferSizeText)
		if err != nil {
			// validateDeferSize refused this before the parse started.
			return 0
		}
		return n
	}
	return opts.DeferSize
}

// validateDeferSize rejects a DeferSizeText that cannot be parsed before the
// read starts, since the parse itself has no way to report the error.
func validateDeferSize(opts *ReadOptions) error {
	if opts == nil || opts.DeferSizeText == "" {
		return nil
	}
	_, err := ParseSize(opts.DeferSizeText)
	return err
}
