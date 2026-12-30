package service

import (
	"context"
	"net/netip"
	"sort"
	"strings"

	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/riskcheck"
	"github.com/Resinat/Resin/internal/routing"
)

// ------------------------------------------------------------------
// Global Blocked Egress IPs & Per-Platform Fixed Egress IP
// ------------------------------------------------------------------

// BlockedIPItemResponse represents a single blocked IP/CIDR entry with live node match count.
type BlockedIPItemResponse struct {
	Entry            string `json:"entry"`
	IsCIDR           bool   `json:"is_cidr"`
	Region           string `json:"region,omitempty"`
	MatchedNodeCount int    `json:"matched_node_count"`
}

// BlockedIPMutationResponse summarizes a blacklist write operation.
type BlockedIPMutationResponse struct {
	Added         []string `json:"added,omitempty"`
	Total         int      `json:"total"`
	EvictedLeases int      `json:"evicted_leases"`
}

// BlockedRegionItemResponse represents a globally blocked country/region code.
type BlockedRegionItemResponse struct {
	Region           string `json:"region"`
	MatchedNodeCount int    `json:"matched_node_count"`
}

// BlockedRegionsMutationResponse summarizes a region blocklist update.
type BlockedRegionsMutationResponse struct {
	Regions       []string `json:"regions"`
	Total         int      `json:"total"`
	EvictedLeases int      `json:"evicted_leases"`
}


// ListBlockedIPs returns all global blocked IP/CIDR entries with current matched node counts.
func (s *ControlPlaneService) ListBlockedIPs() []BlockedIPItemResponse {
	entries := platform.ListBlockedIPs()
	if len(entries) == 0 {
		return []BlockedIPItemResponse{}
	}

	counts := make([]int, len(entries))
	if s != nil && s.Pool != nil {
		s.Pool.Range(func(_ node.Hash, entry *node.NodeEntry) bool {
			ip := entry.GetEgressIP()
			if !ip.IsValid() {
				return true
			}
			for i, rule := range entries {
				if platform.MatchBlockedEntry(rule, ip) {
					counts[i]++
				}
			}
			return true
		})
	}

	out := make([]BlockedIPItemResponse, len(entries))
	for i, rule := range entries {
		isCIDR := strings.Contains(rule, "/")
		region := ""
		if !isCIDR {
			if s != nil && s.RiskScanner != nil {
				if risk, ok := s.RiskScanner.Lookup(rule); ok && risk.CountryCode != "" {
					region = risk.CountryCode
				}
			}
			if region == "" && s != nil && s.GeoIP != nil {
				if addr, err := netip.ParseAddr(rule); err == nil {
					region = strings.ToLower(s.GeoIP.Lookup(addr))
				}
			}
		}
		out[i] = BlockedIPItemResponse{
			Entry:            rule,
			IsCIDR:           isCIDR,
			Region:           region,
			MatchedNodeCount: counts[i],
		}
	}
	return out
}

func (s *ControlPlaneService) evictBlockedLeasesAllPlatforms() int {
	if s == nil || s.Pool == nil || s.Router == nil {
		return 0
	}
	evicted := 0
	s.Pool.RangePlatforms(func(plat *platform.Platform) bool {
		if plat == nil {
			return true
		}
		var accounts []string
		s.Router.RangeLeases(plat.ID, func(account string, lease routing.Lease) bool {
			if platform.IsEgressIPBlocked(lease.EgressIP) {
				accounts = append(accounts, account)
			}
			return true
		})
		for _, account := range accounts {
			if s.Router.DeleteLease(plat.ID, account) {
				evicted++
			}
		}
		return true
	})
	return evicted
}

