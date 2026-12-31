package proxy

import (
	"net"
	"sync/atomic"
	"time"

	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/outbound"
)

// trafficFlushThreshold is the byte count at which a countingConn emits
// a traffic delta mid-stream. This ensures realtime throughput sampling
// and bucket aggregation see traffic during long-lived connections, not only
// at close. Fixed constant — not configurable.
const trafficFlushThreshold int64 = 32768 // 32 KB

// trafficFlushInterval bounds how long sub-threshold pending bytes can remain
// unreported on keep-alive connections. Exposed as var for unit tests.
var trafficFlushInterval = time.Second

// MetricsEventSink receives traffic and connection lifecycle events from the
// proxy layer. Implemented by metrics.Manager (wired in main.go).
// This interface is defined here (in the proxy package) to avoid an import
// cycle between proxy and metrics.
type MetricsEventSink interface {
	// OnTrafficDelta reports a global traffic byte count delta.
	OnTrafficDelta(ingressBytes, egressBytes int64)
	// OnConnectionLifecycle reports a connection open/close event.
	OnConnectionLifecycle(direction ConnectionDirection, op ConnectionOp)
}

// TrafficAttribution identifies optional dimensions associated with a
// connection's traffic delta. Empty fields mean that dimension is not
// attributed at the connection layer (e.g., pooled HTTP transports share
// connections across platforms, so platform traffic is attributed per request).
type TrafficAttribution struct {
	PlatformID      string
	SubscriptionIDs []string
}

// AttributedMetricsEventSink is an optional extension of MetricsEventSink that
// receives traffic deltas tagged with platform and/or subscription attribution.
type AttributedMetricsEventSink interface {
	OnAttributedTrafficDelta(ingressBytes, egressBytes int64, attr TrafficAttribution)
}

type nodeSubscriptionResolver interface {
	ResolveNodePrimarySubscriptionID(hash node.Hash) string
}

func resolveTrafficSubscriptionsFromFn(resolve func(node.Hash) string, exitHash, relayHash node.Hash) []string {
	if resolve == nil {
		return nil
	}
	var subs []string
	if exitHash != node.Zero {
		if sid := resolve(exitHash); sid != "" {
			subs = append(subs, sid)
		}
	}
	if relayHash != node.Zero {
		if sid := resolve(relayHash); sid != "" {
			if len(subs) == 0 || subs[0] != sid {
				subs = append(subs, sid)
			}
		}
	}
	return subs
}

func resolveTrafficSubscriptions(pool outbound.PoolAccessor, exitHash, relayHash node.Hash) []string {
	resolver, ok := pool.(nodeSubscriptionResolver)
	if !ok || resolver == nil {
		return nil
	}
	return resolveTrafficSubscriptionsFromFn(resolver.ResolveNodePrimarySubscriptionID, exitHash, relayHash)
}

// countingConn wraps a net.Conn, counting bytes read/written.
// Flushes a traffic delta every trafficFlushThreshold bytes
// and on Close (for the remainder).
type countingConn struct {
	net.Conn
	sink MetricsEventSink
	attr TrafficAttribution

	pendingRead  atomic.Int64
	pendingWrite atomic.Int64
	closed       atomic.Bool
	flushArmed   atomic.Bool
}

func newCountingConn(conn net.Conn, sink MetricsEventSink) *countingConn {
	return newAttributedCountingConn(conn, sink, TrafficAttribution{})
}

func newAttributedCountingConn(conn net.Conn, sink MetricsEventSink, attr TrafficAttribution) *countingConn {
	return &countingConn{
		Conn: conn,
		sink: sink,
		attr: attr,
	}
}

func (c *countingConn) Upstream() any { return c.Conn }

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		total := c.pendingRead.Add(int64(n))
		if total >= trafficFlushThreshold {
			c.flushPendingTraffic()
		} else {
			c.armDeferredFlush()
		}
	}
	return n, err
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		total := c.pendingWrite.Add(int64(n))
		if total >= trafficFlushThreshold {
			c.flushPendingTraffic()
		} else {
			c.armDeferredFlush()
		}
	}
	return n, err
}

func (c *countingConn) armDeferredFlush() {
	if c.closed.Load() {
		return
	}
	if !c.flushArmed.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(trafficFlushInterval, func() {
		c.flushArmed.Store(false)
		if c.closed.Load() {
			return
		}
		c.flushPendingTraffic()
	})
}

func (c *countingConn) flushPendingTraffic() {
	pendR := c.pendingRead.Swap(0)
	pendW := c.pendingWrite.Swap(0)
	if pendR > 0 || pendW > 0 {
		if attributedSink, ok := c.sink.(AttributedMetricsEventSink); ok {
			attributedSink.OnAttributedTrafficDelta(pendR, pendW, c.attr)
		} else {
			c.sink.OnTrafficDelta(pendR, pendW)
		}
	}
}

func (c *countingConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil // already closed — idempotent
	}
	// Flush remaining bytes.
	c.flushPendingTraffic()
	c.sink.OnConnectionLifecycle(ConnectionOutbound, ConnectionClose)
	return c.Conn.Close()
}

func (c *countingConn) CloseWrite() error {
	return closeWriteErr(c.Conn)
}

func (c *countingConn) CloseRead() error {
	return closeReadErr(c.Conn)
}

// countingListener wraps a net.Listener, emitting connection lifecycle events
// on Accept (open) and on each connection's Close.
type countingListener struct {
	net.Listener
	sink MetricsEventSink
}

// NewCountingListener wraps a listener with connection lifecycle tracking.
func NewCountingListener(ln net.Listener, sink MetricsEventSink) net.Listener {
	if sink == nil {
		return ln
	}
	return &countingListener{Listener: ln, sink: sink}
}

func (cl *countingListener) Accept() (net.Conn, error) {
	conn, err := cl.Listener.Accept()
	if err != nil {
		return nil, err
	}
	cl.sink.OnConnectionLifecycle(ConnectionInbound, ConnectionOpen)
	return &connCloseNotifier{Conn: conn, sink: cl.sink}, nil
}

// connCloseNotifier emits a connection close event on Close.
type connCloseNotifier struct {
	net.Conn
	sink   MetricsEventSink
	closed atomic.Bool
}

func (c *connCloseNotifier) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.sink.OnConnectionLifecycle(ConnectionInbound, ConnectionClose)
	}
	return c.Conn.Close()
}

func (c *connCloseNotifier) CloseWrite() error {
	return closeWriteErr(c.Conn)
}

func (c *connCloseNotifier) CloseRead() error {
	return closeReadErr(c.Conn)
}
