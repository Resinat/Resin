package proxy

import (
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/routing"
)

// requestLifecycle captures mutable per-request telemetry and emits both
// metrics and request-log events on completion.
type requestLifecycle struct {
	startedAt           time.Time
	events              EventEmitter
	finished            RequestFinishedEvent
	log                 RequestLogEntry
	firstByteDurationNs atomic.Int64
	relay               atomic.Pointer[node.RelayInfo]

	reqBodyCapture  *payloadCaptureReadCloser
	respBodyCapture *payloadCaptureReadCloser
}

func newRequestLifecycleFromMetadata(
	events EventEmitter,
	clientRemoteAddr string,
	method string,
	proxyType ProxyType,
	isConnect bool,
) *requestLifecycle {
	clientIP := ""
	if host, _, err := net.SplitHostPort(clientRemoteAddr); err == nil {
		clientIP = host
	} else {
		clientIP = clientRemoteAddr // fallback: bare IP or unparseable
	}
	now := time.Now()
	return &requestLifecycle{
		startedAt: now,
		events:    events,
		finished: RequestFinishedEvent{
			ProxyType: proxyType,
			IsConnect: isConnect,
		},
		log: RequestLogEntry{
			StartedAtNs: now.UnixNano(),
			ProxyType:   proxyType,
			ClientIP:    clientIP,
			HTTPMethod:  method,
		},
	}
}

func newRequestLifecycle(
	events EventEmitter,
	r *http.Request,
	proxyType ProxyType,
	isConnect bool,
) *requestLifecycle {
	method := ""
	clientRemoteAddr := ""
	if r != nil {
		method = r.Method
		clientRemoteAddr = r.RemoteAddr
	}
	return newRequestLifecycleFromMetadata(events, clientRemoteAddr, method, proxyType, isConnect)
}

func (l *requestLifecycle) finish() {
	if l.log.ChainProxy {
		if relay := l.relay.Load(); relay != nil && relay.Hash != node.Zero {
			l.log.RelayNodeHash = relay.Hash.Hex()
			l.log.RelayNodeTag = relay.Tag
		}
	}
	if l.reqBodyCapture != nil {
		l.log.ReqBody = l.reqBodyCapture.Payload()
		l.log.ReqBodyLen = l.reqBodyCapture.TotalLen()
		l.log.ReqBodyTruncated = l.reqBodyCapture.Truncated()
	}
	if l.respBodyCapture != nil {
		l.log.RespBody = l.respBodyCapture.Payload()
		l.log.RespBodyLen = l.respBodyCapture.TotalLen()
		l.log.RespBodyTruncated = l.respBodyCapture.Truncated()
	}

	durationNs := time.Since(l.startedAt).Nanoseconds()
	l.finished.DurationNs = durationNs
	l.finished.IngressBytes = l.log.IngressBytes
	l.finished.EgressBytes = l.log.EgressBytes
	l.log.DurationNs = durationNs
	l.log.FirstByteDurationNs = l.firstByteDurationNs.Load()
	l.events.EmitRequestFinished(l.finished)
	l.events.EmitRequestLog(l.log)
}

func (l *requestLifecycle) markFirstByteReceived() {
	if l == nil || l.startedAt.IsZero() {
		return
	}
	durationNs := time.Since(l.startedAt).Nanoseconds()
	if durationNs <= 0 {
		durationNs = 1
	}
	// 首字耗时只记录第一次观测到上游响应字节的时间，避免重试或多回调覆盖。
	l.firstByteDurationNs.CompareAndSwap(0, durationNs)
}

func (l *requestLifecycle) setHTTPStatus(code int) {
	l.log.HTTPStatus = code
}

func (l *requestLifecycle) setProxyError(pe *ProxyError) {
	if pe == nil {
		return
	}
	l.log.ResinError = pe.ResinError
}

func (l *requestLifecycle) setUpstreamError(stage string, err error) {
	if l.log.UpstreamStage == "" && stage != "" {
		l.log.UpstreamStage = stage
	}
	if err == nil || l.log.UpstreamErrMsg != "" {
		return
	}
	detail := summarizeUpstreamError(err)
	l.log.UpstreamErrKind = detail.Kind
	l.log.UpstreamErrno = detail.Errno
	l.log.UpstreamErrMsg = detail.Message
}

func (l *requestLifecycle) addIngressBytes(n int64) {
	if n > 0 {
		l.log.IngressBytes += n
	}
}

func (l *requestLifecycle) addEgressBytes(n int64) {
	if n > 0 {
		l.log.EgressBytes += n
	}
}

func (l *requestLifecycle) setNetOK(ok bool) {
	l.finished.NetOK = ok
	l.log.NetOK = ok
}

func (l *requestLifecycle) setAccount(account string) {
	l.log.Account = account
}

func (l *requestLifecycle) setTarget(host, rawURL string) {
	l.log.TargetHost = host
	l.log.TargetURL = rawURL
}

func (l *requestLifecycle) setReqHeadersCaptured(reqHeaders []byte, totalLen int, truncated bool) {
	l.log.ReqHeaders = reqHeaders
	l.log.ReqHeadersLen = totalLen
	l.log.ReqHeadersTruncated = truncated
}

func (l *requestLifecycle) setReqBodyCapture(c *payloadCaptureReadCloser) {
	l.reqBodyCapture = c
}

func (l *requestLifecycle) setRespHeadersCaptured(respHeaders []byte, totalLen int, truncated bool) {
	l.log.RespHeaders = respHeaders
	l.log.RespHeadersLen = totalLen
	l.log.RespHeadersTruncated = truncated
}

func (l *requestLifecycle) setRespBodyCapture(c *payloadCaptureReadCloser) {
	l.respBodyCapture = c
}

func (l *requestLifecycle) setRouteResult(result routing.RouteResult) {
	l.finished.PlatformID = result.PlatformID
	l.log.PlatformID = result.PlatformID
	l.log.PlatformName = result.PlatformName
	l.log.NodeHash = result.NodeHash.Hex()
	l.log.NodeTag = result.NodeTag
	l.log.EgressIP = result.EgressIP.String()
	l.log.ChainProxy = result.ChainProxy
}

func (l *requestLifecycle) setRelayInfo(info node.RelayInfo) {
	l.relay.Store(&info)
}

func (l *requestLifecycle) clearRelayInfo() {
	l.relay.Store(nil)
}

func (l *requestLifecycle) observeHTTPConn(conn net.Conn) {
	l.setRelayInfo(node.RelayInfoFromConn(conn))
}

func (l *requestLifecycle) withRelayError(err error) error {
	return l.relayInfo().WrapError(err)
}

func (l *requestLifecycle) relayInfo() node.RelayInfo {
	if info := l.relay.Load(); info != nil {
		return *info
	}
	return node.RelayInfo{}
}
