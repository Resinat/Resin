package platform

import (
	"net/netip"
	"path/filepath"
	"testing"
)

func TestPlatformFixedEgressIPPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "platform-fixed-ips.json")
	if err := SetPlatformFixedIPsFilePath(path); err != nil {
		t.Fatalf("SetPlatformFixedIPsFilePath: %v", err)
	}
	t.Cleanup(func() {
		_ = SetPlatformFixedIPsFilePath("")
	})

	ip, err := SetPlatformFixedEgressIP("plat-1", "198.51.100.10", true)
	if err != nil || ip != "198.51.100.10" {
		t.Fatalf("SetPlatformFixedEgressIP: ip=%q err=%v", ip, err)
	}
	got, ok := GetPlatformFixedEgress("plat-1")
	if !ok || got.IP.String() != "198.51.100.10" || !got.Fallback {
		t.Fatalf("GetPlatformFixedEgress: got=%+v ok=%v", got, ok)
	}

	// Reload from disk and verify persistence.
	if err := SetPlatformFixedIPsFilePath(path); err != nil {
		t.Fatalf("reload SetPlatformFixedIPsFilePath: %v", err)
	}
	got, ok = GetPlatformFixedEgress("plat-1")
	if !ok || got.IP.String() != "198.51.100.10" || !got.Fallback {
		t.Fatalf("after reload GetPlatformFixedEgress: got=%+v ok=%v", got, ok)
	}

	// Clear pin.
	if _, err := SetPlatformFixedEgressIP("plat-1", "", false); err != nil {
		t.Fatalf("clear SetPlatformFixedEgressIP: %v", err)
	}
	if _, ok := GetPlatformFixedEgressIP("plat-1"); ok {
		t.Fatal("expected cleared fixed egress IP to be absent")
	}
}

func TestPromotePlatformFixedEgressIP(t *testing.T) {
	if err := SetPlatformFixedIPsFilePath(""); err != nil {
		t.Fatalf("SetPlatformFixedIPsFilePath: %v", err)
	}
	t.Cleanup(func() {
		_, _ = SetPlatformFixedEgressIP("p-promote", "", false)
		_, _ = SetPlatformFixedEgressIP("p-strict", "", false)
	})

	ip1 := netip.MustParseAddr("198.51.100.1")
	ip2 := netip.MustParseAddr("198.51.100.2")
	ip3 := netip.MustParseAddr("198.51.100.3")

	if _, err := SetPlatformFixedEgressIP("p-promote", ip1.String(), true); err != nil {
		t.Fatalf("SetPlatformFixedEgressIP: %v", err)
	}
	active, promoted := PromotePlatformFixedEgressIP("p-promote", ip1, ip2)
	if !promoted || active != ip2 {
		t.Fatalf("expected promoted to %v, got active=%v promoted=%v", ip2, active, promoted)
	}
	// Concurrent/stale caller trying ip1 -> ip3 must converge on ip2 without overwriting.
	active, promoted = PromotePlatformFixedEgressIP("p-promote", ip1, ip3)
	if promoted || active != ip2 {
		t.Fatalf("expected convergence on %v without overwrite, got active=%v promoted=%v", ip2, active, promoted)
	}
	fe, ok := GetPlatformFixedEgress("p-promote")
	if !ok || fe.IP != ip2 || !fe.Fallback {
		t.Fatalf("unexpected fixed egress state: %+v ok=%v", fe, ok)
	}

	// Strict pin (Fallback=false) must refuse promotion.
	if _, err := SetPlatformFixedEgressIP("p-strict", ip1.String(), false); err != nil {
		t.Fatalf("SetPlatformFixedEgressIP strict: %v", err)
	}
	if active, promoted := PromotePlatformFixedEgressIP("p-strict", ip1, ip2); promoted || active.IsValid() {
		t.Fatalf("expected strict pin to refuse promotion, got active=%v promoted=%v", active, promoted)
	}
}
