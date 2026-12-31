//go:build with_grpc

package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"
)

const grpcTestUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

func grpcNodeOptions(protocol string, port int) json.RawMessage {
	auth := fmt.Sprintf(`"uuid":%q`, grpcTestUUID)
	if protocol == "trojan" {
		auth = `"password":"test"`
	}
	return json.RawMessage(fmt.Sprintf(`{
		"type":%q, "server":"127.0.0.1", "server_port":%d, %s,
		"transport":{"type":"grpc","service_name":"tun"}
	}`, protocol, port, auth))
}

func grpcTestDial(ctx context.Context, ob adapter.Outbound) <-chan error {
	result := make(chan error, 1)
	go func() {
		conn, err := ob.DialContext(ctx, "tcp", M.ParseSocksaddr("example.com:443"))
		if err == nil {
			_ = conn.Close()
		}
		result <- err
	}()
	return result
}

func requireDialError(t *testing.T, result <-chan error, want error) {
	t.Helper()
	select {
	case err := <-result:
		if err == nil || (want != nil && !errors.Is(err, want)) {
			t.Fatalf("unexpected dial error: got %v, want %v", err, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("gRPC dial did not return after cancellation")
	}
}

// A silent peer lets us observe both the initial TCP connection and its
// actual release. A goroutine returning early while grpc-go retries would fail.
func TestGRPCTransportDialHonorsCallerCancellation(t *testing.T) {
	for _, protocol := range []string{"vless", "vmess", "trojan"} {
		t.Run(protocol, func(t *testing.T) { testSilentGRPCPeer(t, protocol) })
	}
}

func testSilentGRPCPeer(t *testing.T, protocol string) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	builder := newTestSingboxBuilder(t)
	defer builder.Close()
	ob, err := builder.Build(grpcNodeOptions(protocol, port))
	if err != nil {
		t.Fatal(err)
	}
	defer closeOutbound(ob)

	for i := range 3 {
		ctx, cancel := context.WithCancel(context.Background())
		first := grpcTestDial(ctx, ob)
		_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
		peer, err := ln.Accept()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
		// Wait for the client's HTTP/2 preface, but never respond.
		if _, err = io.CopyN(io.Discard, peer, 24); err != nil {
			cancel()
			peer.Close()
			t.Fatal(err)
		}
		waitCtx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
		requireDialError(t, grpcTestDial(waitCtx, ob), context.DeadlineExceeded)
		stop()
		select {
		case err = <-first:
			t.Fatalf("waiter canceled the first dial: %v", err)
		default:
		}
		if i == 2 {
			closeOutbound(ob)
			requireDialError(t, first, nil)
		} else {
			cancel()
			requireDialError(t, first, context.Canceled)
		}
		cancel()
		_, err = io.Copy(io.Discard, peer)
		peer.Close()
		if err != nil {
			t.Fatalf("connection %d not released: %v", i, err)
		}
	}
	requireDialError(t, grpcTestDial(context.Background(), ob), net.ErrClosed)
}
