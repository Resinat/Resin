package platform

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ResidentialConfig controls automatic residential/home-broadband platform creation and filtering.
type ResidentialConfig struct {
	Enabled       bool     `json:"enabled"`
	Suffix        string   `json:"suffix"`         // default "_home"
	IncludeMobile bool     `json:"include_mobile"` // default true
	MaxRiskScore  int      `json:"max_risk_score"` // default 25 (0..100)
	ExcludeProxy  bool     `json:"exclude_proxy"`  // default true
	ExtraRegions  []string `json:"extra_regions"`  // optional extra lowercase ISO alpha-2 country codes
}

// ResidentialIPInfo summarizes local OpenASN + risk-scanner signals for an egress IP.
type ResidentialIPInfo struct {
	IsResidential bool
	IsMobile      bool
	IsDatacenter  bool
	IsProxy       bool
	HasScore      bool
	Score         int
}

// ResidentialIPInspector looks up residential & risk metadata for an IP in O(1) memory time.
type ResidentialIPInspector func(ip netip.Addr) ResidentialIPInfo

// DefaultResidentialConfig returns conservative defaults.
func DefaultResidentialConfig() ResidentialConfig {
	return ResidentialConfig{
		Enabled:       false,
		Suffix:        "_home",
		IncludeMobile: true,
		MaxRiskScore:  25,
		ExcludeProxy:  true,
		ExtraRegions:  []string{},
	}
}

// Normalize validates and normalizes a ResidentialConfig.
func (c ResidentialConfig) Normalize() (ResidentialConfig, error) {
	c.Suffix = strings.TrimSpace(c.Suffix)
	if c.Suffix == "" {
		c.Suffix = "_home"
	}
	if strings.ContainsAny(c.Suffix, " \t\r\n:/\\@?#%~") {
		return c, fmt.Errorf("suffix contains invalid characters")
	}
	if c.MaxRiskScore < 0 || c.MaxRiskScore > 100 {
		return c, fmt.Errorf("max_risk_score must be between 0 and 100")
	}
	seen := make(map[string]struct{}, len(c.ExtraRegions))
	cleanRegions := make([]string, 0, len(c.ExtraRegions))
	for _, r := range c.ExtraRegions {
		code := strings.ToLower(strings.TrimSpace(r))
		if len(code) != 2 || code[0] < 'a' || code[0] > 'z' || code[1] < 'a' || code[1] > 'z' {
			continue
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		cleanRegions = append(cleanRegions, code)
	}
	sort.Strings(cleanRegions)
	c.ExtraRegions = cleanRegions
	return c, nil
}

var (
	residentialMu        sync.RWMutex
	residentialCfg       = DefaultResidentialConfig()
	residentialCfgPath   string
	residentialInspector ResidentialIPInspector
)

// InitResidentialConfig configures persistence under stateDir and loads existing settings if present.
func InitResidentialConfig(stateDir string) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	path := filepath.Join(stateDir, "residential-platforms.json")
	residentialMu.Lock()
	residentialCfgPath = path
	residentialMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var parsed ResidentialConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	if norm, err := parsed.Normalize(); err == nil {
		residentialMu.Lock()
		residentialCfg = norm
		residentialMu.Unlock()
	}
}

// SetResidentialIPInspector registers the O(1) residential/risk metadata inspector.
func SetResidentialIPInspector(fn ResidentialIPInspector) {
	residentialMu.Lock()
	residentialInspector = fn
	residentialMu.Unlock()
}

// GetResidentialConfig returns a copy of the current residential platform config.
func GetResidentialConfig() ResidentialConfig {
	residentialMu.RLock()
	defer residentialMu.RUnlock()
	out := residentialCfg
	out.ExtraRegions = append([]string(nil), residentialCfg.ExtraRegions...)
	return out
}

// UpdateResidentialConfig validates, persists, and applies a new residential config.
func UpdateResidentialConfig(next ResidentialConfig) (ResidentialConfig, error) {
	norm, err := next.Normalize()
	if err != nil {
		return ResidentialConfig{}, err
	}
	residentialMu.Lock()
	path := residentialCfgPath
	residentialCfg = norm
	residentialMu.Unlock()

	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return ResidentialConfig{}, err
		}
		data, err := json.MarshalIndent(norm, "", "  ")
		if err != nil {
			return ResidentialConfig{}, err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return ResidentialConfig{}, err
		}
		if err := os.Rename(tmp, path); err != nil {
			return ResidentialConfig{}, err
		}
	}
	return GetResidentialConfig(), nil
}

// IsResidentialPlatformName reports whether a platform name matches the configured residential suffix
// (e.g. "hk_home", "us_home").
func IsResidentialPlatformName(name string) bool {
	residentialMu.RLock()
	suffix := residentialCfg.Suffix
	residentialMu.RUnlock()
	if suffix == "" {
		return false
	}
	lowerName := strings.ToLower(strings.TrimSpace(name))
	lowerSuffix := strings.ToLower(suffix)
	return len(lowerName) > len(lowerSuffix) && strings.HasSuffix(lowerName, lowerSuffix)
}

// IsEgressIPQualifiedResidential reports whether ip qualifies for residential ("*_home") platforms.
func IsEgressIPQualifiedResidential(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	u := ip.Unmap()
	residentialMu.RLock()
	cfg := residentialCfg
	inspector := residentialInspector
	residentialMu.RUnlock()

	if inspector == nil {
		return false
	}
	info := inspector(u)
	if info.IsDatacenter {
		return false
	}
	if !info.IsResidential && !(cfg.IncludeMobile && info.IsMobile) {
		return false
	}
	// Explicitly whitelisted IPs bypass risk score / proxy flag eviction.
	if IsEgressIPAllowed(u) {
		return true
	}
	if cfg.ExcludeProxy && info.IsProxy {
		return false
	}
	if info.HasScore && info.Score > cfg.MaxRiskScore {
		return false
	}
	return true
}
