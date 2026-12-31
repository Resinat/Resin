package subscription

import (
	"math"
	"strconv"
	"strings"
)

// Userinfo holds provider-reported traffic quota and expiration metadata
// parsed from the standard Subscription-Userinfo HTTP response header.
type Userinfo struct {
	Upload      int64 // uploaded bytes reported by provider (>= 0)
	Download    int64 // downloaded bytes reported by provider (>= 0)
	Total       int64 // total traffic quota in bytes (>= 0; 0 if unspecified)
	Expire      int64 // unix timestamp in seconds (0 if unlimited/unspecified)
	UpdatedAtNs int64 // unix timestamp in nanoseconds when fetched
}

// Clone returns a shallow copy of u, or nil if u is nil.
func (u *Userinfo) Clone() *Userinfo {
	if u == nil {
		return nil
	}
	cp := *u
	return &cp
}

// ParseUserinfoHeader parses a standard Subscription-Userinfo HTTP header value,
// e.g. "upload=12345; download=67890; total=107374182400; expire=1799999999".
//
// Parsing is case-insensitive on keys, tolerates extra whitespace, unknown keys,
// and decimal/scientific-notation numeric values. Returns (nil, false) if no
// recognized non-negative numeric field is present.
func ParseUserinfoHeader(raw string) (*Userinfo, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}

	var ui Userinfo
	matched := false

	// Split by ';' first, and also handle comma-separated or whitespace-separated pairs.
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})

	for _, field := range fields {
		eq := strings.IndexByte(field, '=')
		if eq <= 0 || eq == len(field)-1 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(field[:eq]))
		valStr := strings.TrimSpace(field[eq+1:])
		if valStr == "" {
			continue
		}

		val, ok := parseNonNegativeInt64(valStr)
		if !ok {
			continue
		}

		switch key {
		case "upload":
			ui.Upload = val
			matched = true
		case "download":
			ui.Download = val
			matched = true
		case "total":
			ui.Total = val
			matched = true
		case "expire":
			ui.Expire = val
			matched = true
		}
	}

	if !matched {
		return nil, false
	}
	return &ui, true
}

func parseNonNegativeInt64(raw string) (int64, bool) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n < 0 {
			return 0, false
		}
		return n, true
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > float64(math.MaxInt64) {
		return 0, false
	}
	return int64(f), true
}
