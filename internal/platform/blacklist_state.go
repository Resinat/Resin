package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

type blacklistStateFile struct {
	Enabled       *bool `json:"enabled,omitempty"` // legacy single toggle fallback
	IPEnabled     *bool `json:"ip_enabled,omitempty"`
	RegionEnabled *bool `json:"region_enabled,omitempty"`
}

var (
	globalIPBlacklistDisabled     atomic.Bool // false (zero value) = enabled by default
	globalRegionBlacklistDisabled atomic.Bool // false (zero value) = enabled by default
	blacklistStateMu              sync.Mutex
	blacklistStatePath            string
)

// IsIPBlacklistEnabled reports whether the global IP/CIDR blacklist is enforced.
func IsIPBlacklistEnabled() bool {
	return !globalIPBlacklistDisabled.Load()
}

// IsRegionBlacklistEnabled reports whether the global region blacklist is enforced.
func IsRegionBlacklistEnabled() bool {
	return !globalRegionBlacklistDisabled.Load()
}

// LoadBlacklistStateFile loads persisted IP & region blacklist switches
// (missing file defaults to both enabled).
func LoadBlacklistStateFile(path string) (ipEnabled bool, regionEnabled bool, err error) {
	blacklistStateMu.Lock()
	defer blacklistStateMu.Unlock()

	blacklistStatePath = strings.TrimSpace(path)
	if blacklistStatePath == "" {
		globalIPBlacklistDisabled.Store(false)
		globalRegionBlacklistDisabled.Store(false)
		return true, true, nil
	}
	raw, err := os.ReadFile(blacklistStatePath)
	if err != nil {
		if os.IsNotExist(err) {
			globalIPBlacklistDisabled.Store(false)
			globalRegionBlacklistDisabled.Store(false)
			return true, true, nil
		}
		return true, true, err
	}
	var st blacklistStateFile
	if err := json.Unmarshal(raw, &st); err != nil {
		globalIPBlacklistDisabled.Store(false)
		globalRegionBlacklistDisabled.Store(false)
		return true, true, nil
	}

	ipOn := true
	regionOn := true
	if st.Enabled != nil {
		ipOn = *st.Enabled
		regionOn = *st.Enabled
	}
	if st.IPEnabled != nil {
		ipOn = *st.IPEnabled
	}
	if st.RegionEnabled != nil {
		regionOn = *st.RegionEnabled
	}

	globalIPBlacklistDisabled.Store(!ipOn)
	globalRegionBlacklistDisabled.Store(!regionOn)
	return ipOn, regionOn, nil
}

// SetBlacklistSwitches updates IP and/or region blacklist enforcement flags
// independently without modifying stored entries or scan cache.
func SetBlacklistSwitches(ipEnabled *bool, regionEnabled *bool) (bool, bool, error) {
	blacklistStateMu.Lock()
	defer blacklistStateMu.Unlock()

	nextIP := !globalIPBlacklistDisabled.Load()
	nextRegion := !globalRegionBlacklistDisabled.Load()
	if ipEnabled != nil {
		nextIP = *ipEnabled
	}
	if regionEnabled != nil {
		nextRegion = *regionEnabled
	}

	if blacklistStatePath != "" {
		if err := os.MkdirAll(filepath.Dir(blacklistStatePath), 0o755); err != nil {
			return nextIP, nextRegion, err
		}
		payload := blacklistStateFile{
			IPEnabled:     &nextIP,
			RegionEnabled: &nextRegion,
		}
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return nextIP, nextRegion, err
		}
		tmp := blacklistStatePath + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return nextIP, nextRegion, err
		}
		if err := os.Rename(tmp, blacklistStatePath); err != nil {
			return nextIP, nextRegion, err
		}
	}

	globalIPBlacklistDisabled.Store(!nextIP)
	globalRegionBlacklistDisabled.Store(!nextRegion)
	return nextIP, nextRegion, nil
}
