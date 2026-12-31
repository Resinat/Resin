package proxy

import (
	"sync"
	"testing"

	"github.com/Resinat/Resin/internal/node"
)

type attributedTrafficRecord struct {
	ingress int64
	egress  int64
	attr    TrafficAttribution
}

type attributedSinkStub struct {
	mu      sync.Mutex
	records []attributedTrafficRecord
	plain   int
}

func (s *attributedSinkStub) OnTrafficDelta(ingressBytes, egressBytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plain++
}

func (s *attributedSinkStub) OnAttributedTrafficDelta(ingressBytes, egressBytes int64, attr TrafficAttribution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, attributedTrafficRecord{
		ingress: ingressBytes,
		egress:  egressBytes,
		attr:    attr,
	})
}

func (s *attributedSinkStub) OnConnectionLifecycle(ConnectionDirection, ConnectionOp) {}

type readableStubConn struct {
	stubConn
}

func (c *readableStubConn) Read(b []byte) (int, error) { return len(b), nil }

func TestAttributedCountingConn_DispatchesAttributionOnClose(t *testing.T) {
	sink := &attributedSinkStub{}
	conn := newAttributedCountingConn(&readableStubConn{}, sink, TrafficAttribution{
		PlatformID:      "plat-1",
		SubscriptionIDs: []string{"sub-exit", "sub-relay"},
	})

	buf := make([]byte, 128)
	if _, err := conn.Read(buf); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if _, err := conn.Write(make([]byte, 64)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.plain != 0 {
		t.Fatalf("expected attributed callback instead of plain, plain=%d", sink.plain)
	}
	var totalIn, totalOut int64
	for _, r := range sink.records {
		totalIn += r.ingress
		totalOut += r.egress
		if r.attr.PlatformID != "plat-1" || len(r.attr.SubscriptionIDs) != 2 {
			t.Fatalf("unexpected attribution: %+v", r.attr)
		}
	}
	if totalIn != 128 || totalOut != 64 {
		t.Fatalf("got in=%d out=%d, want 128/64", totalIn, totalOut)
	}
}

func TestResolveTrafficSubscriptionsFromFn_Deduplicates(t *testing.T) {
	h1 := node.Hash{1}
	h2 := node.Hash{2}
	h3 := node.Hash{3}
	resolve := func(h node.Hash) string {
		switch h {
		case h1:
			return "sub-a"
		case h2:
			return "sub-b"
		case h3:
			return "sub-a"
		default:
			return ""
		}
	}

	if got := resolveTrafficSubscriptionsFromFn(resolve, h1, node.Zero); len(got) != 1 || got[0] != "sub-a" {
		t.Fatalf("single node = %v, want [sub-a]", got)
	}
	if got := resolveTrafficSubscriptionsFromFn(resolve, h1, h2); len(got) != 2 || got[0] != "sub-a" || got[1] != "sub-b" {
		t.Fatalf("chained distinct = %v, want [sub-a sub-b]", got)
	}
	if got := resolveTrafficSubscriptionsFromFn(resolve, h1, h3); len(got) != 1 || got[0] != "sub-a" {
		t.Fatalf("same sub dedup = %v, want [sub-a]", got)
	}
}
