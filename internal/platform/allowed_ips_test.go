package platform

import (
	"net/netip"
	"path/filepath"
	"testing"
)

func TestAllowedIPsOverrideBlockedIPs(t *testing.T) {
	tmpDir := t.TempDir()
	blockedPath := filepath.Join(tmpDir, "blocked-ips.txt")
	allowedPath := filepath.Join(tmpDir, "allowed-ips.txt")

	SetBlockedIPsFilePath(blockedPath)
	if _, err := LoadAllowedIPsFile(allowedPath); err != nil {
		t.Fatalf("LoadAllowedIPsFile: %v", err)
	}
	t.Cleanup(func() {
		_ = ClearBlockedIPs()
		_ = ClearAllowedIPs()
		SetBlockedIPsFilePath("")
		_, _ = LoadAllowedIPsFile("")
	})

	ip := netip.MustParseAddr("101.182.159.132")
	if _, err := ReplaceBlockedIPs([]string{"101.182.159.0/24"}); err != nil {
		t.Fatalf("ReplaceBlockedIPs: %v", err)
	}
	if !IsEgressIPBlocked(ip) {
		t.Fatalf("expected %s to be blocked before whitelisting", ip)
	}

	if _, total, err := AddAllowedIPs([]string{ip.String()}); err != nil || total != 1 {
		t.Fatalf("AddAllowedIPs: total=%d err=%v", total, err)
	}
	if !IsEgressIPAllowed(ip) {
		t.Fatalf("expected %s to be allowed", ip)
	}
	if IsEgressIPBlocked(ip) {
		t.Fatalf("expected whitelisted %s to bypass blocklist", ip)
	}

	// Reload from disk verifies persistence.
	if n, err := LoadAllowedIPsFile(allowedPath); err != nil || n != 1 {
		t.Fatalf("reload allowed-ips.txt: n=%d err=%v", n, err)
	}
	if !IsEgressIPAllowed(ip) {
		t.Fatalf("expected %s to stay allowed after reload", ip)
	}

	if ok, err := RemoveAllowedIP(ip.String()); err != nil || !ok {
		t.Fatalf("RemoveAllowedIP: ok=%v err=%v", ok, err)
	}
	if !IsEgressIPBlocked(ip) {
		t.Fatalf("expected %s to be blocked again after removing from whitelist", ip)
	}
}
