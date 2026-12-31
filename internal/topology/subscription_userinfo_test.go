package topology

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/netutil"
	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/subscription"
	"github.com/Resinat/Resin/internal/testutil"
)

func TestSubscriptionUserinfoRefresh(t *testing.T) {
	var requests atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1: // Direct download fails, then the proxy succeeds.
			w.Header().Set("Subscription-Userinfo", "total=1")
			w.WriteHeader(http.StatusForbidden)
			return
		case 2, 6:
			w.Header().Set("Subscription-Userinfo", "total=100")
		case 3:
			w.WriteHeader(http.StatusNotFound)
			return
		case 4: // A valid header on an invalid subscription must not replace the quota.
			w.Header().Set("Subscription-Userinfo", "total=2")
			return
		}
		_, _ = w.Write([]byte("192.0.2.1:8080"))
	}))
	defer source.Close()

	ob, err := (&testutil.StubOutboundBuilder{}).Build(nil)
	if err != nil {
		t.Fatal(err)
	}
	dl := &netutil.RetryDownloader{
		Direct:     netutil.NewDirectDownloader(func() time.Duration { return time.Second }, func() string { return "" }),
		NodePicker: func(string) (node.Hash, error) { return node.Hash{1}, nil },
		ProxyFetch: func(ctx context.Context, _ node.Hash, url string) ([]byte, error) {
			res, err := netutil.HTTPGetViaOutbound(ctx, ob, url, netutil.OutboundHTTPOptions{RequireStatusOK: true})
			return res.Body, err
		},
	}
	mgr := NewSubscriptionManager()
	sub := subscription.NewSubscription("s1", "test", source.URL, true, false)
	mgr.Register(sub)
	sched := NewSubscriptionScheduler(SchedulerConfig{SubManager: mgr, Pool: newTestPool(mgr), Downloader: dl})
	defer sched.Stop()

	for _, step := range []string{"proxy", "network error", "parse error", "no header", "direct"} {
		sched.UpdateSubscription(sub)
		_, info := sub.URLAndUserinfo()
		if step == "no header" {
			if info != nil {
				t.Fatalf("stale quota after missing header: %+v", info)
			}
		} else if info == nil || info.Total == nil || *info.Total != 100 {
			t.Fatalf("%s: unexpected quota %+v", step, info)
		}
	}
	sub.SetFetchConfig(source.URL+"/other", int64(time.Hour))
	if _, info := sub.URLAndUserinfo(); info != nil {
		t.Fatal("old subscription quota survived URL change")
	}
}
