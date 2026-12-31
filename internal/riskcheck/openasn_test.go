package riskcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCrossScoreCalibration(t *testing.T) {
	// Single-source false positive (e.g. residential ISP: proxycheck=0, scamalytics=50) -> 30 instead of 50.
	if got := combineCrossScores(0, false, 50); got != 30 {
		t.Fatalf("combineCrossScores(0, false, 50) = %d, want 30", got)
	}
	// Both high (80 and 90) -> 86 (still reliably blocked).
	if got := combineCrossScores(80, false, 90); got != 86 {
		t.Fatalf("combineCrossScores(80, false, 90) = %d, want 86", got)
	}
	// Confirmed high-risk proxy from proxycheck (proxy=yes, risk=85) + scamalytics=20 -> keep 85.
	if got := combineCrossScores(85, true, 20); got != 85 {
		t.Fatalf("combineCrossScores(85, true, 20) = %d, want 85", got)
	}
}

func TestProxyCheckBatchParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		_, _ = w.Write([]byte(`{
			"status": "ok",
			"1.1.1.1": {"proxy": "no", "type": "Business", "risk": 0, "isocode": "AU"},
			"2.2.2.2": {"proxy": "yes", "type": "VPN", "risk": 88, "isocode": "US"}
		}`))
	}))
	defer srv.Close()

	p := &proxyCheckProvider{baseURL: srv.URL}
	res, err := p.CheckBatch(context.Background(), srv.Client(), []string{"1.1.1.1", "2.2.2.2"}, "")
	if err != nil {
		t.Fatalf("CheckBatch: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res["1.1.1.1"].Score != 0 || res["1.1.1.1"].CountryCode != "au" {
		t.Fatalf("unexpected 1.1.1.1 result: %+v", res["1.1.1.1"])
	}
	if res["2.2.2.2"].Score != 88 || !res["2.2.2.2"].IsProxy || res["2.2.2.2"].CountryCode != "us" {
		t.Fatalf("unexpected 2.2.2.2 result: %+v", res["2.2.2.2"])
	}
}

func TestMapOpenASNVerdictToTags(t *testing.T) {
	tags, isProxy := mapOpenASNVerdictToTags("residential_isp", false)
	if isProxy || len(tags) != 1 || tags[0] != "residential" {
		t.Fatalf("residential_isp: got tags=%v isProxy=%v", tags, isProxy)
	}
	tags, isProxy = mapOpenASNVerdictToTags("mobile", false)
	if isProxy || len(tags) != 1 || tags[0] != "mobile" {
		t.Fatalf("mobile: got tags=%v isProxy=%v", tags, isProxy)
	}
	tags, isProxy = mapOpenASNVerdictToTags("hosting", false)
	if isProxy || len(tags) != 1 || tags[0] != "datacenter" {
		t.Fatalf("hosting: got tags=%v isProxy=%v", tags, isProxy)
	}
	tags, isProxy = mapOpenASNVerdictToTags("vpn", true)
	if !isProxy || len(tags) != 1 || tags[0] != "proxy" {
		t.Fatalf("vpn: got tags=%v isProxy=%v", tags, isProxy)
	}
}
