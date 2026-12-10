package godicom

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// encodeStringWithCharsets renders a value for one of the text VRs.
//
// It refuses a Go type the VR has no rendering for instead of formatting it with
// fmt's default verb. That fallback is how a LO element holding []int{1,2}
// reached the file as "[1 2]": the validator downstream could not classify the
// value either, so nothing was reported and the caller's type mistake became
// patient data. A type that implements Stringer is still accepted, because such
// a type has declared its own string form -- but reportInvalidStringValue flags
// it, since that form is not something this package can check.
func encodeStringWithCharsets(elem *Element, charsets []string) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	useCharsets := vrUsesCharacterSet(elem.VR) && needsCharsetEncode(charsets)

	// A multi-valued element is walked through the multiValue interface, so
	// every MultiValue[T] is rendered by the per-value rule below, whatever T
	// the caller happened to pick. The per-type cases this replaces listed the
	// handful of T the decoder produces and refused the rest: a UI element
	// holding MultiValue[UID] and a DA element holding MultiValue[string] were
	// rejected for no reason beyond not being on the list.
	if mv, ok := elem.Value.(multiValue); ok {
		return joinValues(mv.Len(), func(i int) ([]byte, error) {
			part, err := stringPart(elem, mv.item(i), useCharsets, charsets)
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			return part, nil
		})
	}

	// The []T forms hold the same values in a slice rather than in a
	// MultiValue, so they go through the same per-value rule.
	switch v := elem.Value.(type) {
	case []string:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []DA:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []TM:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	case []DT:
		return joinValues(len(v), func(i int) ([]byte, error) {
			return stringPart(elem, v[i], useCharsets, charsets)
		})
	}
	return stringPart(elem, elem.Value, useCharsets, charsets)
}

// stringPart renders one value of a text VR. A value is spelled the same whether
// the element holds one of them or ten, so the scalar and the multi-valued case
// are this one function.
func stringPart(elem *Element, val any, useCharsets bool, charsets []string) ([]byte, error) {
	switch v := val.(type) {
	case string:
		if useCharsets {
			return EncodeBytesWithCharsets(v, charsets), nil
		}
		return []byte(v), nil
	case []byte:
		return v, nil
	case UID:
		return []byte(string(v)), nil
	case PersonName:
		if useCharsets {
			return EncodePersonNameWithCharsets(v, charsets), nil
		}
		return []byte(v.String()), nil
	case DA:
		return []byte(v.String()), nil
	case TM:
		return []byte(v.String()), nil
	case DT:
		return []byte(v.String()), nil
	case DS:
		return []byte(v.String()), nil
	case IS:
		return []byte(v.String()), nil
	case fmt.Stringer:
		if useCharsets {
			return EncodeBytesWithCharsets(v.String(), charsets), nil
		}
		return []byte(v.String()), nil
	}
	return nil, unencodableValue(elem, val)
}

// joinValues renders n values with render and joins them with the backslash
// PS3.5 6.2 uses to separate the values of one element.
func joinValues(n int, render func(int) ([]byte, error)) ([]byte, error) {
	parts := make([][]byte, n)
	for i := 0; i < n; i++ {
		part, err := render(i)
		if err != nil {
			return nil, err
		}
		parts[i] = part
	}
	return bytes.Join(parts, []byte{'\\'}), nil
}

// encodeNumberString renders a DS or IS value.
//
// An integer of any width has a defined integer-string spelling, so it is
// rendered and left to reportInvalidNumberString to judge: an IS holding
// 3000000000 is well-formed but out of the range PS3.5 gives the VR, and that is
// a diagnostic the caller decides about, not an encoding failure. A value with
// no numeric spelling at all is refused here.
//
// Multi-valued elements are walked through the multiValue interface rather than
// one case per MultiValue[T]; the per-type cases this replaced had already
// missed MultiValue[int64] and MultiValue[uint64].
func encodeNumberString(elem *Element) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	if mv, ok := elem.Value.(multiValue); ok {
		parts := make([]string, mv.Len())
		for i := 0; i < mv.Len(); i++ {
			part, err := numberStringPart(elem, mv.item(i))
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			parts[i] = part
		}
		return []byte(strings.Join(parts, "\\")), nil
	}
	part, err := numberStringPart(elem, elem.Value)
	if err != nil {
		return nil, err
	}
	return []byte(part), nil
}

