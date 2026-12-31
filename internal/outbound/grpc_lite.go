//go:build !with_grpc

package outbound

import (
	"context"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/option"
)

// Without grpc-go, sing-box uses HTTP/2 directly and has no blocking channel dial.
func (b *SingboxBuilder) createOutbound(ctx context.Context, cfg option.Outbound) (adapter.Outbound, error) {
	return b.createNativeOutbound(ctx, cfg)
}
