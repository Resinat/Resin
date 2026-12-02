package netutil

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

// stallConn accepts the dial but never lets a write finish (like a stream
// transport whose peer never reads, e.g. a gRPC/H2 tunnel to a dead node).
// It has no deadline support; only Close unblocks it.
type stallConn struct {
	net.Conn
	closed chan struct{}
	once   atomic.Bool
}

func newStallConn() *stallConn {
	c1, _ := net.Pipe()
	return &stallConn{Conn: c1, closed: make(chan struct{})}
}

func (c *stallConn) Write(b []byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (c *stallConn) Read(b []byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (c *stallConn) Close() error {
	if c.once.CompareAndSwap(false, true) {
		close(c.closed)
	}
	return c.Conn.Close()
}

func (c *stallConn) SetDeadline(time.Time) error      { return nil }
func (c *stallConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stallConn) SetWriteDeadline(time.Time) error { return nil }

// net/http detaches in-flight dials (including the TLS handshake) from the
// request context, so a timed-out probe used to leave the handshake goroutine
// and the outbound connection parked forever on a stalled transport.
func TestHTTPGetViaOutbound_TimedOutTLSHandshakeReleasesConn(t *testing.T) {
	conns := make(chan *stallConn, 1)
	var opened, closed atomic.Int32
	ob := &outboundHTTPTestOutbound{dialContext: func(context.Context, string, M.Socksaddr) (net.Conn, error) {
		c := newStallConn()
		conns <- c
		return c, nil
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := HTTPGetViaOutbound(ctx, ob, "https://probe.invalid/", OutboundHTTPOptions{
		OnConnLifecycle: func(op ConnLifecycleOp) {
			if op == ConnLifecycleOpen {
				opened.Add(1)
			} else {
				closed.Add(1)
			}
		},
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}

	c := <-conns
	select {
	case <-c.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("outbound conn still open 3s after the probe timed out (TLS handshake leaked)")
	}
	deadline := time.Now().Add(time.Second)
	for closed.Load() != opened.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if o, cl := opened.Load(), closed.Load(); o != cl {
		t.Fatalf("connection lifecycle unbalanced: opened=%d closed=%d", o, cl)
	}
}