// numberStringPart renders one DS or IS value by its own Go type. DS and IS both
// hold text on the wire, so a string passes through untouched and is measured by
// the validator; every numeric type is spelled the way its VR spells it.
func numberStringPart(elem *Element, val any) (string, error) {
	switch x := val.(type) {
	case string:
		return x, nil
	case int:
		return strconv.FormatInt(int64(x), 10), nil
	case int8:
		return strconv.FormatInt(int64(x), 10), nil
	case int16:
		return strconv.FormatInt(int64(x), 10), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		return formatDecimalString(elem.VR, float64(x))
	case float64:
		return formatDecimalString(elem.VR, x)
	case DS:
		return x.String(), nil
	case IS:
		return x.String(), nil
	}
	return "", unencodableValue(elem, val)
}

// formatDecimalString renders a float for a DS element the way the DS type
// already does, so a value stored as a plain float64 reaches the file
// identically to the same value stored as a DS.
//
// fmt's %g has no length bound, but PS3.5 caps DS at 16 bytes, so %g overran it
// for anything needing more than 16 significant characters: SetFloat with 1.0/3.0
// wrote "0.3333333333333333" (18 bytes), which godicom's own IsValidDS rejects
// and a strict receiver is entitled to refuse. FormatNumberAsDS is the same
// truncation pydicom's format_number_as_ds applies.
//
// A non-finite float has no DS or IS spelling at all -- %g renders it "NaN",
// "+Inf" or "-Inf", none of which is a decimal or integer string -- so it is
// refused rather than written. Refusing is the only honest option: the DS the
// caller asked for does not exist.
//
// Only VRDS gets the DS length and precision rules. A fractional float in an IS
// is invalid too, but it has no correct spelling to fall back on -- rounding it
// would silently change the value -- so it keeps its %g form and is reported to
// WriteOptions.OnDiagnostic, which is where the caller decides between writing
// it and failing. See reportInvalidNumberString.
func formatDecimalString(vr VR, val float64) (string, error) {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return "", fmt.Errorf("%g has no valid %s representation", val, vr)
	}
	if vr != VRDS {
		return fmt.Sprintf("%g", val), nil
	}
	return FormatNumberAsDS(val)
}

// reportInvalidNumberString offers every part of an encoded DS or IS value that
// godicom's own reader would raise a diagnostic on to the write-side hook.
//
// The writer used to hand these to the file with nothing said. A float64 of 1.5
// in an IS was formatted "1.5", which no IS parser accepts. A DS handed in as an
// 18-character string went out at 18 characters, over the 16 PS3.5 allows. An
// int of 3000000000 in an IS is spelled correctly but outside the range PS3.5
// gives the VR.
//
// The value is still written when the hook returns nil, or when there is no hook
// at all, which is what every existing caller gets: a caller round-tripping a
// file it did not create should not be forced to repair values it never chose.
// Returning the diagnostic makes it a write failure instead. This is the same
// three-way choice pydicom spells IGNORE / WARN / RAISE in
// config.settings.writing_validation_mode, without a mode enum: the hook's
// presence and its return value say which one the caller wants.
//
// The parts are split on the value multiplicity backslash, which neither a DS
// nor an IS may contain, and each is checked on its own -- the joined string
// would fail every check for the separator alone. An empty part is not reported:
// PS3.5 allows an absent value in a multi-valued element, and pydicom's
// validators skip it too.
func reportInvalidNumberString(elem *Element, encoded []byte, st *writeState) error {
	if len(encoded) == 0 || (elem.VR != VRDS && elem.VR != VRIS) {
		return nil
	}
	if st != nil && st.valueValidation == ValidationIgnore {
		return nil
	}
	for _, part := range strings.Split(string(encoded), "\\") {
		reason := numberStringReason(elem.VR, part)
		if reason == nil {
			continue
		}
		d := Diagnostic{
			Kind: DiagnosticInvalidValue,
			Tag:  elem.Tag,
			VR:   elem.VR,
			Err:  reason,
		}
		if st != nil && st.valueValidation == ValidationRaise {
			return d
		}
		if err := st.report(d); err != nil {
			return err
		}
	}
	return nil
}

