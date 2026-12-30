package main

import (
	"net/netip"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/config"
	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/subscription"
	"github.com/Resinat/Resin/internal/testutil"
)

func TestNodePoolStatsAdapter_HealthyNodesRequiresOutbound(t *testing.T) {
	subMgr, pool := newBootstrapTestRuntime(config.NewDefaultRuntimeConfig())
	adapter := &runtimeStatsAdapter{pool: pool}

	enabledSub := subscription.NewSubscription("sub-enabled", "enabled", "https://example.com/enabled", true, false)
	disabledSub := subscription.NewSubscription("sub-disabled", "disabled", "https://example.com/disabled", false, false)
	subMgr.Register(enabledSub)
	subMgr.Register(disabledSub)

	healthyHash := node.HashFromRawOptions([]byte(`{"type":"direct","server":"1.1.1.1","port":443}`))
	healthy := node.NewNodeEntry(healthyHash, nil, time.Now(), 0)
	healthy.AddSubscriptionID(enabledSub.ID)
	enabledSub.ManagedNodes().StoreNode(healthyHash, subscription.ManagedNode{Tags: []string{"healthy"}})
	healthyOb := testutil.NewNoopOutbound()
	healthy.Outbound.Store(&healthyOb)
	healthy.SetEgressIP(netip.MustParseAddr("203.0.113.10"))
	pool.LoadNodeFromBootstrap(healthy)

	noOutboundHash := node.HashFromRawOptions([]byte(`{"type":"direct","server":"2.2.2.2","port":443}`))
	noOutbound := node.NewNodeEntry(noOutboundHash, nil, time.Now(), 0)
	noOutbound.AddSubscriptionID(enabledSub.ID)
	enabledSub.ManagedNodes().StoreNode(noOutboundHash, subscription.ManagedNode{Tags: []string{"no-outbound"}})
	noOutbound.SetEgressIP(netip.MustParseAddr("203.0.113.10"))
	pool.LoadNodeFromBootstrap(noOutbound)

	circuitOpenHash := node.HashFromRawOptions([]byte(`{"type":"direct","server":"3.3.3.3","port":443}`))
	circuitOpen := node.NewNodeEntry(circuitOpenHash, nil, time.Now(), 0)
	circuitOpen.AddSubscriptionID(enabledSub.ID)
	enabledSub.ManagedNodes().StoreNode(circuitOpenHash, subscription.ManagedNode{Tags: []string{"circuit-open"}})
	circuitOpenOb := testutil.NewNoopOutbound()
	circuitOpen.Outbound.Store(&circuitOpenOb)
	circuitOpen.SetEgressIP(netip.MustParseAddr("203.0.113.11"))
	circuitOpen.CircuitOpenSince.Store(time.Now().UnixNano())
	pool.LoadNodeFromBootstrap(circuitOpen)

	disabledHash := node.HashFromRawOptions([]byte(`{"type":"direct","server":"4.4.4.4","port":443}`))
	disabled := node.NewNodeEntry(disabledHash, nil, time.Now(), 0)
	disabled.AddSubscriptionID(disabledSub.ID)
	disabledSub.ManagedNodes().StoreNode(disabledHash, subscription.ManagedNode{Tags: []string{"disabled"}})
	disabledOb := testutil.NewNoopOutbound()
	disabled.Outbound.Store(&disabledOb)
	disabled.SetEgressIP(netip.MustParseAddr("203.0.113.12"))
	pool.LoadNodeFromBootstrap(disabled)

	if got, want := adapter.HealthyNodes(), 1; got != want {
		t.Fatalf("healthy_nodes: got %d, want %d", got, want)
	}
	if got, want := adapter.UniqueHealthyEgressIPCount(), 1; got != want {
		t.Fatalf("unique_healthy_egress_ips: got %d, want %d", got, want)
	}
}

func TestNodePoolStatsAdapter_ExcludesGloballyBlockedIPsAndRegions(t *testing.T) {
	_, _ = platform.ReplaceBlockedIPs(nil)
	_, _ = platform.ReplaceBlockedRegions(nil)
	t.Cleanup(func() {
		_, _ = platform.ReplaceBlockedIPs(nil)
		_, _ = platform.ReplaceBlockedRegions(nil)
	})

	subMgr, pool := newBootstrapTestRuntime(config.NewDefaultRuntimeConfig())
	adapter := &runtimeStatsAdapter{
		pool: pool,
		geoLookup: func(ip netip.Addr) string {
			if ip == netip.MustParseAddr("203.0.113.21") {
				return "ru"
			}
			return "us"
		},
	}

	sub := subscription.NewSubscription("sub-1", "sub-1", "https://example.com/sub1", true, false)
	subMgr.Register(sub)

	addHealthyNode := func(raw, ip string) {
		h := node.HashFromRawOptions([]byte(raw))
		e := node.NewNodeEntry(h, nil, time.Now(), 0)
		e.AddSubscriptionID(sub.ID)
		sub.ManagedNodes().StoreNode(h, subscription.ManagedNode{Tags: []string{"ok"}})
		ob := testutil.NewNoopOutbound()
		e.Outbound.Store(&ob)
		e.SetEgressIP(netip.MustParseAddr(ip))
		pool.LoadNodeFromBootstrap(e)
	}

	addHealthyNode(`{"type":"direct","server":"10.0.0.1","port":443}`, "203.0.113.20")
	addHealthyNode(`{"type":"direct","server":"10.0.0.2","port":443}`, "203.0.113.21")
	addHealthyNode(`{"type":"direct","server":"10.0.0.3","port":443}`, "203.0.113.22")

	if _, err := platform.ReplaceBlockedIPs([]string{"203.0.113.22"}); err != nil {
		t.Fatalf("ReplaceBlockedIPs: %v", err)
	}
	if _, err := platform.ReplaceBlockedRegions([]string{"RU"}); err != nil {
		t.Fatalf("ReplaceBlockedRegions: %v", err)
	}

	if got, want := adapter.EgressIPCount(), 1; got != want {
		t.Fatalf("egress_ip_count: got %d, want %d", got, want)
	}
	if got, want := adapter.UniqueHealthyEgressIPCount(), 1; got != want {
		t.Fatalf("healthy_egress_ip_count: got %d, want %d", got, want)
	}
	if got, want := adapter.BlockedEgressIPCount(), 2; got != want {
		t.Fatalf("blocked_egress_ip_count: got %d, want %d", got, want)
	}
}
