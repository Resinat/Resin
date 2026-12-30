package platform

import (
	"bufio"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type blockedIPSnapshot struct {
	ips      map[netip.Addr]struct{}
	prefixes []netip.Prefix
	entries  []string // sorted canonical strings (IP or CIDR)
}

var (
	globalBlockedIPs atomic.Pointer[blockedIPSnapshot]
	blockedIPsMu     sync.Mutex
	blockedIPsPath   string
	blockedLastMod   time.Time
	blockedLastSize  int64 = -1
)

// NormalizeBlockedIPEntry validates and canonicalizes a single IP or CIDR string.
func NormalizeBlockedIPEntry(raw string) (string, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, fmt.Errorf("empty ip entry")
	}
	if strings.Contains(s, "/") {
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			return "", false, fmt.Errorf("invalid cidr %q: %w", s, err)
		}
		return pfx.Masked().String(), true, nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", false, fmt.Errorf("invalid ip %q: %w", s, err)
	}
	return addr.Unmap().String(), false, nil
}

// MatchBlockedEntry reports whether ip matches a canonical IP or CIDR entry.
func MatchBlockedEntry(entry string, ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	if strings.Contains(entry, "/") {
		pfx, err := netip.ParsePrefix(entry)
		return err == nil && pfx.Contains(ip)
	}
	addr, err := netip.ParseAddr(entry)
	return err == nil && addr.Unmap() == ip
}

// IsEgressIPBlocked checks in lock-free O(1) time (plus prefix scan) whether
// an egress IP is in the global blocked list. Whitelisted IPs and global bypass always pass.
func IsEgressIPBlocked(ip netip.Addr) bool {
	if !IsIPBlacklistEnabled() || !ip.IsValid() || IsEgressIPAllowed(ip) {
		return false
	}
	snap := globalBlockedIPs.Load()
	if snap == nil {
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

// ListBlockedIPs returns a sorted copy of all canonical blocked IP/CIDR entries.
func ListBlockedIPs() []string {
	snap := globalBlockedIPs.Load()
	if snap == nil || len(snap.entries) == 0 {
		return []string{}
	}
	out := make([]string, len(snap.entries))
	copy(out, snap.entries)
	return out
}

// SetBlockedIPsFilePath configures the backing file path for persistence.
func SetBlockedIPsFilePath(path string) {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()
	blockedIPsPath = strings.TrimSpace(path)
}

// GetBlockedIPsFilePath returns the configured backing file path.
func GetBlockedIPsFilePath() string {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()
	return blockedIPsPath
}

func buildBlockedSnapshot(entries map[string]struct{}) *blockedIPSnapshot {
	ips := make(map[netip.Addr]struct{}, len(entries))
	var prefixes []netip.Prefix
	sorted := make([]string, 0, len(entries))

	for entry := range entries {
		sorted = append(sorted, entry)
		if strings.Contains(entry, "/") {
			if pfx, err := netip.ParsePrefix(entry); err == nil {
				prefixes = append(prefixes, pfx.Masked())
			}
		} else if addr, err := netip.ParseAddr(entry); err == nil {
			ips[addr.Unmap()] = struct{}{}
		}
	}
	sort.Strings(sorted)
	return &blockedIPSnapshot{
		ips:      ips,
		prefixes: prefixes,
		entries:  sorted,
	}
}

func persistBlockedSnapshotLocked(snap *blockedIPSnapshot) error {
	if blockedIPsPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(blockedIPsPath), 0o755); err != nil {
		return err
	}
	var sb strings.Builder
	for _, e := range snap.entries {
		sb.WriteString(e)
		sb.WriteByte('\n')
	}
	tmpPath := blockedIPsPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, blockedIPsPath); err != nil {
		return err
	}
	if st, err := os.Stat(blockedIPsPath); err == nil {
		blockedLastMod = st.ModTime()
		blockedLastSize = st.Size()
	}
	return nil
}

func currentBlockedSetLocked() map[string]struct{} {
	set := make(map[string]struct{})
	if snap := globalBlockedIPs.Load(); snap != nil {
		for _, e := range snap.entries {
			set[e] = struct{}{}
		}
	}
	return set
}

// AddBlockedIPs validates and adds entries to the global blacklist, persisting atomically.
func AddBlockedIPs(rawItems []string) ([]string, int, error) {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()

	set := currentBlockedSetLocked()
	var added []string
	for _, raw := range rawItems {
		s := strings.TrimSpace(raw)
		if idx := strings.IndexByte(s, '#'); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		if s == "" {
			continue
		}
		canonical, _, err := NormalizeBlockedIPEntry(s)
		if err != nil {
			return nil, 0, err
		}
		if _, exists := set[canonical]; !exists {
			set[canonical] = struct{}{}
			added = append(added, canonical)
		}
	}

	snap := buildBlockedSnapshot(set)
	if err := persistBlockedSnapshotLocked(snap); err != nil {
		return nil, 0, err
	}
	globalBlockedIPs.Store(snap)
	if added == nil {
		added = []string{}
	}
	return added, len(snap.entries), nil
}

