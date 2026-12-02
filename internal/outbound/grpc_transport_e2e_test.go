package outbound

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	sJson "github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"
)

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startGRPCServer runs a stock sing-box VLESS inbound on the grpc-go server
// transport (the one real-world gRPC nodes speak), routing to direct.
func startGRPCServer(t *testing.T, port int, uuid string) func() {
	t.Helper()
	ctx := include.Context(context.Background())
	cfg := fmt.Sprintf(`{
		"log": {"disabled": true},
		"inbounds": [{
			"type": "vless", "tag": "in", "listen": "127.0.0.1", "listen_port": %d,
			"users": [{"uuid": %q}],
			"transport": {"type": "grpc", "service_name": "tun"}
		}],
		"outbounds": [{"type": "direct", "tag": "direct"}]
	}`, port, uuid)
	var opts option.Options
	if err := sJson.UnmarshalContext(ctx, []byte(cfg), &opts); err != nil {
		t.Fatalf("server options: %v", err)
	}
	instance, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		t.Fatalf("box.New: %v", err)
	}
	if err := instance.Start(); err != nil {
		t.Fatalf("box.Start: %v", err)
	}
	return func() { _ = instance.Close() }
}

// The lite client must interoperate with grpc-go servers, otherwise forcing it
// would trade a leak for broken gRPC nodes.
func TestGRPCTransportInteroperatesWithGRPCServer(t *testing.T) {
	const uuid = "b831381d-6324-4d53-ad4f-8cda48b30811"
	target := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "resin-grpc-ok")
	})}
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("target listen: %v", err)
	}
	go func() { _ = target.Serve(targetLn) }()
	defer target.Close()

	port := freeTCPPort(t)
	defer startGRPCServer(t, port, uuid)()

	builder := newTestSingboxBuilder(t)
	defer builder.Close()
	ob, err := builder.Build(grpcNodeOptions(t, fmt.Sprintf("127.0.0.1:%d", port), `{"type":"grpc","service_name":"tun"}`))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer common.Close(ob)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := ob.DialContext(ctx, "tcp", M.ParseSocksaddr(targetLn.Addr().String()))
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: target\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "resin-grpc-ok") {
		t.Fatalf("unexpected response %d %q", resp.StatusCode, body)
	}
}
