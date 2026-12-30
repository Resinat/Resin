package riskcheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	ProviderBlocklists     = "blocklists"
	ProviderBlocklistsBoth = "blocklists_both"
	ProviderProxyCheck     = "proxycheck"
	ProviderScamalytics    = "scamalytics"
	ProviderBoth           = "both"
	ProviderIPAPI          = "ipapi"
	ProviderAbuseIPDB      = "abuseipdb"
)

// APIKeys holds per-provider API keys for single-source and multi-source cross-validation.
type APIKeys struct {
	ProxyCheck string
	IPAPI      string
	AbuseIPDB  string
	Legacy     string
}

// ForProvider returns the effective API key for a specific provider ID.
func (k APIKeys) ForProvider(providerID string) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case ProviderProxyCheck, ProviderBoth, ProviderBlocklistsBoth:
		if k.ProxyCheck != "" {
			return k.ProxyCheck
		}
		return k.Legacy
	case ProviderIPAPI:
		if k.IPAPI != "" {
			return k.IPAPI
		}
		return k.Legacy
	case ProviderAbuseIPDB:
		if k.AbuseIPDB != "" {
			return k.AbuseIPDB
		}
		return k.Legacy
	default:
		return k.Legacy
	}
}

// Config controls automatic exit-IP risk scanning and auto-blocking.
type Config struct {
	Enabled             bool   `json:"enabled"`
	Provider            string `json:"provider"`              // blocklists | blocklists_both | proxycheck | scamalytics | both | ipapi | abuseipdb
	APIKey              string `json:"api_key"`               // legacy single key (auto-migrated to per-provider key)
	ProxyCheckAPIKey    string `json:"proxycheck_api_key"`    // optional proxycheck.io API key
	IPAPIKey            string `json:"ipapi_api_key"`         // optional ipapi.is API key (auto-joins cross-validation)
	AbuseIPDBAPIKey     string `json:"abuseipdb_api_key"`     // optional AbuseIPDB API key (auto-joins cross-validation)
	Threshold           int    `json:"threshold"`             // 0..100, default 75
	AutoBlock           bool   `json:"auto_block"`            // true = auto add to blocked-ips.txt
	EvictLeases         bool   `json:"evict_leases"`          // evict leases when auto-blocking
	ProxyOnRateLimit    bool   `json:"proxy_on_rate_limit"`   // fall back to Resin proxy pool on rate limit
	ProxyPlatformID     string `json:"proxy_platform_id"`     // optional platform ID for proxy pool rotation (empty = all healthy nodes)
	ScanIntervalMinutes int    `json:"scan_interval_minutes"` // default 30
	CacheTTLHours       int    `json:"cache_ttl_hours"`       // default 168 (7 days)
	MaxCacheEntries     int    `json:"max_cache_entries"`     // default 5000
	IPLookupSite        string `json:"ip_lookup_site"`        // off | ipfinal | ippure | netcoffee | custom
	IPLookupCustomURL   string `json:"ip_lookup_custom_url"`  // e.g. https://ipinfo.io/{ip}
}

// Keys returns the structured per-provider API keys from Config.
func (c Config) Keys() APIKeys {
	return APIKeys{
		ProxyCheck: strings.TrimSpace(c.ProxyCheckAPIKey),
		IPAPI:      strings.TrimSpace(c.IPAPIKey),
		AbuseIPDB:  strings.TrimSpace(c.AbuseIPDBAPIKey),
		Legacy:     strings.TrimSpace(c.APIKey),
	}
}

// KeyForProvider returns the resolved API key for providerID.
func (c Config) KeyForProvider(providerID string) string {
	return c.Keys().ForProvider(providerID)
}

// DefaultConfig returns conservative defaults (disabled until opted in).
func DefaultConfig() Config {
	return Config{
		Enabled:             false,
		Provider:            ProviderProxyCheck,
		APIKey:              "",
		Threshold:           75,
		AutoBlock:           true,
		EvictLeases:         true,
		ProxyOnRateLimit:    true,
		ProxyPlatformID:     "",
		ScanIntervalMinutes: 30,
		CacheTTLHours:       168,
		MaxCacheEntries:     5000,
		IPLookupSite:        "ipfinal",
		IPLookupCustomURL:   "",
	}
}

