package subscription

import (
	"encoding/json"
	"testing"
)

func TestParseUserinfoHeader(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"", "null"},
		{"foo=1; upload=-2; download=NaN; total=Inf; expire=-1", "null"},
		{"upload=0; download=200; total=1000; expire=1893456000", `{"upload":0,"download":200,"total":1000,"expire":"2030-01-01T00:00:00Z"}`},
		{"Upload = 1.5e3, DOWNLOAD=2048.5 Total=107374182400; Expire=0", `{"upload":1500,"download":2048,"total":107374182400,"never_expires":true}`},
		{"total=1000; download=bad", `{"total":1000}`},
		{"upload= download=0 expire=-1", `{"download":0}`},
		{"expire=1893456000", `{"expire":"2030-01-01T00:00:00Z"}`},
		{"upload=9223372036854775808; total=9.3e18; expire=1893456000000", "null"},
	} {
		got, err := json.Marshal(ParseUserinfoHeader(tc.raw))
		if err != nil || string(got) != tc.want {
			t.Errorf("header %q: got %s, %v; want %s", tc.raw, got, err, tc.want)
		}
	}
}
