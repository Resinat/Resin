package outbound

import (
	"github.com/sagernet/sing-box/option"
)

// preferLiteGRPCTransport switches V2Ray gRPC transports to sing-box's
// HTTP/2-based "lite" client.
//
// The grpc-go client (v2raygrpc) dials its ClientConn with
// grpc.WithReturnConnectionError (a blocking dial) under the outbound's
// lifetime context, not the caller's. Against an unreachable node every
// DialContext therefore blocks in grpc.DialContext until the outbound is
// closed: probe/request deadlines are ignored, and each attempt leaves a
// parked goroutine plus a ClientConn, its resolver/balancer serializers and
// reconnect loop behind. Followers queue on the client's connAccess mutex.
// Resin probes every node on a schedule, so a pool with a few hundred dead
// gRPC nodes accumulates these indefinitely (observed: ~10 GiB RSS and an
// outbound connection gauge of ~66k after three weeks).
//
// The lite client speaks the same wire protocol (gun over HTTP/2, same
// service path), honors the caller's context through http2.Transport, and
// shares no state that can be left blocked.
func preferLiteGRPCTransport(options any) {
	var transport *option.V2RayTransportOptions
	switch o := options.(type) {
	case *option.VLESSOutboundOptions:
		transport = o.Transport
	case *option.VMessOutboundOptions:
		transport = o.Transport
	case *option.TrojanOutboundOptions:
		transport = o.Transport
	}
	if transport != nil && transport.Type == "grpc" {
		transport.GRPCOptions.ForceLite = true
	}
}
