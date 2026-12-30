package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/Resinat/Resin/internal/netutil"
	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/outbound"
	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/routing"
	M "github.com/sagernet/sing/common/metadata"
)

type tunnelDeps struct {
	router      *routing.Router
	pool        outbound.PoolAccessor
	health      HealthRecorder
	metricsSink MetricsEventSink
	bypass      *TargetBypassMatcher
}

type preparedTunnel struct {
	upstreamConn net.Conn
	recordResult func(bool, error)
}

type tunnelPrepareResult struct {
	route         routing.RouteResult
	relay         node.RelayInfo
	session       *preparedTunnel
	proxyErr      *ProxyError
	upstreamStage string
	upstreamErr   error
	canceled      bool
}

type tunnelRelayResult struct {
	ingressBytes  int64
	egressBytes   int64
	netOK         bool
	proxyErr      *ProxyError
	upstreamStage string
	upstreamErr   error
}

type tunnelPumpOptions struct {
	requireBidirectionalTraffic bool
	onFirstIngressByte          func()
}

type firstByteReader struct {
	reader      io.Reader
	onFirstByte func()
	once        sync.Once
}

func (r *firstByteReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 && r.onFirstByte != nil {
		r.once.Do(r.onFirstByte)
	}
	return n, err
}

const (
	maxStatelessConnectAttempts = 3
	statelessRetryDialTimeout   = 4 * time.Second
)

func prepareConnectTunnel(
	ctx context.Context,
	deps tunnelDeps,
	platformName string,
	account string,
	target string,
) tunnelPrepareResult {
	if deps.bypass != nil && deps.bypass.ShouldBypass(target) {
		return prepareDirectConnectTunnel(ctx, deps, target)
	}

	maxAttempts := 1
	if account == "" {
		maxAttempts = maxStatelessConnectAttempts
	}

	domain := netutil.ExtractDomain(target)
	var tried map[node.Hash]struct{}
	var lastFail tunnelPrepareResult

	for attempt := 0; attempt < maxAttempts; attempt++ {
		routed, routeErr := resolveRoutedOutbound(deps.router, deps.pool, platformName, account, target)
		if routeErr != nil {
			if attempt == 0 {
				return tunnelPrepareResult{proxyErr: routeErr}
			}
			return lastFail
		}
		if attempt == 0 && maxAttempts > 1 && !platform.IsPlatformDialRetryEnabled(routed.Route.PlatformID) {
			maxAttempts = 1
		}
		if attempt > 0 {
			if _, seen := tried[routed.Route.NodeHash]; seen {
				return lastFail
			}
		}
		if maxAttempts > 1 {
			if tried == nil {
				tried = make(map[node.Hash]struct{}, maxAttempts)
			}
			tried[routed.Route.NodeHash] = struct{}{}
		}

		nodeHashRaw := routed.Route.NodeHash
		if deps.health != nil {
			go recordLatencyForVersion(deps.health, nodeHashRaw, routed.Route.NodeVersion, domain, nil)
		}

		dialCtx := ctx
		var dialCancel context.CancelFunc
		if maxAttempts > 1 && attempt < maxAttempts-1 {
			dialCtx, dialCancel = context.WithTimeout(ctx, statelessRetryDialTimeout)
		}
		rawConn, err := routed.Outbound.DialContext(dialCtx, "tcp", M.ParseSocksaddr(target))
		if dialCancel != nil {
			dialCancel()
		}
		if err != nil {
			proxyErr := classifyConnectError(err)
			if proxyErr == nil {
				return tunnelPrepareResult{
					route:    routed.Route,
					canceled: true,
				}
			}
			if deps.health != nil {
				recordPassiveFailureAsync(deps.health, routed.Route, err, node.RelayInfo{})
			}
			lastFail = tunnelPrepareResult{
				route:         routed.Route,
				proxyErr:      proxyErr,
				upstreamStage: "connect_dial",
				upstreamErr:   err,
			}
			if ctx.Err() != nil {
				return lastFail
			}
			continue
		}

		relayInfo := node.RelayInfoFromConn(rawConn)
		recordResult := func(ok bool, err error) {
			if deps.health != nil {
				if ok {
					recordPassiveResultAsync(deps.health, routed.Route, true, relayInfo)
				} else {
					recordPassiveFailureAsync(deps.health, routed.Route, relayInfo.WrapError(err), relayInfo)
				}
			}
		}

		var upstreamBase net.Conn = rawConn
		if deps.metricsSink != nil {
			deps.metricsSink.OnConnectionLifecycle(ConnectionOutbound, ConnectionOpen)
			upstreamBase = newCountingConn(rawConn, deps.metricsSink)
		}

		upstreamConn := newTLSLatencyConn(upstreamBase, func(latency time.Duration) {
			if deps.health != nil {
				recordLatencyForVersion(deps.health, nodeHashRaw, routed.Route.NodeVersion, domain, &latency)
			}
		})

		return tunnelPrepareResult{
			route: routed.Route,
			relay: relayInfo,
			session: &preparedTunnel{
				upstreamConn: upstreamConn,
				recordResult: recordResult,
			},
		}
	}

	return lastFail
}