// Normalize validates and clamps config fields.
func (c Config) Normalize() (Config, error) {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	if c.Provider == "" {
		c.Provider = ProviderProxyCheck
	}
	p, ok := GetProvider(c.Provider)
	if !ok {
		return c, fmt.Errorf("invalid provider %q", c.Provider)
	}
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.ProxyCheckAPIKey = strings.TrimSpace(c.ProxyCheckAPIKey)
	c.IPAPIKey = strings.TrimSpace(c.IPAPIKey)
	c.AbuseIPDBAPIKey = strings.TrimSpace(c.AbuseIPDBAPIKey)
	// Auto-migrate legacy single api_key into the active provider's dedicated key slot.
	if c.APIKey != "" {
		switch c.Provider {
		case ProviderIPAPI:
			if c.IPAPIKey == "" {
				c.IPAPIKey = c.APIKey
			}
		case ProviderAbuseIPDB:
			if c.AbuseIPDBAPIKey == "" {
				c.AbuseIPDBAPIKey = c.APIKey
			}
		case ProviderProxyCheck, ProviderBoth, ProviderBlocklistsBoth:
			if c.ProxyCheckAPIKey == "" {
				c.ProxyCheckAPIKey = c.APIKey
			}
		}
	}
	if p.Meta().RequiresAPIKey && c.KeyForProvider(c.Provider) == "" {
		return c, fmt.Errorf("provider %q requires api_key", c.Provider)
	}
	if c.Threshold < 1 || c.Threshold > 100 {
		return c, fmt.Errorf("threshold must be between 1 and 100")
	}
	if c.ScanIntervalMinutes < 5 {
		c.ScanIntervalMinutes = 5
	}
	if c.ScanIntervalMinutes > 1440 {
		c.ScanIntervalMinutes = 1440
	}
	if c.CacheTTLHours < 1 {
		c.CacheTTLHours = 1
	}
	if c.CacheTTLHours > 720 {
		c.CacheTTLHours = 720
	}
	if c.MaxCacheEntries < 0 {
		c.MaxCacheEntries = 0
	}
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.ProxyPlatformID = strings.TrimSpace(c.ProxyPlatformID)
	c.IPLookupSite = strings.ToLower(strings.TrimSpace(c.IPLookupSite))
	c.IPLookupCustomURL = strings.TrimSpace(c.IPLookupCustomURL)
	switch c.IPLookupSite {
	case "":
		c.IPLookupSite = "ipfinal"
	case "off", "ipfinal", "ippure", "netcoffee", "custom":
	default:
		c.IPLookupSite = "ipfinal"
	}
	if c.IPLookupCustomURL != "" && !strings.HasPrefix(c.IPLookupCustomURL, "https://") && !strings.HasPrefix(c.IPLookupCustomURL, "http://") {
		return c, fmt.Errorf("ip_lookup_custom_url must start with http:// or https://")
	}
	if c.IPLookupSite == "custom" && c.IPLookupCustomURL == "" {
		return c, fmt.Errorf("ip_lookup_custom_url is required when ip_lookup_site is custom")
	}
	return c, nil
}

// Result represents a cached IP risk assessment.
type Result struct {
	IP            string   `json:"ip"`
	Score         int      `json:"score"`
	RiskLevel     string   `json:"risk_level"`
	Provider      string   `json:"provider"`
	Sources       []string `json:"sources,omitempty"`
	IsProxy       bool     `json:"is_proxy"`
	IPType        string   `json:"ip_type,omitempty"`
	CountryCode   string   `json:"country_code,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Blacklists    []string `json:"blacklists,omitempty"`
	Subscriptions []string `json:"subscriptions,omitempty"`
	AutoBlocked   bool     `json:"auto_blocked"`
	CheckedAt     string   `json:"checked_at"`
}

// NormalizeTags derives lightweight canonical tags ("datacenter", "residential", "mobile", "proxy")
// from provider metadata so all providers share one compact tag vocabulary.
func NormalizeTags(ipType string, isProxy bool) []string {
	lower := strings.ToLower(strings.TrimSpace(ipType))
	var tags []string
	switch {
	case strings.Contains(lower, "mobile") || strings.Contains(lower, "wireless") || strings.Contains(lower, "cellular"):
		tags = append(tags, "mobile")
	case strings.Contains(lower, "residential") || strings.Contains(lower, "isp") || strings.Contains(lower, "fixed line"):
		tags = append(tags, "residential")
	case strings.Contains(lower, "hosting") || strings.Contains(lower, "data center") || strings.Contains(lower, "datacenter") || strings.Contains(lower, "server") || strings.Contains(lower, "business") || strings.Contains(lower, "commercial") || strings.Contains(lower, "transit"):
		tags = append(tags, "datacenter")
	}
	if isProxy || strings.Contains(lower, "vpn") || strings.Contains(lower, "proxy") || strings.Contains(lower, "tor") || strings.Contains(lower, "compromised") {
		tags = append(tags, "proxy")
	}
	return tags
}

// MergeOpenASNTags merges coarse OpenASN tags onto online provider tags without
// letting OpenASN's heuristic "residential"/"mobile" override an online "datacenter" verdict.
func MergeOpenASNTags(onlineTags, asnTags []string) []string {
	onlineIsDC := false
	for _, t := range onlineTags {
		if t == "datacenter" {
			onlineIsDC = true
			break
		}
	}
	if !onlineIsDC {
		return MergeTags(onlineTags, asnTags)
	}
	filtered := make([]string, 0, len(asnTags))
	for _, t := range asnTags {
		if t == "residential" || t == "mobile" {
			continue
		}
		filtered = append(filtered, t)
	}
	return MergeTags(onlineTags, filtered)
}

// Status summarizes the scanner's live state.
type Status struct {
	Running          bool   `json:"running"`
	CurrentTotal     int    `json:"current_total"`
	CurrentDone      int    `json:"current_done"`
	CurrentRemaining int    `json:"current_remaining"`
	CurrentIP        string `json:"current_ip,omitempty"`
	LastScanAt       string `json:"last_scan_at"`
	LastScanChecked  int    `json:"last_scan_checked"`
	LastScanBlocked  int    `json:"last_scan_blocked"`
	LastError        string `json:"last_error,omitempty"`
	CachedCount      int    `json:"cached_count"`
	HighRiskCount    int    `json:"high_risk_count"`
}

type jsonFileStore struct {
	mu sync.Mutex
}

func (s *jsonFileStore) writeJSON(path string, v any) error {
	if path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
