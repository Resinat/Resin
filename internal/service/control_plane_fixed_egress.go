package service

import (
	"net/netip"
	"sort"

	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/routing"
)

// PlatformCandidateEgressIP describes a selectable egress IP within a platform.
type PlatformCandidateEgressIP struct {
	EgressIP  string `json:"egress_ip"`
	Region    string `json:"region"`
	NodeCount int    `json:"node_count"`
}

// PlatformFixedEgressIPResponse represents the pinned egress IP configuration of a platform.
type PlatformFixedEgressIPResponse struct {
	PlatformID         string                      `json:"platform_id"`
	FixedEgressIP      string                      `json:"fixed_egress_ip"`
	FallbackOnFailure  bool                        `json:"fallback_on_failure"`
	FallbackActive     bool                        `json:"fallback_active"`
	RoutableNodeCount  int                         `json:"routable_node_count"`
	EvictedLeases      int                         `json:"evicted_leases,omitempty"`
	AvailableEgressIPs []PlatformCandidateEgressIP `json:"available_egress_ips"`
}

func (s *ControlPlaneService) collectPlatformCandidateEgressIPs(plat *platform.Platform) []PlatformCandidateEgressIP {
	if plat == nil || s.Pool == nil {
		return []PlatformCandidateEgressIP{}
	}
	var geoLookup func(netip.Addr) string
	if s.GeoIP != nil {
		geoLookup = s.GeoIP.Lookup
	}
	type agg struct {
		region string
		count  int
	}
	byIP := make(map[string]*agg)
	plat.View().Range(func(h node.Hash) bool {
		entry, ok := s.Pool.GetEntry(h)
		if !ok || entry == nil {
			return true
		}
		ip := entry.GetEgressIP()
		if !ip.IsValid() {
			return true
		}
		key := ip.Unmap().String()
		item, exists := byIP[key]
		if !exists {
			item = &agg{region: entry.GetRegion(geoLookup)}
			byIP[key] = item
		}
		item.count++
		if item.region == "" {
			item.region = entry.GetRegion(geoLookup)
		}
		return true
	})

	out := make([]PlatformCandidateEgressIP, 0, len(byIP))
	for ip, item := range byIP {
		out = append(out, PlatformCandidateEgressIP{
			EgressIP:  ip,
			Region:    item.region,
			NodeCount: item.count,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodeCount != out[j].NodeCount {
			return out[i].NodeCount > out[j].NodeCount
		}
		return out[i].EgressIP < out[j].EgressIP
	})
	return out
}

func hasCandidateEgressIP(candidates []PlatformCandidateEgressIP, targetIP string) bool {
	for _, c := range candidates {
		if c.EgressIP == targetIP {
			return true
		}
	}
	return false
}

// GetPlatformFixedEgressIP returns the pinned egress IP for a platform.
func (s *ControlPlaneService) GetPlatformFixedEgressIP(platformID string) (*PlatformFixedEgressIPResponse, error) {
	plat, ok := s.Pool.GetPlatform(platformID)
	if !ok || plat == nil {
		return nil, notFound("platform not found")
	}
	fixedIP := ""
	fallbackOnFailure := false
	if fe, ok := platform.GetPlatformFixedEgress(platformID); ok {
		fixedIP = fe.IP.String()
		fallbackOnFailure = fe.Fallback
	}
	candidates := s.collectPlatformCandidateEgressIPs(plat)
	fallbackActive := fixedIP != "" && fallbackOnFailure && !hasCandidateEgressIP(candidates, fixedIP)
	return &PlatformFixedEgressIPResponse{
		PlatformID:         platformID,
		FixedEgressIP:      fixedIP,
		FallbackOnFailure:  fallbackOnFailure,
		FallbackActive:     fallbackActive,
		RoutableNodeCount:  plat.View().Size(),
		AvailableEgressIPs: candidates,
	}, nil
}

// SetPlatformFixedEgressIP pins or clears a platform's egress IP and optionally
// evicts leases pointing to other egress IPs.
func (s *ControlPlaneService) SetPlatformFixedEgressIP(
	platformID string,
	rawIP string,
	fallbackOnFailure bool,
	evictOtherLeases bool,
) (*PlatformFixedEgressIPResponse, error) {
	plat, ok := s.Pool.GetPlatform(platformID)
	if !ok || plat == nil {
		return nil, notFound("platform not found")
	}

	canonical, err := platform.SetPlatformFixedEgressIP(platformID, rawIP, fallbackOnFailure)
	if err != nil {
		return nil, invalidArg(err.Error())
	}

	candidates := s.collectPlatformCandidateEgressIPs(plat)
	fallbackActive := canonical != "" && fallbackOnFailure && !hasCandidateEgressIP(candidates, canonical)

	evicted := 0
	if evictOtherLeases && canonical != "" && !fallbackActive && s.Router != nil {
		targetAddr := netip.MustParseAddr(canonical)
		var accounts []string
		s.Router.RangeLeases(platformID, func(account string, lease routing.Lease) bool {
			if !lease.EgressIP.IsValid() || lease.EgressIP.Unmap() != targetAddr {
				accounts = append(accounts, account)
			}
			return true
		})
		for _, account := range accounts {
			if s.Router.DeleteLease(platformID, account) {
				evicted++
			}
		}
	}

	return &PlatformFixedEgressIPResponse{
		PlatformID:         platformID,
		FixedEgressIP:      canonical,
		FallbackOnFailure:  canonical != "" && fallbackOnFailure,
		FallbackActive:     fallbackActive,
		RoutableNodeCount:  plat.View().Size(),
		EvictedLeases:      evicted,
		AvailableEgressIPs: candidates,
	}, nil
}