func prepareDirectConnectTunnel(ctx context.Context, deps tunnelDeps, target string) tunnelPrepareResult {
	var dialer net.Dialer
	rawConn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		proxyErr := classifyConnectError(err)
		if proxyErr == nil {
			return tunnelPrepareResult{canceled: true}
		}
		return tunnelPrepareResult{
			proxyErr:      proxyErr,
			upstreamStage: "connect_direct_dial",
			upstreamErr:   err,
		}
	}

	var upstreamConn net.Conn = rawConn
	if deps.metricsSink != nil {
		deps.metricsSink.OnConnectionLifecycle(ConnectionOutbound, ConnectionOpen)
		upstreamConn = newCountingConn(rawConn, deps.metricsSink)
	}
	return tunnelPrepareResult{
		session: &preparedTunnel{
			upstreamConn: upstreamConn,
			recordResult: func(bool, error) {},
		},
	}
}

func pumpPreparedTunnel(
	clientConn net.Conn,
	clientReader *bufio.Reader,
	session *preparedTunnel,
	opts tunnelPumpOptions,
) tunnelRelayResult {
	clientToUpstream, err := makeTunnelClientReader(clientConn, clientReader)
	if err != nil {
		if session != nil && session.upstreamConn != nil {
			_ = session.upstreamConn.Close()
		}
		if clientConn != nil {
			_ = clientConn.Close()
		}
		return tunnelRelayResult{
			proxyErr:      ErrUpstreamRequestFailed,
			upstreamStage: "connect_client_prefetch_drain",
			upstreamErr:   err,
		}
	}
	return pumpPreparedTunnelReader(clientConn, clientToUpstream, session, opts)
}

func pumpPreparedTunnelReader(
	clientConn net.Conn,
	clientToUpstream io.Reader,
	session *preparedTunnel,
	opts tunnelPumpOptions,
) tunnelRelayResult {
	if clientConn == nil || clientToUpstream == nil || session == nil || session.upstreamConn == nil {
		return tunnelRelayResult{}
	}

	type copyResult struct {
		n   int64
		err error
	}
	var closeBothOnce sync.Once
	closeBoth := func() {
		closeBothOnce.Do(func() {
			_ = clientConn.Close()
			_ = session.upstreamConn.Close()
		})
	}
	ingressBytesCh := make(chan copyResult, 1)
	egressBytesCh := make(chan copyResult, 1)
	go func() {
		n, copyErr := io.Copy(session.upstreamConn, clientToUpstream)
		if !isBenignTunnelCopyError(copyErr) || !closeWriteConn(session.upstreamConn) {
			closeBoth()
		}
		egressBytesCh <- copyResult{n: n, err: copyErr}
	}()
	go func() {
		var upstreamReader io.Reader = session.upstreamConn
		if opts.onFirstIngressByte != nil {
			// 隧道首字耗时以目标站点返回的第一批字节为准，而不是 CONNECT/SOCKS 握手完成。
			upstreamReader = &firstByteReader{reader: session.upstreamConn, onFirstByte: opts.onFirstIngressByte}
		}
		n, copyErr := io.Copy(clientConn, upstreamReader)
		if !isBenignTunnelCopyError(copyErr) || !closeWriteConn(clientConn) {
			closeBoth()
		}
		ingressBytesCh <- copyResult{n: n, err: copyErr}
	}()

	ingressResult := <-ingressBytesCh
	egressResult := <-egressBytesCh
	closeBoth()

	ingressErrBenign := isBenignTunnelCopyError(ingressResult.err)
	egressErrBenign := isBenignTunnelCopyError(egressResult.err)
	// A client-side TCP reset after the upstream response has already started is
	// a shutdown artifact, not an upstream failure. This commonly happens when a
	// tunnel client exits immediately after consuming the response.
	if !egressErrBenign && ingressResult.n > 0 && isClientReadResetError(egressResult.err) {
		egressErrBenign = true
	}

	result := tunnelRelayResult{
		ingressBytes: ingressResult.n,
		egressBytes:  egressResult.n,
		netOK:        true,
	}
	switch {
	case !ingressErrBenign:
		result.netOK = false
		result.proxyErr = tunnelCopyError(ingressResult.err)
		result.upstreamStage = "connect_upstream_to_client_copy"
		result.upstreamErr = ingressResult.err
	case !egressErrBenign:
		result.netOK = false
		result.proxyErr = tunnelCopyError(egressResult.err)
		result.upstreamStage = "connect_client_to_upstream_copy"
		result.upstreamErr = egressResult.err
	case opts.requireBidirectionalTraffic && (ingressResult.n == 0 || egressResult.n == 0):
		result.netOK = false
		result.proxyErr = ErrUpstreamRequestFailed
		switch {
		case ingressResult.n == 0 && egressResult.n == 0:
			result.upstreamStage = "connect_zero_traffic"
		case ingressResult.n == 0:
			result.upstreamStage = "connect_no_ingress_traffic"
		default:
			result.upstreamStage = "connect_no_egress_traffic"
		}
	}
	return result
}

func closeWriteConn(conn net.Conn) bool {
	return closeWriteErr(conn) == nil
}

// makeTunnelClientReader returns a reader for client->upstream copy that
// preserves any bytes already buffered by a protocol reader before tunneling.
func makeTunnelClientReader(clientConn net.Conn, buffered *bufio.Reader) (io.Reader, error) {
	if buffered == nil {
		return clientConn, nil
	}
	n := buffered.Buffered()
	if n == 0 {
		return clientConn, nil
	}
	prefetched := make([]byte, n)
	if _, err := io.ReadFull(buffered, prefetched); err != nil {
		return nil, err
	}
	return io.MultiReader(bytes.NewReader(prefetched), clientConn), nil
}

func tunnelCopyError(err error) *ProxyError {
	if errors.Is(err, routing.ErrNoAvailableRelay) {
		return ErrNoAvailableRelay
	}
	return ErrUpstreamRequestFailed
}
