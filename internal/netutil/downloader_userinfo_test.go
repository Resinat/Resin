package netutil

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/node"
)

func TestDirectDownloader_DownloadWithHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=1000; expire=1800000000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()

	dl := NewDirectDownloader(
		func() time.Duration { return 5 * time.Second },
		func() string { return "sing-box" },
	)
	resp, err := dl.DownloadWithHeaders(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("DownloadWithHeaders error: %v", err)
	}
	if string(resp.Body) != "payload" {
		t.Fatalf("body=%q, want payload", string(resp.Body))
	}
	wantHeader := "upload=100; download=200; total=1000; expire=1800000000"
	if got := resp.Headers.Get("Subscription-Userinfo"); got != wantHeader {
		t.Fatalf("Subscription-Userinfo=%q, want %q", got, wantHeader)
	}
}

func TestRetryDownloader_DownloadWithHeaders_ProxyFallback(t *testing.T) {
	direct := &stubHeaderDownloader{
		err: &HTTPStatusError{StatusCode: http.StatusForbidden, URL: "https://example.com/sub"},
	}
	wantHeaders := http.Header{}
	wantHeaders.Set("Subscription-Userinfo", "upload=10; download=20; total=300; expire=0")

	rd := &RetryDownloader{
		Direct: direct,
		NodePicker: func(target string) (node.Hash, error) {
			return node.Hash{1}, nil
		},
		ProxyFetchWithHeaders: func(ctx context.Context, hash node.Hash, url string) (DownloadResponse, error) {
			return DownloadResponse{
				Body:    []byte("proxy-body"),
				Headers: wantHeaders,
			}, nil
		},
	}

	resp, err := rd.DownloadWithHeaders(context.Background(), "https://example.com/sub")
	if err != nil {
		t.Fatalf("DownloadWithHeaders proxy fallback error: %v", err)
	}
	if string(resp.Body) != "proxy-body" {
		t.Fatalf("body=%q, want proxy-body", string(resp.Body))
	}
	if got := resp.Headers.Get("Subscription-Userinfo"); got != wantHeaders.Get("Subscription-Userinfo") {
		t.Fatalf("Subscription-Userinfo=%q, want %q", got, wantHeaders.Get("Subscription-Userinfo"))
	}
}

type stubHeaderDownloader struct {
	resp DownloadResponse
	err  error
}

func (s *stubHeaderDownloader) Download(ctx context.Context, url string) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.resp.Body, nil
}

func (s *stubHeaderDownloader) DownloadWithHeaders(ctx context.Context, url string) (DownloadResponse, error) {
	if s.err != nil {
		return DownloadResponse{}, s.err
	}
	if s.resp.Body == nil && s.resp.Headers == nil {
		return DownloadResponse{}, errors.New("empty")
	}
	return s.resp, nil
}