// AddBlockedIPs adds one or more IPs/CIDRs to the global blacklist, rebuilds all platforms,
// and optionally evicts existing leases anchored to blocked IPs.
func (s *ControlPlaneService) AddBlockedIPs(items []string, evictLeases bool) (*BlockedIPMutationResponse, error) {
	added, total, err := platform.AddBlockedIPs(items)
	if err != nil {
		return nil, invalidArg(err.Error())
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	evicted := 0
	if evictLeases {
		evicted = s.evictBlockedLeasesAllPlatforms()
	}
	return &BlockedIPMutationResponse{
		Added:         added,
		Total:         total,
		EvictedLeases: evicted,
	}, nil
}

// ReplaceBlockedIPs replaces the entire global blacklist, rebuilds all platforms,
// and optionally evicts existing leases anchored to blocked IPs.
func (s *ControlPlaneService) ReplaceBlockedIPs(items []string, evictLeases bool) (*BlockedIPMutationResponse, error) {
	total, err := platform.ReplaceBlockedIPs(items)
	if err != nil {
		return nil, invalidArg(err.Error())
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	evicted := 0
	if evictLeases {
		evicted = s.evictBlockedLeasesAllPlatforms()
	}
	return &BlockedIPMutationResponse{
		Total:         total,
		EvictedLeases: evicted,
	}, nil
}

// RemoveBlockedIP removes a single IP/CIDR from the global blacklist and rebuilds all platforms.
func (s *ControlPlaneService) RemoveBlockedIP(entry string) error {
	removed, err := platform.RemoveBlockedIP(entry)
	if err != nil {
		return invalidArg(err.Error())
	}
	if !removed {
		return notFound("blocked ip entry not found")
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	return nil
}

// ClearBlockedIPs clears all global blacklist entries and rebuilds all platforms.
func (s *ControlPlaneService) ClearBlockedIPs() error {
	if err := platform.ClearBlockedIPs(); err != nil {
		return internal("clear blocked ips", err)
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	return nil
}

// ListAllowedIPs returns all global whitelisted IP/CIDR entries with current matched node counts.
func (s *ControlPlaneService) ListAllowedIPs() []BlockedIPItemResponse {
	entries := platform.ListAllowedIPs()
	if len(entries) == 0 {
		return []BlockedIPItemResponse{}
	}

	counts := make([]int, len(entries))
	if s != nil && s.Pool != nil {
		s.Pool.Range(func(_ node.Hash, entry *node.NodeEntry) bool {
			ip := entry.GetEgressIP()
			if !ip.IsValid() {
				return true
			}
			for i, rule := range entries {
				if platform.MatchBlockedEntry(rule, ip) {
					counts[i]++
				}
			}
			return true
		})
	}

	out := make([]BlockedIPItemResponse, len(entries))
	for i, rule := range entries {
		isCIDR := strings.Contains(rule, "/")
		region := ""
		if !isCIDR {
			if s != nil && s.RiskScanner != nil {
				if risk, ok := s.RiskScanner.Lookup(rule); ok && risk.CountryCode != "" {
					region = risk.CountryCode
				}
			}
			if region == "" && s != nil && s.GeoIP != nil {
				if addr, err := netip.ParseAddr(rule); err == nil {
					region = strings.ToLower(s.GeoIP.Lookup(addr))
				}
			}
		}
		out[i] = BlockedIPItemResponse{
			Entry:            rule,
			IsCIDR:           isCIDR,
			Region:           region,
			MatchedNodeCount: counts[i],
		}
	}
	return out
}

// AddAllowedIPs adds IPs/CIDRs to the global whitelist, removes matching entries
// from the blacklist if present, and rebuilds all platforms immediately.
func (s *ControlPlaneService) AddAllowedIPs(items []string) (BlockedIPMutationResponse, error) {
	if len(items) == 0 {
		return BlockedIPMutationResponse{}, invalidArg("items must not be empty")
	}
	added, total, err := platform.AddAllowedIPs(items)
	if err != nil {
		return BlockedIPMutationResponse{}, invalidArg(err.Error())
	}
	for _, raw := range items {
		_, _ = platform.RemoveBlockedIP(raw)
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	return BlockedIPMutationResponse{
		Added: added,
		Total: total,
	}, nil
}

// RemoveAllowedIP removes a single IP/CIDR from the global whitelist and rebuilds all platforms.
func (s *ControlPlaneService) RemoveAllowedIP(entry string) error {
	removed, err := platform.RemoveAllowedIP(entry)
	if err != nil {
		return invalidArg(err.Error())
	}
	if !removed {
		return notFound("allowed ip entry not found")
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	return nil
}

// ClearAllowedIPs clears all global whitelist entries and rebuilds all platforms.
func (s *ControlPlaneService) ClearAllowedIPs() error {
	if err := platform.ClearAllowedIPs(); err != nil {
		return internal("clear allowed ips", err)
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	return nil
}

// BlacklistStatusResponse represents the independent global IP and region blacklist switches.
type BlacklistStatusResponse struct {
	IPEnabled     bool `json:"ip_enabled"`
	RegionEnabled bool `json:"region_enabled"`
	EvictedLeases int  `json:"evicted_leases,omitempty"`
}

// GetGlobalBlacklistStatus returns whether global IP & region blacklists are enforced.
func (s *ControlPlaneService) GetGlobalBlacklistStatus() BlacklistStatusResponse {
	return BlacklistStatusResponse{
		IPEnabled:     platform.IsIPBlacklistEnabled(),
		RegionEnabled: platform.IsRegionBlacklistEnabled(),
	}
}

// SetGlobalBlacklistSwitches toggles IP and/or region blacklist enforcement independently
// without clearing stored entries.
func (s *ControlPlaneService) SetGlobalBlacklistSwitches(ipEnabled *bool, regionEnabled *bool, evictLeases bool) (BlacklistStatusResponse, error) {
	nextIP, nextRegion, err := platform.SetBlacklistSwitches(ipEnabled, regionEnabled)
	if err != nil {
		return BlacklistStatusResponse{}, internal("persist blacklist state", err)
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	evicted := 0
	if evictLeases {
		if nextIP {
			evicted += s.evictBlockedLeasesAllPlatforms()
		}
		if nextRegion {
			evicted += s.evictBlockedRegionLeasesAllPlatforms()
		}
	}
	return BlacklistStatusResponse{
		IPEnabled:     nextIP,
		RegionEnabled: nextRegion,
		EvictedLeases: evicted,
	}, nil
}

// ListBlockedRegions returns all globally blocked region codes with matched node counts.
func (s *ControlPlaneService) ListBlockedRegions() []BlockedRegionItemResponse {
	regions := platform.ListBlockedRegions()
	if len(regions) == 0 {
		return []BlockedRegionItemResponse{}
	}

	counts := make(map[string]int, len(regions))
	var geoLookup platform.GeoLookupFunc
	if s != nil && s.GeoIP != nil {
		geoLookup = s.GeoIP.Lookup
	}
	if s != nil && s.Pool != nil {
		s.Pool.Range(func(_ node.Hash, entry *node.NodeEntry) bool {
			r := strings.ToLower(entry.GetRegion(geoLookup))
			if r != "" && platform.IsRegionBlocked(r) {
				counts[r]++
			}
			return true
		})
	}

	out := make([]BlockedRegionItemResponse, len(regions))
	for i, code := range regions {
		out[i] = BlockedRegionItemResponse{
			Region:           code,
			MatchedNodeCount: counts[code],
		}
	}
	return out
}

func (s *ControlPlaneService) evictBlockedRegionLeasesAllPlatforms() int {
	if s == nil || s.Pool == nil || s.Router == nil || !platform.HasBlockedRegions() {
		return 0
	}
	var geoLookup platform.GeoLookupFunc
	if s.GeoIP != nil {
		geoLookup = s.GeoIP.Lookup
	}
	evicted := 0
	s.Pool.RangePlatforms(func(plat *platform.Platform) bool {
		if plat == nil {
			return true
		}
		var accounts []string
		s.Router.RangeLeases(plat.ID, func(account string, lease routing.Lease) bool {
			region := ""
			if entry, ok := s.Pool.GetEntry(lease.NodeHash); ok && entry != nil {
				region = entry.GetRegion(geoLookup)
			} else if geoLookup != nil && lease.EgressIP.IsValid() {
				region = geoLookup(lease.EgressIP)
			}
			if platform.IsRegionBlocked(region) {
				accounts = append(accounts, account)
			}
			return true
		})
		for _, account := range accounts {
			if s.Router.DeleteLease(plat.ID, account) {
				evicted++
			}
		}
		return true
	})
	return evicted
}

// ReplaceBlockedRegions replaces the global blocked regions list, rebuilds all platforms,
// and optionally evicts leases anchored to blocked regions.
func (s *ControlPlaneService) ReplaceBlockedRegions(regions []string, evictLeases bool) (*BlockedRegionsMutationResponse, error) {
	total, err := platform.ReplaceBlockedRegions(regions)
	if err != nil {
		return nil, invalidArg(err.Error())
	}
	if s != nil && s.Pool != nil {
		s.Pool.RebuildAllPlatforms()
	}
	evicted := 0
	if evictLeases {
		evicted = s.evictBlockedRegionLeasesAllPlatforms()
	}
	return &BlockedRegionsMutationResponse{
		Regions:       platform.ListBlockedRegions(),
		Total:         total,
		EvictedLeases: evicted,
	}, nil
}


// ------------------------------------------------------------------
// Automatic High-Risk Egress IP Scanner
// ------------------------------------------------------------------

// RiskCheckConfigResponse bundles scanner config, live status, and pluggable providers.
type RiskCheckConfigResponse struct {
	Config    riskcheck.Config         `json:"config"`
	Status    riskcheck.Status         `json:"status"`
	Providers []riskcheck.ProviderMeta `json:"providers"`
}

// GetRiskCheckConfig returns current risk scanner settings, status, and registered providers.
func (s *ControlPlaneService) GetRiskCheckConfig() (*RiskCheckConfigResponse, error) {
	if s == nil || s.RiskScanner == nil {
		return nil, notFound("risk scanner not initialized")
	}
	return &RiskCheckConfigResponse{
		Config:    s.RiskScanner.GetConfig(),
		Status:    s.RiskScanner.GetStatus(),
		Providers: riskcheck.ListProviders(),
	}, nil
}

// UpdateRiskCheckConfig validates and persists scanner settings.
func (s *ControlPlaneService) UpdateRiskCheckConfig(next riskcheck.Config) (*RiskCheckConfigResponse, error) {
	if s == nil || s.RiskScanner == nil {
		return nil, notFound("risk scanner not initialized")
	}
	updated, err := s.RiskScanner.UpdateConfig(next)
	if err != nil {
		return nil, invalidArg(err.Error())
	}
	return &RiskCheckConfigResponse{
		Config:    updated,
		Status:    s.RiskScanner.GetStatus(),
		Providers: riskcheck.ListProviders(),
	}, nil
}

// TriggerRiskCheckScan triggers an immediate background scan.
func (s *ControlPlaneService) TriggerRiskCheckScan() (bool, error) {
	if s == nil || s.RiskScanner == nil {
		return false, notFound("risk scanner not initialized")
	}
	return s.RiskScanner.TriggerScan(), nil
}

// CheckRiskIPNow performs an on-demand risk lookup for a single IP.
func (s *ControlPlaneService) CheckRiskIPNow(ctx context.Context, ip string) (riskcheck.Result, error) {
	if s == nil || s.RiskScanner == nil {
		return riskcheck.Result{}, notFound("risk scanner not initialized")
	}
	res, err := s.RiskScanner.CheckIPNow(ctx, ip)
	if err != nil {
		return riskcheck.Result{}, invalidArg(err.Error())
	}
	return res, nil
}

// GetBlocklistsStatus returns the open-source blocklists resource status.
func (s *ControlPlaneService) GetBlocklistsStatus() riskcheck.BlocklistsStatus {
	return riskcheck.GetBlocklistsStatus()
}

// RefreshBlocklistsNow forces an immediate refresh of open-source blocklists.
func (s *ControlPlaneService) RefreshBlocklistsNow(ctx context.Context) (riskcheck.BlocklistsStatus, error) {
	status, err := riskcheck.RefreshBlocklistsNow(ctx)
	if err != nil {
		return status, internal("refresh blocklists", err)
	}
	return status, nil
}

// GetOpenASNStatus returns the local OpenASN MMDB classification database status.
func (s *ControlPlaneService) GetOpenASNStatus() riskcheck.OpenASNStatus {
	return riskcheck.GetOpenASNStatus()
}

// RefreshOpenASNNow downloads and installs the latest openasn.mmdb database.
func (s *ControlPlaneService) RefreshOpenASNNow(ctx context.Context) (riskcheck.OpenASNStatus, error) {
	status, err := riskcheck.RefreshOpenASNNow(ctx)
	if err != nil {
		return status, internal("refresh openasn", err)
	}
	_, _ = s.SyncResidentialPlatforms()
	return status, nil
}

// GetResidentialASNStatus returns the curated residential ASN whitelist status.
func (s *ControlPlaneService) GetResidentialASNStatus() riskcheck.ResidentialASNStatus {
	return riskcheck.GetResidentialASNStatus()
}

// RefreshResidentialASNNow downloads and merges the latest upstream residential ASN dataset.
func (s *ControlPlaneService) RefreshResidentialASNNow(ctx context.Context) (riskcheck.ResidentialASNStatus, error) {
	status, err := riskcheck.RefreshResidentialASNNow(ctx)
	if err != nil {
		return status, internal("refresh residential asn", err)
	}
	_, _ = s.SyncResidentialPlatforms()
	return status, nil
}

// ListRiskCheckResults returns cached risk scan entries, enriching country codes, OpenASN tags, and subscriptions.
func (s *ControlPlaneService) ListRiskCheckResults(highOnly bool) ([]riskcheck.Result, error) {
	if s == nil || s.RiskScanner == nil {
		return nil, notFound("risk scanner not initialized")
	}

	ipSubs := make(map[string]map[string]struct{})
	if s.Pool != nil && s.SubMgr != nil {
		s.Pool.Range(func(_ node.Hash, entry *node.NodeEntry) bool {
			if entry == nil {
				return true
			}
			ip := entry.GetEgressIP()
			if !ip.IsValid() {
				return true
			}
			ipStr := ip.Unmap().String()
			for _, subID := range entry.SubscriptionIDs() {
				sub := s.SubMgr.Lookup(subID)
				if sub == nil {
					continue
				}
				name := strings.TrimSpace(sub.Name())
				if name == "" {
					continue
				}
				set, ok := ipSubs[ipStr]
				if !ok {
					set = make(map[string]struct{})
					ipSubs[ipStr] = set
				}
				set[name] = struct{}{}
			}
			return true
		})
	}

	items := s.RiskScanner.ListResults(highOnly)
	for i := range items {
		if len(items[i].Tags) == 0 {
			items[i].Tags = riskcheck.NormalizeTags(items[i].IPType, items[i].IsProxy)
		}
		if addr, err := netip.ParseAddr(items[i].IP); err == nil {
			u := addr.Unmap()
			if asnInfo, ok := riskcheck.LookupOpenASN(u); ok {
				items[i].Tags = riskcheck.MergeOpenASNTags(items[i].Tags, asnInfo.Tags)
			}
			if items[i].CountryCode == "" && s.GeoIP != nil {
				items[i].CountryCode = strings.ToLower(s.GeoIP.Lookup(u))
			}
		}
		if subSet, ok := ipSubs[items[i].IP]; ok && len(subSet) > 0 {
			subs := make([]string, 0, len(subSet))
			for name := range subSet {
				subs = append(subs, name)
			}
			sort.Strings(subs)
			items[i].Subscriptions = subs
		}
	}
	return items, nil
}