// numberStringReason returns why part is not a valid value for a DS or IS
// element, or nil when it is one. The checks are the ones godicom already
// applies when reading: IsValidDS and IsValidIS for length and spelling, plus
// ISInRange for the range PS3.5 gives an IS but its spelling does not.
func numberStringReason(vr VR, part string) error {
	if part == "" {
		return nil
	}
	if vr == VRDS {
		if IsValidDS(part) {
			return nil
		}
		if len(part) > maxDSLength {
			return fmt.Errorf("%q is %d bytes, over the %d a DS allows", part, len(part), maxDSLength)
		}
		return fmt.Errorf("%q is not a decimal string", part)
	}
	if !IsValidIS(part) {
		if len(part) > maxISLength {
			return fmt.Errorf("%q is %d bytes, over the %d an IS allows", part, len(part), maxISLength)
		}
		return fmt.Errorf("%q is not an integer string", part)
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && !ISInRange(n) {
		return fmt.Errorf("%q is outside [%d, %d], the range an IS allows", part, minISValue, maxISValue)
	}
	return nil
}

// reportInvalidStringValue offers every value of a string-VR element that
// violates PS3.5 Table 6.2-1 to the write-side hook -- wrong length, characters
// the VR does not define, a date that is not a date, a UID with a leading zero
// in a component, a PN with four component groups.
//
// DS and IS are not handled here: they have range rules on top of the spelling
// rules, and reportInvalidNumberString already applies both.
//
// Nothing about the output changes on a nil return, or with no hook set, which
// is what every existing caller gets: a caller re-writing a file it did not
// create must not be forced to repair values it never chose, and godicom's
// promise has always been that a round trip preserves what was read. Returning
// the diagnostic turns it into a failure instead. pydicom spells the same
// three-way choice IGNORE / WARN / RAISE in
// config.settings.writing_validation_mode.
//
// Validation runs on the Go value, not on the encoded bytes: a LO in a
// GB18030-declared dataset would otherwise be measured in the wrong units, and
// counting its characters after encoding is not possible without decoding it
// back with a character set this function is not given.
func reportInvalidStringValue(elem *Element, st *writeState) error {
	if st == nil || elem.Value == nil {
		return nil
	}
	if st.valueValidation == ValidationIgnore {
		return nil
	}
	if !hasValueValidator(elem.VR) {
		return nil
	}

	parts, ok := stringValueParts(elem)
	if !ok {
		return reportUnstringableValue(elem, st)
	}
	for _, part := range parts {
		if err := ValidateValue(elem.VR, part); err != nil {
			var verr *ValueValidationError
			if !errors.As(err, &verr) {
				return err
			}
			d := Diagnostic{
				Kind: DiagnosticInvalidValue,
				Tag:  elem.Tag,
				VR:   elem.VR,
				Err:  verr,
			}
			if st.valueValidation == ValidationRaise {
				return d
			}
			if err := st.report(d); err != nil {
				return err
			}
		}
	}
	return nil
}

// reportUnstringableValue reports a value whose Go type this package has no
// string rendering for, but which an encoder nevertheless accepted. Today that
// is only a caller's own fmt.Stringer, since encodeStringWithCharsets and
// encodePNWithCharsets refuse everything else.
//
// Before this, such a value was encoded and then skipped by the validator,
// silently: stringValueParts could not split it into values, so it was left
// alone. Being unable to check a value is a reason to say so, not a reason to
// say nothing -- the caller is the only one who can decide whether that Stringer
// produces DICOM text.
func reportUnstringableValue(elem *Element, st *writeState) error {
	d := Diagnostic{
		Kind: DiagnosticInvalidValue,
		Tag:  elem.Tag,
		VR:   elem.VR,
		Err:  fmt.Errorf("%T has no string form this package can validate", elem.Value),
	}
	if st.valueValidation == ValidationRaise {
		return d
	}
	return st.report(d)
}

// stringValueParts flattens elem.Value into the individual values PS3.5 lets a
// string VR hold, so each can be measured and pattern-checked on its own. A
// multi-valued element is one element holding several values, and it is the
// values the standard bounds -- a three-valued LO of 60 characters each is
// legal, a single 65-character one is not.
//
// The ok return is false when the value is stored as raw bytes: those carry no
// claim about which VR semantic they follow, and guessing would produce
// diagnostics about a value godicom never interpreted. It is also false for a
// value whose Go type has no text form at all, which is what
// reportUnstringableValue reports.
func stringValueParts(elem *Element) ([]string, bool) {
	if mv, ok := elem.Value.(multiValue); ok {
		return stringsOf(mv)
	}
	switch v := elem.Value.(type) {
	case string:
		if valueAllowsBackslash(elem.VR) {
			return []string{v}, true
		}
		return strings.Split(v, "\\"), true
	case []string:
		return v, true
	case []DA:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	case []TM:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	case []DT:
		return dateTimeParts(len(v), func(i int) string { return v[i].String() }), true
	}
	if part, ok := textPart(elem.Value); ok {
		return []string{part}, true
	}
	return nil, false
}

// textPart returns the text of one value, as the validator measures and
// pattern-checks it. The bool is false for a value with no text form this
// package knows: a number (a US element is not validated as text), a caller's
// own Stringer -- whose text this package cannot vouch for, which is what
// reportUnstringableValue says -- a struct, or a pointer to something else.
func textPart(val any) (string, bool) {
	switch v := val.(type) {
	case string:
		return v, true
	case UID:
		return string(v), true
	case PersonName:
		return v.String(), true
	case DA:
		return v.String(), true
	case TM:
		return v.String(), true
	case DT:
		return v.String(), true
	case DS:
		return v.String(), true
	case IS:
		return v.String(), true
	}
	return "", false
}

// stringsOf returns every value of mv as text, and false for an item whose text
// this package cannot vouch for (see textPart).
//
// It is the multi-value half of stringValueParts, and the character-set reader
// uses it too: both ask "what do these values say", and both need the same
// answer for a PersonName, a UID or a plain string.
func stringsOf(mv multiValue) ([]string, bool) {
	out := make([]string, mv.Len())
	for i := range out {
		part, ok := textPart(mv.item(i))
		if !ok {
			return nil, false
		}
		out[i] = part
	}
	return out, true
}

// dateTimeParts collects the spelled forms of a multi-valued DA, TM or DT slice.
func dateTimeParts(n int, at func(int) string) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = at(i)
	}
	return out
}

