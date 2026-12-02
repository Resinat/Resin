package outbound

import (
	"context"
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common"
	M "github.com/sagernet/sing/common/metadata"
)

// blackholeListener accepts TCP connections and never answers, like a dead
// gRPC node behind a firewall that silently drops the TLS/HTTP2 handshake.
func blackholeListener(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns = append(conns, c)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		<-done
		for _, c := range conns {
			_ = c.Close()
		}
	}
}

func grpcNodeOptions(t *testing.T, server string, transport string) json.RawMessage {
	t.Helper()
	host, port, _ := net.SplitHostPort(server)
	raw, err := json.Marshal(map[string]any{
		"type":        "vless",
		"tag":         "grpc-node",
		"server":      host,
		"server_port": json.Number(port),
		"uuid":        "b831381d-6324-4d53-ad4f-8cda48b30811",
		"transport":   json.RawMessage(transport),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func countGRPCDialGoroutines() int {
	buf := make([]byte, 8<<20)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "v2raygrpc.(*Client).connect")
}

// A canceled dial must release everything it started. With the grpc-go
// transport, DialContext blocks in grpc.DialContext under the outbound's
// lifetime context, so every probe/request timeout against an unreachable
// gRPC node leaves a goroutine (plus its ClientConn and serializer) parked
// until the node is rebuilt. On a pool with hundreds of dead gRPC nodes this
// grows without bound.
func TestGRPCTransportDialHonorsCallerCancellation(t *testing.T) {
	addr, stop := blackholeListener(t)
	defer stop()

	builder := newTestSingboxBuilder(t)
	defer builder.Close()

	ob, err := builder.Build(grpcNodeOptions(t, addr, `{"type":"grpc","service_name":"tun"}`))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer common.Close(ob)

	before := countGRPCDialGoroutines()
	const attempts = 5
	for i := 0; i < attempts; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		result := make(chan error, 1)
		go func() {
			conn, err := dialAndHandshake(ctx, ob)
			if conn != nil {
				_ = conn.Close()
			}
			result <- err
		}()
		select {
		case err := <-result:
			cancel()
			if err == nil {
				t.Fatalf("dial %d unexpectedly succeeded against blackhole", i)
			}
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatalf("dial %d ignored the caller's 200ms deadline (still blocked after 3s)", i)
		}
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		leaked := countGRPCDialGoroutines() - before
		if leaked <= 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d grpc dial goroutines still parked after %d canceled dials", leaked, attempts)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// dialAndHandshake dials and forces the first write/read so lazily-connected
// transports surface the failure within the caller's deadline.
func dialAndHandshake(ctx context.Context, ob adapter.Outbound) (net.Conn, error) {
	conn, err := ob.DialContext(ctx, "tcp", M.ParseSocksaddrHostPort("example.com", 80))
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: example.com\r\n\r\n")); err != nil {
		_ = conn.Close()
		return nil, err
	}
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
