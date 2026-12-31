//go:build with_grpc

package outbound

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/sagernet/sing-box/adapter"
	sbOutbound "github.com/sagernet/sing-box/adapter/outbound"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func (b *SingboxBuilder) createOutbound(ctx context.Context, cfg option.Outbound) (adapter.Outbound, error) {
	var transport *option.V2RayTransportOptions
	switch o := cfg.Options.(type) {
	case *option.VLESSOutboundOptions:
		transport = o.Transport
	case *option.VMessOutboundOptions:
		transport = o.Transport
	case *option.TrojanOutboundOptions:
		transport = o.Transport
	}
	if transport == nil || transport.Type != C.V2RayTransportTypeGRPC || transport.GRPCOptions.ForceLite {
		return b.createNativeOutbound(ctx, cfg)
	}

	g := &grpcOutbound{parent: ctx, build: func(clientCtx context.Context) (adapter.Outbound, error) {
		return b.createNativeOutbound(clientCtx, cfg)
	}}
	// Validate the configuration before publishing the node, as usual.
	if err := g.initClient(); err != nil {
		return nil, err
	}
	ob := g.client
	g.Adapter = sbOutbound.NewAdapter(ob.Type(), ob.Tag(), ob.Network(), ob.Dependencies())
	return g, nil
}

// sing-box v1.12's grpc-go transport blocks in its first grpc.DialContext
// using the constructor context. Only the caller establishing the channel may
// cancel that context. Subsequent streams share the channel independently.
type grpcOutbound struct {
	sbOutbound.Adapter
	parent context.Context
	build  func(context.Context) (adapter.Outbound, error)

	mu         sync.Mutex
	client     adapter.Outbound
	cancel     context.CancelFunc
	connecting chan struct{}
	ready      bool
	closed     bool
}

func (g *grpcOutbound) initClient() error {
	ctx, cancel := context.WithCancel(g.parent)
	client, err := g.build(ctx)
	if err != nil {
		cancel()
		return err
	}
	g.client, g.cancel = client, cancel
	return nil
}

func (g *grpcOutbound) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	if g.client != nil {
		g.cancel()
		// An in-flight first dial owns cleanup until it returns.
		if g.connecting == nil {
			closeOutbound(g.client)
		}
	}
	return nil
}

// Only serialize the first open. Waiters can time out without canceling it.
func openGRPC[T io.Closer](g *grpcOutbound, ctx context.Context, open func(adapter.Outbound) (T, error)) (T, error) {
	var zero T
	g.mu.Lock()
	if !g.ready {
		// HTTP connection pools detach dials from requests. Bound startup
		// without imposing a lifetime limit on a successful stream.
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, C.TCPTimeout)
			defer cancel()
		}
	}
	for g.connecting != nil && !g.closed {
		wait := g.connecting
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-wait:
		}
		g.mu.Lock()
	}
	if g.closed {
		g.mu.Unlock()
		return zero, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return zero, err
	}
	if g.ready {
		client := g.client
		g.mu.Unlock()
		return open(client)
	}
	if g.client == nil {
		if err := g.initClient(); err != nil {
			g.mu.Unlock()
			return zero, err
		}
	}
	g.connecting = make(chan struct{})
	client, cancel := g.client, g.cancel
	g.mu.Unlock()

	stop := context.AfterFunc(ctx, cancel)
	conn, err := open(client)
	stop()

	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.connecting)
	g.connecting = nil
	if err == nil && ctx.Err() == nil && !g.closed {
		g.ready = true
		return conn, nil
	}
	// A canceled constructor context cannot be reused. Drop only this
	// unpublished client and let the next caller retry on the same node.
	if err == nil {
		_ = conn.Close()
		err = net.ErrClosed
	}
	cancel()
	closeOutbound(client)
	g.client, g.cancel = nil, nil
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return zero, err
}

func (g *grpcOutbound) DialContext(ctx context.Context, network string, dest M.Socksaddr) (net.Conn, error) {
	if N.NetworkName(network) != N.NetworkTCP {
		return openGRPC(g, ctx, func(client adapter.Outbound) (net.Conn, error) {
			return client.DialContext(ctx, network, dest)
		})
	}
	streamCtx, cancel := context.WithCancel(ctx)
	conn, err := openGRPC(g, ctx, func(client adapter.Outbound) (net.Conn, error) {
		return client.DialContext(streamCtx, network, dest)
	})
	if err != nil {
		cancel()
		return nil, err
	}
	return &grpcStream{Conn: conn, cancel: cancel}, nil
}

func (g *grpcOutbound) ListenPacket(ctx context.Context, dest M.Socksaddr) (net.PacketConn, error) {
	return openGRPC(g, ctx, func(client adapter.Outbound) (net.PacketConn, error) {
		return client.ListenPacket(ctx, dest)
	})
}

// sing-box's GRPCConn.Close is a no-op. Cancel the RPC to unblock reads
// and writes even when the caller (e.g. an HTTP connection pool) stays alive.
type grpcStream struct {
	net.Conn
	cancel context.CancelFunc
}

func (s *grpcStream) Upstream() any { return s.Conn }
func (s *grpcStream) Close() error {
	s.cancel()
	return s.Conn.Close()
}
