package platform

import (
	"net/netip"
	"path/filepath"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestGlobalBlacklistIndependentSwitchesPreserveEntries(t *testing.T) {
	tmpDir := t.TempDir()
	SetBlockedIPsFilePath(filepath.Join(tmpDir, "blocked-ips.txt"))
	_, _ = LoadBlockedRegionsFile(filepath.Join(tmpDir, "blocked-regions.txt"))
	if _, _, err := LoadBlacklistStateFile(filepath.Join(tmpDir, "blacklist-state.json")); err != nil {
		t.Fatalf("LoadBlacklistStateFile: %v", err)
	}
	t.Cleanup(func() {
		_, _, _ = SetBlacklistSwitches(boolPtr(true), boolPtr(true))
		_ = ClearBlockedIPs()
		_, _ = ReplaceBlockedRegions(nil)
		SetBlockedIPsFilePath("")
		_, _ = LoadBlockedRegionsFile("")
		_, _, _ = LoadBlacklistStateFile("")
	})

	ip := netip.MustParseAddr("198.51.100.25")
	if _, err := ReplaceBlockedIPs([]string{ip.String()}); err != nil {
		t.Fatalf("ReplaceBlockedIPs: %v", err)
	}
	if _, err := ReplaceBlockedRegions([]string{"IR"}); err != nil {
		t.Fatalf("ReplaceBlockedRegions: %v", err)
	}

	if !IsEgressIPBlocked(ip) || !IsRegionBlocked("ir") {
		t.Fatalf("expected IP and region to be blocked when both enabled")
	}

	// Disable only IP blacklist: IP bypasses, region stays blocked, entries preserved.
	if _, _, err := SetBlacklistSwitches(boolPtr(false), nil); err != nil {
		t.Fatalf("SetBlacklistSwitches(ip=false): %v", err)
	}
	if IsEgressIPBlocked(ip) {
		t.Fatalf("expected IP not to be blocked while IP blacklist is bypassed")
	}
	if !IsRegionBlocked("ir") {
		t.Fatalf("expected region to remain blocked while only IP blacklist is bypassed")
	}
	if len(ListBlockedIPs()) != 1 || len(ListBlockedRegions()) != 1 {
		t.Fatalf("expected stored blacklist entries to be preserved")
	}

	// Reload from disk keeps independent states.
	ipOn, regionOn, err := LoadBlacklistStateFile(filepath.Join(tmpDir, "blacklist-state.json"))
	if err != nil || ipOn || !regionOn {
		t.Fatalf("reload state: ipOn=%v regionOn=%v err=%v", ipOn, regionOn, err)
	}

	// Re-enable IP and disable region.
	if _, _, err := SetBlacklistSwitches(boolPtr(true), boolPtr(false)); err != nil {
		t.Fatalf("SetBlacklistSwitches(ip=true, region=false): %v", err)
	}
	if !IsEgressIPBlocked(ip) || IsRegionBlocked("ir") {
		t.Fatalf("expected IP blocked and region bypassed")
	}
}
