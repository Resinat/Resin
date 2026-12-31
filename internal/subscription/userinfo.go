package subscription

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Userinfo is an immutable snapshot of the provider's Subscription-Userinfo
// header. A missing counter is unknown, even when another counter is zero.
type Userinfo struct {
	Upload       *int64     `json:"upload,omitempty"`
	Download     *int64     `json:"download,omitempty"`
	Total        *int64     `json:"total,omitempty"`
	Expire       *time.Time `json:"expire,omitempty"`
	NeverExpires bool       `json:"never_expires,omitempty"`
}

var userinfoField = regexp.MustCompile(`(?i)(?:^|[;,\s])(upload|download|total|expire)\s*=\s*([+.\d][^;,\s]*)`)

func ParseUserinfoHeader(raw string) *Userinfo {
	if raw == "" {
		return nil
	}
	var info Userinfo
	for _, field := range userinfoField.FindAllStringSubmatch(raw, -1) {
		value := field[2]
		if strings.EqualFold(field[1], "expire") {
			// Only an explicit zero timestamp means unlimited. Keep dates
			// within the year range supported by RFC 3339 and JSON.
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil || seconds < 0 || seconds > 253402300799 {
				continue
			}
			info.Expire, info.NeverExpires = nil, seconds == 0
			if seconds > 0 {
				expiry := time.Unix(seconds, 0).UTC()
				info.Expire = &expiry
			}
			continue
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			// Some providers send decimal or scientific notation for bytes.
			f, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(f) || f < 0 || f >= 1<<63 {
				continue
			}
			n = int64(f)
		}
		if n < 0 {
			continue
		}
		switch strings.ToLower(field[1]) {
		case "upload":
			info.Upload = &n
		case "download":
			info.Download = &n
		case "total":
			info.Total = &n
		}
	}
	if info == (Userinfo{}) {
		return nil
	}
	return &info
}
