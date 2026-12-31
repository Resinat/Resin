package metrics

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/proxy"
)

func TestManager_AttributedTraffic_HistoryAndSummary(t *testing.T) {
	repo, err := NewMetricsRepo(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatalf("NewMetricsRepo: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	// Seed an older persisted bucket (e.g. 2 days ago) to verify 24h vs all-time.
	oldBucket := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	if err := repo.WriteBucket(&BucketFlushData{
		BucketStartUnix: oldBucket,
		Traffic:         trafficAccum{IngressBytes: 1000, EgressBytes: 500},
		PlatformTraffic: map[string]trafficAccum{
			"plat-a": {IngressBytes: 1000, EgressBytes: 500},
		},
		SubscriptionTraffic: map[string]trafficAccum{
			"sub-1": {IngressBytes: 1000, EgressBytes: 500},
		},
	}); err != nil {
		t.Fatalf("seed old bucket: %v", err)
	}

	mgr := NewManager(ManagerConfig{
		Repo:          repo,
		BucketSeconds: 3600,
	})

	// 1. Tunnel connection (SOCKS5 / CONNECT) reports global + platform + subscription.
	mgr.OnAttributedTrafficDelta(300, 100, proxy.TrafficAttribution{
		PlatformID:      "plat-a",
		SubscriptionIDs: []string{"sub-1"},
	})
	// Completing the CONNECT request must NOT double-count platform traffic.
	mgr.OnRequestFinished(proxy.RequestFinishedEvent{
		PlatformID:   "plat-a",
		ProxyType:    proxy.ProxyTypeSocks5Forward,
		IsConnect:    true,
		NetOK:        true,
		IngressBytes: 300,
		EgressBytes:  100,
	})

	// 2. Chained pooled HTTP request: countingConn reports global + 2 subs (no platform),
	//    and OnRequestFinished reports platform traffic for non-CONNECT HTTP.
	mgr.OnAttributedTrafficDelta(400, 200, proxy.TrafficAttribution{
		SubscriptionIDs: []string{"sub-exit", "sub-relay"},
	})
	mgr.OnRequestFinished(proxy.RequestFinishedEvent{
		PlatformID:   "plat-b",
		ProxyType:    proxy.ProxyTypeForward,
		IsConnect:    false,
		NetOK:        true,
		IngressBytes: 400,
		EgressBytes:  200,
	})

	now := time.Now()
	from24h := now.Add(-24 * time.Hour).Unix()
	toNow := now.Add(time.Minute).Unix()

	// Verify 24h summary merges current in-memory bucket and excludes 48h-old bucket.
	sum24h, err := mgr.QueryTrafficSummary(&from24h, &toNow)
	if err != nil {
		t.Fatalf("QueryTrafficSummary(24h): %v", err)
	}
	if sum24h.Global.IngressBytes != 700 || sum24h.Global.EgressBytes != 300 || sum24h.Global.TotalBytes != 1000 {
		t.Fatalf("24h global = %+v, want in=700 out=300 total=1000", sum24h.Global)
	}
	if len(sum24h.Platforms) != 2 {
		t.Fatalf("24h platforms = %+v, want 2 entries", sum24h.Platforms)
	}
	// Sorted descending by TotalBytes: plat-b (600) > plat-a (400).
	if sum24h.Platforms[0].PlatformID != "plat-b" || sum24h.Platforms[0].TotalBytes != 600 {
		t.Fatalf("24h top platform = %+v, want plat-b total=600", sum24h.Platforms[0])
	}
	if sum24h.Platforms[1].PlatformID != "plat-a" || sum24h.Platforms[1].TotalBytes != 400 {
		t.Fatalf("24h second platform = %+v, want plat-a total=400", sum24h.Platforms[1])
	}
	// Chained HTTP traffic counted on both sub-exit (600) and sub-relay (600), plus sub-1 (400).
	if len(sum24h.Subscriptions) != 3 {
		t.Fatalf("24h subscriptions = %+v, want 3 entries", sum24h.Subscriptions)
	}
	if sum24h.Subscriptions[0].SubscriptionID != "sub-exit" || sum24h.Subscriptions[0].TotalBytes != 600 {
		t.Fatalf("24h sub[0] = %+v, want sub-exit total=600", sum24h.Subscriptions[0])
	}
	if sum24h.Subscriptions[1].SubscriptionID != "sub-relay" || sum24h.Subscriptions[1].TotalBytes != 600 {
		t.Fatalf("24h sub[1] = %+v, want sub-relay total=600", sum24h.Subscriptions[1])
	}
	if sum24h.Subscriptions[2].SubscriptionID != "sub-1" || sum24h.Subscriptions[2].TotalBytes != 400 {
		t.Fatalf("24h sub[2] = %+v, want sub-1 total=400", sum24h.Subscriptions[2])
	}

	// Verify all-time summary (from == nil) includes both 48h-old persisted bucket and current bucket.
	sumAll, err := mgr.QueryTrafficSummary(nil, &toNow)
	if err != nil {
		t.Fatalf("QueryTrafficSummary(all): %v", err)
	}
	if sumAll.Global.IngressBytes != 1700 || sumAll.Global.EgressBytes != 800 || sumAll.Global.TotalBytes != 2500 {
		t.Fatalf("all-time global = %+v, want in=1700 out=800 total=2500", sumAll.Global)
	}
	// plat-a now has 1500 + 400 = 1900, plat-b has 600.
	if sumAll.Platforms[0].PlatformID != "plat-a" || sumAll.Platforms[0].TotalBytes != 1900 {
		t.Fatalf("all-time top platform = %+v, want plat-a total=1900", sumAll.Platforms[0])
	}
	// sub-1 has 1500 + 400 = 1900.
	if sumAll.Subscriptions[0].SubscriptionID != "sub-1" || sumAll.Subscriptions[0].TotalBytes != 1900 {
		t.Fatalf("all-time top sub = %+v, want sub-1 total=1900", sumAll.Subscriptions[0])
	}

	// Verify per-platform and per-subscription history queries merge current bucket.
	platRows, err := mgr.QueryHistoryPlatformTraffic(from24h, toNow, "plat-a")
	if err != nil || len(platRows) != 1 || platRows[0].IngressBytes != 300 || platRows[0].EgressBytes != 100 {
		t.Fatalf("QueryHistoryPlatformTraffic = %+v, err=%v", platRows, err)
	}
	subRows, err := mgr.QueryHistorySubscriptionTraffic(from24h, toNow, "sub-relay")
	if err != nil || len(subRows) != 1 || subRows[0].IngressBytes != 400 || subRows[0].EgressBytes != 200 {
		t.Fatalf("QueryHistorySubscriptionTraffic = %+v, err=%v", subRows, err)
	}

	// Stop() forces bucket flush to SQLite; a fresh Manager reading the same DB sees exact totals.
	mgr.Stop()
	mgr2 := NewManager(ManagerConfig{
		Repo:          repo,
		BucketSeconds: 3600,
	})
	sumAfterRestart, err := mgr2.QueryTrafficSummary(nil, &toNow)
	if err != nil {
		t.Fatalf("QueryTrafficSummary after restart: %v", err)
	}
	if sumAfterRestart.Global.TotalBytes != 2500 {
		t.Fatalf("after restart global = %+v, want total=2500", sumAfterRestart.Global)
	}
	if len(sumAfterRestart.Platforms) != 2 || sumAfterRestart.Platforms[0].TotalBytes != 1900 {
		t.Fatalf("after restart platforms = %+v", sumAfterRestart.Platforms)
	}
	if len(sumAfterRestart.Subscriptions) != 3 || sumAfterRestart.Subscriptions[0].TotalBytes != 1900 {
		t.Fatalf("after restart subscriptions = %+v", sumAfterRestart.Subscriptions)
	}
}