// ReplaceBlockedIPs validates and replaces the entire global blacklist.
func ReplaceBlockedIPs(rawItems []string) (int, error) {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()

	set := make(map[string]struct{}, len(rawItems))
	for _, raw := range rawItems {
		s := strings.TrimSpace(raw)
		if idx := strings.IndexByte(s, '#'); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		if s == "" {
			continue
		}
		canonical, _, err := NormalizeBlockedIPEntry(s)
		if err != nil {
			return 0, err
		}
		set[canonical] = struct{}{}
	}

	snap := buildBlockedSnapshot(set)
	if err := persistBlockedSnapshotLocked(snap); err != nil {
		return 0, err
	}
	globalBlockedIPs.Store(snap)
	return len(snap.entries), nil
}

// RemoveBlockedIP removes a single IP/CIDR entry from the global blacklist.
func RemoveBlockedIP(rawItem string) (bool, error) {
	canonical, _, err := NormalizeBlockedIPEntry(rawItem)
	if err != nil {
		return false, err
	}

	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()

	set := currentBlockedSetLocked()
	if _, exists := set[canonical]; !exists {
		return false, nil
	}
	delete(set, canonical)
	snap := buildBlockedSnapshot(set)
	if err := persistBlockedSnapshotLocked(snap); err != nil {
		return false, err
	}
	globalBlockedIPs.Store(snap)
	return true, nil
}

// ClearBlockedIPs clears all entries from the global blacklist.
func ClearBlockedIPs() error {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()

	snap := &blockedIPSnapshot{}
	if err := persistBlockedSnapshotLocked(snap); err != nil {
		return err
	}
	globalBlockedIPs.Store(snap)
	return nil
}

// LoadBlockedIPsFile reads a line-delimited IP/CIDR file into the global blacklist.
func LoadBlockedIPsFile(path string) (int, error) {
	blockedIPsMu.Lock()
	defer blockedIPsMu.Unlock()

	return loadBlockedIPsFileLocked(path)
}

func loadBlockedIPsFileLocked(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			globalBlockedIPs.Store(&blockedIPSnapshot{})
			blockedLastSize = -1
			blockedLastMod = time.Time{}
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	set := make(map[string]struct{})
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		canonical, _, err := NormalizeBlockedIPEntry(line)
		if err != nil {
			continue
		}
		set[canonical] = struct{}{}
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}

	snap := buildBlockedSnapshot(set)
	globalBlockedIPs.Store(snap)
	if st, err := os.Stat(path); err == nil {
		blockedLastMod = st.ModTime()
		blockedLastSize = st.Size()
	}
	return len(snap.entries), nil
}

// StartBlockedIPWatcher loads path once and polls for external file edits.
func StartBlockedIPWatcher(path string, interval time.Duration, onReload func()) {
	SetBlockedIPsFilePath(path)

	if count, err := LoadBlockedIPsFile(path); err != nil {
		log.Printf("[blocked-ips] initial load failed (%s): %v", path, err)
	} else if count > 0 {
		log.Printf("[blocked-ips] loaded %d entries from %s", count, path)
	}

	if interval <= 0 {
		interval = 5 * time.Second
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			reloaded := false
			blockedIPsMu.Lock()
			st, err := os.Stat(path)
			if err != nil {
				if os.IsNotExist(err) && blockedLastSize != -1 {
					blockedLastSize = -1
					blockedLastMod = time.Time{}
					globalBlockedIPs.Store(&blockedIPSnapshot{})
					log.Printf("[blocked-ips] file removed, cleared blacklist")
					reloaded = true
				}
				blockedIPsMu.Unlock()
				if reloaded && onReload != nil {
					onReload()
				}
				continue
			}
			if !st.ModTime().Equal(blockedLastMod) || st.Size() != blockedLastSize {
				count, loadErr := loadBlockedIPsFileLocked(path)
				if loadErr != nil {
					log.Printf("[blocked-ips] reload failed (%s): %v", path, loadErr)
				} else {
					log.Printf("[blocked-ips] reloaded %d entries from %s", count, path)
					reloaded = true
				}
			}
			blockedIPsMu.Unlock()
			if reloaded && onReload != nil {
				onReload()
			}
		}
	}()
}
