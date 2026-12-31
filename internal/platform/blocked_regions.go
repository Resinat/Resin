package platform

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Global region blocklist: nodes whose egress IP resolves (probe metadata first,
// then GeoIP) to one of these ISO 3166-1 alpha-2 codes are excluded from every
// platform.
var (
	globalBlockedRegions atomic.Pointer[map[string]struct{}]
	blockedRegionsMu     sync.Mutex
	blockedRegionsPath   string
)

// NormalizeRegionCode validates and lowercases an ISO 3166-1 alpha-2 country code.
func NormalizeRegionCode(raw string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(raw))
	if len(code) != 2 || code[0] < 'a' || code[0] > 'z' || code[1] < 'a' || code[1] > 'z' {
		return "", fmt.Errorf("invalid region code %q: expect ISO 3166-1 alpha-2 such as kp / ru / ir", raw)
	}
	return code, nil
}

// HasBlockedRegions reports whether any region is blocked (cheap fast-path guard).
func HasBlockedRegions() bool {
	snap := globalBlockedRegions.Load()
	return snap != nil && len(*snap) > 0
}

// IsRegionBlocked reports whether region is in the global region blocklist.
func IsRegionBlocked(region string) bool {
	if !IsRegionBlacklistEnabled() || region == "" {
		return false
	}
	snap := globalBlockedRegions.Load()
	if snap == nil {
		return false
	}
	_, ok := (*snap)[strings.ToLower(region)]
	return ok
}

// ListBlockedRegions returns the sorted lowercase blocked region codes.
func ListBlockedRegions() []string {
	snap := globalBlockedRegions.Load()
	if snap == nil {
		return []string{}
	}
	out := make([]string, 0, len(*snap))
	for code := range *snap {
		out = append(out, code)
	}
	sort.Strings(out)
	return out
}

func parseRegionLines(rawItems []string, strict bool) (map[string]struct{}, error) {
	set := make(map[string]struct{}, len(rawItems))
	for _, raw := range rawItems {
		s := raw
		if idx := strings.IndexByte(s, '#'); idx >= 0 {
			s = s[:idx]
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		code, err := NormalizeRegionCode(s)
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		set[code] = struct{}{}
	}
	return set, nil
}

func persistBlockedRegionsLocked(set map[string]struct{}) error {
	if blockedRegionsPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(blockedRegionsPath), 0o755); err != nil {
		return err
	}
	codes := make([]string, 0, len(set))
	for code := range set {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	var sb strings.Builder
	for _, code := range codes {
		sb.WriteString(code)
		sb.WriteByte('\n')
	}
	tmpPath := blockedRegionsPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, blockedRegionsPath)
}

// ReplaceBlockedRegions validates and replaces the whole region blocklist.
func ReplaceBlockedRegions(rawItems []string) (int, error) {
	set, err := parseRegionLines(rawItems, true)
	if err != nil {
		return 0, err
	}

	blockedRegionsMu.Lock()
	defer blockedRegionsMu.Unlock()

	if err := persistBlockedRegionsLocked(set); err != nil {
		return 0, err
	}
	globalBlockedRegions.Store(&set)
	return len(set), nil
}

// LoadBlockedRegionsFile sets the backing file and loads it (missing file = empty list).
// An empty path keeps the list in memory only.
func LoadBlockedRegionsFile(path string) (int, error) {
	blockedRegionsMu.Lock()
	defer blockedRegionsMu.Unlock()

	blockedRegionsPath = strings.TrimSpace(path)
	empty := make(map[string]struct{})
	if blockedRegionsPath == "" {
		globalBlockedRegions.Store(&empty)
		return 0, nil
	}

	f, err := os.Open(blockedRegionsPath)
	if err != nil {
		globalBlockedRegions.Store(&empty)
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	set, _ := parseRegionLines(lines, false)
	globalBlockedRegions.Store(&set)
	return len(set), nil
}
