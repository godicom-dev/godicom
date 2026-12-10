package godicom

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// sizeUnitFactors are pydicom's misc._size_factors: the decimal spellings are
// powers of 1000, the binary spellings powers of 1024.
var sizeUnitFactors = map[string]float64{
	"kb":  1000,
	"mb":  1000 * 1000,
	"gb":  1000 * 1000 * 1000,
	"kib": 1024,
	"mib": 1024 * 1024,
	"gib": 1024 * 1024 * 1024,
}

// sizePattern is the shape pydicom's groupby split accepts: a number, an
// optional gap, and a unit. A fraction has to carry a unit; a bare integer
// may stand alone.
var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]*)$`)

// ParseSize turns a size such as "2 kB" into a byte count, mirroring
// pydicom's misc.size_in_bytes for the string form of defer_size.
//
// A bare integer string is bytes. With a unit, a fraction is allowed: the
// units are kb, mb and gb (powers of 1000) and kib, mib and gib (powers of
// 1024), case-insensitively. The result is truncated to the byte count and
// must fit the uint32 a read option holds.
func ParseSize(s string) (uint32, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("godicom: empty size")
	}
	if n, err := strconv.ParseUint(s, 10, 32); err == nil {
		return uint32(n), nil
	}

	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("godicom: unable to parse size %q", s)
	}
	value, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("godicom: unable to parse size %q: %w", s, err)
	}
	unit := strings.ToLower(m[2])
	if unit == "" {
		return 0, fmt.Errorf("godicom: unable to parse size %q: a value without a unit must be a 32-bit integer", s)
	}
	factor, ok := sizeUnitFactors[unit]
	if !ok {
		return 0, fmt.Errorf("godicom: unable to parse size %q: unknown unit %q", s, m[2])
	}
	bytes := value * factor
	if bytes > float64(^uint32(0)) {
		return 0, fmt.Errorf("godicom: size %q does not fit a 32-bit byte count", s)
	}
	return uint32(bytes), nil
}
