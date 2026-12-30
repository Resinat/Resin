package platform

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	globalAllowedIPs atomic.Pointer[blockedIPSnapshot]
	allowedIPsMu     sync.Mutex
	allowedIPsPath   string
)

// IsEgressIPAllowed checks in lock-free O(1) time (plus prefix scan) whether
// an egress IP is in the global whitelist. Whitelisted IPs bypass global IP and
// region blocklists and are skipped by risk auto-blocking.
func IsEgressIPAllowed(ip netip.Addr) bool {
	snap := globalAllowedIPs.Load()
	if snap == nil || !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if _, ok := snap.ips[ip]; ok {
		return true
	}
	for _, pfx := range snap.prefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// ListAllowedIPs returns a sorted copy of all canonical whitelisted IP/CIDR entries.
func ListAllowedIPs() []string {
	snap := globalAllowedIPs.Load()
	if snap == nil || len(snap.entries) == 0 {
		return []string{}
	}
	out := make([]string, len(snap.entries))
	copy(out, snap.entries)
	return out
}

func persistAllowedIPsLocked(entries []string) error {
	if allowedIPsPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(allowedIPsPath), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Global whitelisted egress IPs / CIDRs (one per line)\n")
	for _, e := range entries {
		b.WriteString(e)
		b.WriteByte('\n')
	}
	tmp := allowedIPsPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, allowedIPsPath)
}

// LoadAllowedIPsFile sets the backing file and loads it (missing file = empty list).
func LoadAllowedIPsFile(path string) (int, error) {
	allowedIPsMu.Lock()
	defer allowedIPsMu.Unlock()

	allowedIPsPath = strings.TrimSpace(path)
	if allowedIPsPath == "" {
		globalAllowedIPs.Store(buildBlockedSnapshot(nil))
		return 0, nil
	}
	f, err := os.Open(allowedIPsPath)
	if err != nil {
		if os.IsNotExist(err) {
			globalAllowedIPs.Store(buildBlockedSnapshot(nil))
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	entries := make(map[string]struct{})
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		canonical, _, err := NormalizeBlockedIPEntry(line)
		if err != nil {
			continue
		}
		entries[canonical] = struct{}{}
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	snap := buildBlockedSnapshot(entries)
	globalAllowedIPs.Store(snap)
	return len(snap.entries), nil
}

// AddAllowedIPs validates and appends entries to the global whitelist.
func AddAllowedIPs(rawItems []string) (added []string, total int, err error) {
	allowedIPsMu.Lock()
	defer allowedIPsMu.Unlock()

	current := make(map[string]struct{})
	if snap := globalAllowedIPs.Load(); snap != nil {
		for _, e := range snap.entries {
			current[e] = struct{}{}
		}
	}

	seenNew := make(map[string]struct{})
	for _, raw := range rawItems {
		if idx := strings.IndexByte(raw, '#'); idx >= 0 {
			raw = raw[:idx]
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		canonical, _, normErr := NormalizeBlockedIPEntry(raw)
		if normErr != nil {
			return nil, len(current), normErr
		}
		if _, exists := current[canonical]; !exists {
			current[canonical] = struct{}{}
			if _, dup := seenNew[canonical]; !dup {
				seenNew[canonical] = struct{}{}
				added = append(added, canonical)
			}
		}
	}
	sort.Strings(added)
	next := buildBlockedSnapshot(current)
	if err := persistAllowedIPsLocked(next.entries); err != nil {
		return nil, len(current), err
	}
	globalAllowedIPs.Store(next)
	return added, len(next.entries), nil
}

// RemoveAllowedIP removes a single canonical IP/CIDR entry from the whitelist.
func RemoveAllowedIP(raw string) (bool, error) {
	canonical, _, err := NormalizeBlockedIPEntry(raw)
	if err != nil {
		return false, err
	}

	allowedIPsMu.Lock()
	defer allowedIPsMu.Unlock()

	current := make(map[string]struct{})
	if snap := globalAllowedIPs.Load(); snap != nil {
		for _, e := range snap.entries {
			current[e] = struct{}{}
		}
	}
	if _, exists := current[canonical]; !exists {
		return false, fmt.Errorf("allowed ip entry %q not found", canonical)
	}
	delete(current, canonical)
	next := buildBlockedSnapshot(current)
	if err := persistAllowedIPsLocked(next.entries); err != nil {
		return false, err
	}
	globalAllowedIPs.Store(next)
	return true, nil
}

// ClearAllowedIPs removes all whitelisted entries.
func ClearAllowedIPs() error {
	allowedIPsMu.Lock()
	defer allowedIPsMu.Unlock()

	next := buildBlockedSnapshot(nil)
	if err := persistAllowedIPsLocked(next.entries); err != nil {
		return err
	}
	globalAllowedIPs.Store(next)
	return nil
}