// encodePNWithCharsets renders a Person Name value. Like
// encodeStringWithCharsets it refuses an unrenderable Go type rather than
// formatting it: a PN element holding an int used to reach the file as "42",
// which reads back as a patient name nobody wrote.
func encodePNWithCharsets(elem *Element, charsets []string) ([]byte, error) {
	if elem.Value == nil {
		return nil, nil
	}
	useCharsets := needsCharsetEncode(charsets)
	// Same rule as the other text VRs: one MultiValue[T], walked through the
	// interface, so MultiValue[string] encodes like MultiValue[PersonName].
	if mv, ok := elem.Value.(multiValue); ok {
		return joinValues(mv.Len(), func(i int) ([]byte, error) {
			part, err := pnPart(elem, mv.item(i), useCharsets, charsets)
			if err != nil {
				return nil, fmt.Errorf("godicom: %s %s value %d: %w", elem.Tag, elem.VR, i, err)
			}
			return part, nil
		})
	}
	return pnPart(elem, elem.Value, useCharsets, charsets)
}

// pnPart renders one Person Name value.
func pnPart(elem *Element, val any, useCharsets bool, charsets []string) ([]byte, error) {
	switch v := val.(type) {
	case PersonName:
		if useCharsets {
			return EncodePersonNameWithCharsets(v, charsets), nil
		}
		return []byte(v.String()), nil
	case string:
		if useCharsets {
			return EncodeBytesWithCharsets(v, charsets), nil
		}
		return []byte(v), nil
	case []byte:
		// Already-encoded PN bytes (mirrors pydicom write_PN raw path).
		return v, nil
	}
	return nil, unencodableValue(elem, val)
}
