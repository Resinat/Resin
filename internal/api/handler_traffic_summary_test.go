package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/metrics"
	"github.com/Resinat/Resin/internal/proxy"
)

type stubRuntimeStatsWithSubs struct {
	testPlatformStats
	testNodeLatencyProvider
	subs map[string]bool
}

func (s *stubRuntimeStatsWithSubs) SubscriptionExists(subID string) bool {
	return s.subs[subID]
}

func TestMetricsHandlers_TrafficSummaryAndSubscriptionHistory(t *testing.T) {
	repo, err := metrics.NewMetricsRepo(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatalf("NewMetricsRepo: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	stats := &stubRuntimeStatsWithSubs{
		testPlatformStats: testPlatformStats{
			platforms: map[string]struct{}{"plat-1": {}},
		},
		subs: map[string]bool{"sub-1": true},
	}
	mgr := metrics.NewManager(metrics.ManagerConfig{
		Repo:          repo,
		BucketSeconds: 3600,
		RuntimeStats:  stats,
	})

	mgr.OnAttributedTrafficDelta(512, 256, proxy.TrafficAttribution{
		PlatformID:      "plat-1",
		SubscriptionIDs: []string{"sub-1"},
	})

	// 1. GET /api/v1/metrics/history/traffic?subscription_id=sub-1
	now := time.Now().UTC()
	from := url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339Nano))
	to := url.QueryEscape(now.Add(time.Minute).Format(time.RFC3339Nano))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/history/traffic?subscription_id=sub-1&from="+from+"&to="+to, nil)
	rec := httptest.NewRecorder()
	HandleHistoryTraffic(mgr).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("history sub traffic status=%d body=%s", rec.Code, rec.Body.String())
	}
	var histResp struct {
		SubscriptionID string `json:"subscription_id"`
		Items          []struct {
			IngressBytes int64 `json:"ingress_bytes"`
			EgressBytes  int64 `json:"egress_bytes"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if histResp.SubscriptionID != "sub-1" || len(histResp.Items) != 1 || histResp.Items[0].IngressBytes != 512 || histResp.Items[0].EgressBytes != 256 {
		t.Fatalf("unexpected sub history response: %+v", histResp)
	}

	// 2. Unknown subscription_id returns 404.
	reqMissing := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/history/traffic?subscription_id=sub-missing&from="+from+"&to="+to, nil)
	recMissing := httptest.NewRecorder()
	HandleHistoryTraffic(mgr).ServeHTTP(recMissing, reqMissing)
	assertNotFoundError(t, recMissing)

	// 3. GET /api/v1/metrics/summary/traffic (all-time, no 'from')
	reqSum := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/summary/traffic", nil)
	recSum := httptest.NewRecorder()
	HandleTrafficSummary(mgr).ServeHTTP(recSum, reqSum)
	if recSum.Code != http.StatusOK {
		t.Fatalf("summary status=%d body=%s", recSum.Code, recSum.Body.String())
	}
	var sumResp struct {
		Global        metrics.TrafficTotals                `json:"global"`
		Platforms     []metrics.PlatformTrafficSummary     `json:"platforms"`
		Subscriptions []metrics.SubscriptionTrafficSummary `json:"subscriptions"`
	}
	if err := json.Unmarshal(recSum.Body.Bytes(), &sumResp); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if sumResp.Global.TotalBytes != 768 {
		t.Fatalf("global total=%d, want 768", sumResp.Global.TotalBytes)
	}
	if len(sumResp.Platforms) != 1 || sumResp.Platforms[0].PlatformID != "plat-1" || sumResp.Platforms[0].TotalBytes != 768 {
		t.Fatalf("unexpected platforms summary: %+v", sumResp.Platforms)
	}
	if len(sumResp.Subscriptions) != 1 || sumResp.Subscriptions[0].SubscriptionID != "sub-1" || sumResp.Subscriptions[0].TotalBytes != 768 {
		t.Fatalf("unexpected subscriptions summary: %+v", sumResp.Subscriptions)
	}

	// 4. Invalid range (from >= to) returns 400.
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/metrics/summary/traffic?from="+to+"&to="+from, nil)
	recBad := httptest.NewRecorder()
	HandleTrafficSummary(mgr).ServeHTTP(recBad, reqBad)
	assertInvalidArgumentError(t, recBad)
}
