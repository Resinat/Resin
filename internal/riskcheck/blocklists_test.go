package riskcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseBlocklistLine(t *testing.T) {
	cases := []struct {
		line     string
		wantIP   string
		wantCIDR string
		wantOK   bool
	}{
		{"# comment", "", "", false},
		{"; spamhaus header", "", "", false},
		{"1.2.3.0/24 ; SBL12345", "", "1.2.3.0/24", true},
		{"5.6.7.8\t4", "5.6.7.8", "", true},
		{"http://9.10.11.12:8080", "9.10.11.12", "", true},
		{"socks5://13.14.15.16:1080", "13.14.15.16", "", true},
		{"17.18.19.20:3128", "17.18.19.20", "", true},
		{"21.22.23.24/32", "21.22.23.24", "", true},
	}
	for _, tc := range cases {
		addr, pfx, ok := parseBlocklistLine(tc.line)
		if ok != tc.wantOK {
			t.Fatalf("line %q: ok=%v want=%v", tc.line, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if tc.wantIP != "" && addr.String() != tc.wantIP {
			t.Fatalf("line %q: ip=%q want=%q", tc.line, addr.String(), tc.wantIP)
		}
		if tc.wantCIDR != "" && pfx.String() != tc.wantCIDR {
			t.Fatalf("line %q: cidr=%q want=%q", tc.line, pfx.String(), tc.wantCIDR)
		}
	}
}

func TestBlocklistEngineMatchAndScoring(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drop":
			_, _ = w.Write([]byte("; Spamhaus DROP\n203.0.113.0/24 ; SBL1\n"))
		case "/proxifly":
			_, _ = w.Write([]byte("http://203.0.113.42:8080\nsocks5://198.51.100.7:1080\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eng := newBlocklistEngine([]blocklistFeed{
		{Name: "Spamhaus DROP", URL: srv.URL + "/drop", BaseScore: 90, MaxEntries: 100},
		{Name: "proxifly", URL: srv.URL + "/proxifly", BaseScore: 80, IsProxy: true, MaxEntries: 100},
	}, time.Hour, time.Minute)

	// Hit both feeds -> score 100, isProxy true
	hits, score, isProxy, err := eng.Match(context.Background(), srv.Client(), "203.0.113.42")
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(hits) != 2 || score != 100 || !isProxy {
		t.Fatalf("got hits=%v score=%d isProxy=%v", hits, score, isProxy)
	}

	// Hit only proxifly -> score 80, isProxy true
	hits, score, isProxy, err = eng.Match(context.Background(), srv.Client(), "198.51.100.7")
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(hits) != 1 || hits[0] != "proxifly" || score != 80 || !isProxy {
		t.Fatalf("got hits=%v score=%d isProxy=%v", hits, score, isProxy)
	}

	// Clean IP -> 0 hits, score 0
	hits, score, isProxy, err = eng.Match(context.Background(), srv.Client(), "8.8.8.8")
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(hits) != 0 || score != 0 || isProxy {
		t.Fatalf("got hits=%v score=%d isProxy=%v", hits, score, isProxy)
	}

	// Verify disk persistence & reload across restarts.
	cacheFile := t.TempDir() + "/open-blocklists-cache.json.gz"
	eng.SetCachePath(cacheFile)
	if _, err := eng.ForceRefresh(context.Background(), srv.Client()); err != nil {
		t.Fatalf("ForceRefresh: %v", err)
	}

	eng2 := newBlocklistEngine(eng.feeds, time.Hour, time.Minute)
	eng2.SetCachePath(cacheFile)
	if err := eng2.LoadFromDisk(); err != nil {
		t.Fatalf("LoadFromDisk: %v", err)
	}
	st := eng2.Status()
	if !st.Loaded || st.LoadedFeeds != 2 || st.IPCount != 2 || st.CIDRCount != 1 {
		t.Fatalf("unexpected reloaded status: %+v", st)
	}
	hits2, score2, isProxy2, err := eng2.Match(context.Background(), srv.Client(), "203.0.113.42")
	if err != nil || len(hits2) != 2 || score2 != 100 || !isProxy2 {
		t.Fatalf("reloaded Match failed: hits=%v score=%d isProxy=%v err=%v", hits2, score2, isProxy2, err)
	}
}
