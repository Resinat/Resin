package netutil

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

// A late dial must observe cancellation even though net/http detached the
// transport's dial context. No connection should be published after that.
func TestHTTPGetViaOutbound_CancelPendingDial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	finished := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	ob := &outboundHTTPTestOutbound{dialContext: func(dialCtx context.Context, _ string, _ M.Socksaddr) (net.Conn, error) {
		cancel()
		select {
		case <-dialCtx.Done():
			close(finished)
		case <-release:
		}
		return local, nil
	}}

	var events atomic.Int32
	_, err := HTTPGetViaOutbound(ctx, ob, "https://probe.invalid/", OutboundHTTPOptions{
		OnConnLifecycle: func(ConnLifecycleOp) { events.Add(1) },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fetch error: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("pending dial outlived canceled request")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) || events.Load() != 0 {
		t.Fatalf("late connection: read error=%v events=%d", err, events.Load())
	}
}

// Model a stream with no deadline support. Its first TLS write blocks until
// the connection is closed, before net/http assigns it to the request.
type stallConn struct {
	net.Conn
	cancel context.CancelFunc
	closes atomic.Int32
}

func (c *stallConn) Write(p []byte) (int, error) {
	c.cancel()
	return c.Conn.Write(p)
}

func (c *stallConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func (c *stallConn) SetDeadline(time.Time) error      { return nil }
func (c *stallConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stallConn) SetWriteDeadline(time.Time) error { return nil }

func TestHTTPGetViaOutbound_TimedOutTLSHandshakeReleasesConn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	c := &stallConn{Conn: local, cancel: cancel}
	ob := &outboundHTTPTestOutbound{dialContext: func(context.Context, string, M.Socksaddr) (net.Conn, error) {
		return c, nil
	}}
	var opened, closed atomic.Int32
	_, err := HTTPGetViaOutbound(ctx, ob, "https://probe.invalid/", OutboundHTTPOptions{
		OnConnLifecycle: func(op ConnLifecycleOp) {
			if op == ConnLifecycleOpen {
				opened.Add(1)
			} else {
				closed.Add(1)
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during TLS handshake, got %v", err)
	}
	// Set a write deadline on the peer to observe closure without reading
	// the pending ClientHello and inadvertently unblocking its write.
	_ = peer.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := peer.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("connection was not closed after cancellation: %v", err)
	}
	if opened.Load() != 1 || closed.Load() != 1 || c.closes.Load() != 1 {
		t.Fatalf("lifecycle: opened=%d closed=%d underlying closes=%d", opened.Load(), closed.Load(), c.closes.Load())
	}
}
