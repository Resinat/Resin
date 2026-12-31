package topology

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Resinat/Resin/internal/netutil"
	"github.com/Resinat/Resin/internal/subscription"
)

func TestScheduler_UpdateSubscription_UserinfoLifecycle(t *testing.T) {
	subMgr := NewSubscriptionManager()
	pool := newTestPool(subMgr)

	sub := subscription.NewSubscription("sub-ui", "Airport", "https://example.com/sub", true, false)
	subMgr.Register(sub)

	validBody := []byte(`{"outbounds":[{"type":"socks","tag":"n1","server":"1.1.1.1","server_port":1080}]}`)
	headers := http.Header{}
	headers.Set("Subscription-Userinfo", "upload=1000; download=2000; total=10000; expire=1798075369")

	updatedCount := 0
	sched := NewSubscriptionScheduler(SchedulerConfig{
		SubManager: subMgr,
		Pool:       pool,
		FetcherWithHeaders: func(url string) (netutil.DownloadResponse, error) {
			return netutil.DownloadResponse{Body: validBody, Headers: headers}, nil
		},
		OnSubUpdated: func(s *subscription.Subscription) {
			updatedCount++
		},
	})

	// 1. Successful refresh with header populates userinfo.
	sched.UpdateSubscription(sub)
	ui := sub.Userinfo()
	if ui == nil {
		t.Fatalf("expected userinfo to be populated")
	}
	if ui.Upload != 1000 || ui.Download != 2000 || ui.Total != 10000 || ui.Expire != 1798075369 || ui.UpdatedAtNs <= 0 {
		t.Fatalf("unexpected userinfo: %+v", ui)
	}
	if updatedCount != 1 {
		t.Fatalf("updatedCount=%d, want 1", updatedCount)
	}

	// 2. Fetch failure must retain last valid userinfo.
	sched.FetcherWithHeaders = func(url string) (netutil.DownloadResponse, error) {
		return netutil.DownloadResponse{}, errors.New("temporary network error")
	}
	sched.UpdateSubscription(sub)
	uiAfterFail := sub.Userinfo()
	if uiAfterFail == nil || uiAfterFail.Total != 10000 || uiAfterFail.Download != 2000 {
		t.Fatalf("userinfo should be preserved on fetch failure, got %+v", uiAfterFail)
	}

	// 3. Successful refresh without Subscription-Userinfo header clears stale userinfo.
	sched.FetcherWithHeaders = func(url string) (netutil.DownloadResponse, error) {
		return netutil.DownloadResponse{Body: validBody, Headers: http.Header{}}, nil
	}
	sched.UpdateSubscription(sub)
	if got := sub.Userinfo(); got != nil {
		t.Fatalf("expected userinfo cleared when HTTP 200 has no header, got %+v", got)
	}
}
