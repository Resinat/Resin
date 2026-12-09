package netutil

import (
	"context"
	"errors"
	"time"

	"github.com/Resinat/Resin/internal/node"
)

// RetryDownloader decorates a Downloader with proxy retry logic.
type RetryDownloader struct {
	Direct Downloader
	// ProxyAttemptTimeout caps each proxy retry attempt duration.
	// If <= 0, it falls back to DirectDownloader's dynamic timeout when available,
	// otherwise 30s.
	ProxyAttemptTimeout time.Duration
	NodePicker            func(target string) (node.Hash, error)
	ProxyFetch            func(ctx context.Context, hash node.Hash, url string) ([]byte, error)
	ProxyFetchWithHeaders func(ctx context.Context, hash node.Hash, url string) (DownloadResponse, error)
}

// Download attempts direct download first, then falls back to proxy retries.
func (r *RetryDownloader) Download(ctx context.Context, url string) ([]byte, error) {
	resp, err := r.DownloadWithHeaders(ctx, url)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// DownloadWithHeaders attempts direct download first, then falls back to proxy retries,
// preserving HTTP response headers when available.
func (r *RetryDownloader) DownloadWithHeaders(ctx context.Context, url string) (DownloadResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var (
		resp DownloadResponse
		err  error
	)
	if hd, ok := r.Direct.(HeaderDownloader); ok {
		resp, err = hd.DownloadWithHeaders(ctx, url)
	} else {
		var body []byte
		body, err = r.Direct.Download(ctx, url)
		resp = DownloadResponse{Body: body}
	}
	if err == nil {
		return resp, nil
	}

	if !shouldRetryViaProxy(err) {
		return DownloadResponse{}, err
	}

	if r.NodePicker == nil || (r.ProxyFetch == nil && r.ProxyFetchWithHeaders == nil) {
		return DownloadResponse{}, err
	}

	// Respect caller cancellation/deadline: don't extend lifecycle beyond caller ctx.
	if ctx.Err() != nil {
		return DownloadResponse{}, err
	}

	attemptTimeout := r.proxyAttemptTimeout()

	// Retry 2 times with random proxy nodes.
	for i := 0; i < 2; i++ {
		if ctx.Err() != nil {
			return DownloadResponse{}, err
		}

		hash, pickErr := r.NodePicker(url)
		if pickErr != nil {
			continue
		}

		attemptCtx := ctx
		cancel := func() {}
		if attemptTimeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, attemptTimeout)
		}
		var (
			proxyResp DownloadResponse
			fetchErr  error
		)
		if r.ProxyFetchWithHeaders != nil {
			proxyResp, fetchErr = r.ProxyFetchWithHeaders(attemptCtx, hash, url)
		} else {
			var body []byte
			body, fetchErr = r.ProxyFetch(attemptCtx, hash, url)
			proxyResp = DownloadResponse{Body: body}
		}
		cancel()
		if fetchErr == nil {
			return proxyResp, nil
		}
	}

	return DownloadResponse{}, err
}

func shouldRetryViaProxy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}

	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		return shouldRetryHTTPStatusCode(statusErr.StatusCode)
	}

	var nonRetryable *NonRetryableError
	return !errors.As(err, &nonRetryable)
}

func shouldRetryHTTPStatusCode(statusCode int) bool {
	switch statusCode {
	case 403, 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}

func (r *RetryDownloader) proxyAttemptTimeout() time.Duration {
	if r.ProxyAttemptTimeout > 0 {
		return r.ProxyAttemptTimeout
	}
	if direct, ok := r.Direct.(*DirectDownloader); ok && direct != nil {
		timeout := direct.currentTimeout()
		if timeout > 0 {
			return timeout
		}
	}
	return 30 * time.Second
}
