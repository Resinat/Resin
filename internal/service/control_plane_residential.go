package service

import (
	"log"
	"net/netip"
	"sort"
	"strings"

	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/routing"
)

// ResidentialPlatformItem summarizes one managed residential ("*_home") platform.
type ResidentialPlatformItem struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Region              string `json:"region"`
	RoutableNodeCount   int    `json:"routable_node_count"`
	UniqueEgressIPCount int    `json:"unique_egress_ip_count"`
}

// ResidentialPlatformsResponse is returned by GET/PUT/sync endpoints.
type ResidentialPlatformsResponse struct {
	Config        platform.ResidentialConfig `json:"config"`
	Platforms     []ResidentialPlatformItem  `json:"platforms"`
	Created       []string                   `json:"created,omitempty"`
	EvictedLeases int                        `json:"evicted_leases,omitempty"`
}

func isISOAlpha2Lower(s string) bool {
	return len(s) == 2 && s[0] >= 'a' && s[0] <= 'z' && s[1] >= 'a' && s[1] <= 'z'
}

func (s *ControlPlaneService) listManagedResidentialPlatforms(suffix string) []ResidentialPlatformItem {
	if s == nil || s.Pool == nil {
		return []ResidentialPlatformItem{}
	}
	lowerSuffix := strings.ToLower(strings.TrimSpace(suffix))
	if lowerSuffix == "" {
		lowerSuffix = "_home"
	}

	var items []ResidentialPlatformItem
	s.Pool.RangePlatforms(func(plat *platform.Platform) bool {
		if plat == nil || plat.ID == platform.DefaultPlatformID {
			return true
		}
		lowerName := strings.ToLower(strings.TrimSpace(plat.Name))
		if len(lowerName) <= len(lowerSuffix) || !strings.HasSuffix(lowerName, lowerSuffix) {
			return true
		}
		region := ""
		if len(plat.RegionFilters) == 1 && !strings.HasPrefix(plat.RegionFilters[0], "!") {
			region = strings.ToLower(plat.RegionFilters[0])
		} else {
			prefix := strings.TrimSuffix(lowerName, lowerSuffix)
			if isISOAlpha2Lower(prefix) {
				region = prefix
			}
		}

		uniqueIPs := make(map[netip.Addr]struct{})
		plat.View().Range(func(h node.Hash) bool {
			if entry, ok := s.Pool.GetEntry(h); ok && entry != nil {
				if ip := entry.GetEgressIP(); ip.IsValid() {
					uniqueIPs[ip.Unmap()] = struct{}{}
				}
			}
			return true
		})

		items = append(items, ResidentialPlatformItem{
			ID:                  plat.ID,
			Name:                plat.Name,
			Region:              region,
			RoutableNodeCount:   plat.View().Size(),
			UniqueEgressIPCount: len(uniqueIPs),
		})
		return true
	})

	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	return items
}

// GetResidentialPlatformsConfig returns the residential auto-platform config and live summary.
func (s *ControlPlaneService) GetResidentialPlatformsConfig() (*ResidentialPlatformsResponse, error) {
	cfg := platform.GetResidentialConfig()
	return &ResidentialPlatformsResponse{
		Config:    cfg,
		Platforms: s.listManagedResidentialPlatforms(cfg.Suffix),
	}, nil
}

// UpdateResidentialPlatformsConfig updates residential settings and immediately syncs platforms & views.
func (s *ControlPlaneService) UpdateResidentialPlatformsConfig(next platform.ResidentialConfig) (*ResidentialPlatformsResponse, error) {
	updated, err := platform.UpdateResidentialConfig(next)
	if err != nil {
		return nil, invalidArg(err.Error())
	}
	return s.syncResidentialPlatformsInternal(updated)
}

// SyncResidentialPlatforms creates missing <region><suffix> platforms (for existing single-region
// platforms + extra_regions), rebuilds all platform views, and evicts leases bound to disqualified IPs.
func (s *ControlPlaneService) SyncResidentialPlatforms() (*ResidentialPlatformsResponse, error) {
	cfg := platform.GetResidentialConfig()
	return s.syncResidentialPlatformsInternal(cfg)
}

func (s *ControlPlaneService) syncResidentialPlatformsInternal(cfg platform.ResidentialConfig) (*ResidentialPlatformsResponse, error) {
	if s == nil || s.Pool == nil {
		return &ResidentialPlatformsResponse{
			Config:    cfg,
			Platforms: []ResidentialPlatformItem{},
		}, nil
	}

	var geoLookup platform.GeoLookupFunc
	if s.GeoIP != nil {
		geoLookup = s.GeoIP.Lookup
	}

	var created []string
	if cfg.Enabled {
		lowerSuffix := strings.ToLower(cfg.Suffix)
		existingNames := make(map[string]struct{})
		targetRegions := make(map[string]bool) // region -> forceCreate (true for explicit extra_regions)

		s.Pool.RangePlatforms(func(plat *platform.Platform) bool {
			if plat == nil {
				return true
			}
			lowerName := strings.ToLower(strings.TrimSpace(plat.Name))
			existingNames[lowerName] = struct{}{}
			if plat.ID == platform.DefaultPlatformID || strings.HasSuffix(lowerName, lowerSuffix) {
				return true
			}
			// Derive single country code from platform's RegionFilters or 2-letter platform name.
			var positiveRegions []string
			for _, rf := range plat.RegionFilters {
				r := strings.ToLower(strings.TrimSpace(rf))
				if r != "" && !strings.HasPrefix(r, "!") && isISOAlpha2Lower(r) {
					positiveRegions = append(positiveRegions, r)
				}
			}
			if len(positiveRegions) == 1 {
				if _, ok := targetRegions[positiveRegions[0]]; !ok {
					targetRegions[positiveRegions[0]] = false
				}
			} else if len(positiveRegions) == 0 && isISOAlpha2Lower(lowerName) {
				if _, ok := targetRegions[lowerName]; !ok {
					targetRegions[lowerName] = false
				}
			}
			return true
		})

		for _, r := range cfg.ExtraRegions {
			code := strings.ToLower(strings.TrimSpace(r))
			if isISOAlpha2Lower(code) {
				targetRegions[code] = true
			}
		}

		// Count which regions currently have at least one healthy qualified residential node.
		regionsWithResidential := make(map[string]bool)
		if geoLookup != nil {
			s.Pool.Range(func(_ node.Hash, entry *node.NodeEntry) bool {
				if entry == nil || !entry.IsHealthy() || !entry.HasLatency() {
					return true
				}
				ip := entry.GetEgressIP()
				if !ip.IsValid() || platform.IsEgressIPBlocked(ip) {
					return true
				}
				if !platform.IsEgressIPQualifiedResidential(ip) {
					return true
				}
				reg := strings.ToLower(strings.TrimSpace(entry.GetRegion(geoLookup)))
				if isISOAlpha2Lower(reg) {
					regionsWithResidential[reg] = true
				}
				return true
			})
		}

		sortedRegions := make([]string, 0, len(targetRegions))
		for r := range targetRegions {
			sortedRegions = append(sortedRegions, r)
		}
		sort.Strings(sortedRegions)

		for _, r := range sortedRegions {
			forceCreate := targetRegions[r]
			if !forceCreate && !regionsWithResidential[r] {
				continue
			}
			name := r + cfg.Suffix
			if _, exists := existingNames[strings.ToLower(name)]; exists {
				continue
			}
			nameCopy := name
			_, createErr := s.CreatePlatform(CreatePlatformRequest{
				Name:          &nameCopy,
				RegionFilters: []string{r},
			})
			if createErr != nil {
				log.Printf("[residential] auto-create platform %q failed: %v", name, createErr)
				continue
			}
			existingNames[strings.ToLower(name)] = struct{}{}
			created = append(created, name)
			log.Printf("[residential] auto-created residential platform %q (region=%s)", name, r)
		}
	}

	// Rebuild all platform views so *_home platforms immediately admit/evict nodes.
	s.Pool.RebuildAllPlatforms()

	// Evict any active leases on *_home platforms whose bound egress IP is no longer qualified.
	evicted := 0
	if s.Router != nil {
		s.Pool.RangePlatforms(func(plat *platform.Platform) bool {
			if plat == nil || !platform.IsResidentialPlatformName(plat.Name) {
				return true
			}
			var staleAccounts []string
			s.Router.RangeLeases(plat.ID, func(account string, lease routing.Lease) bool {
				if !lease.EgressIP.IsValid() || !platform.IsEgressIPQualifiedResidential(lease.EgressIP) {
					staleAccounts = append(staleAccounts, account)
				}
				return true
			})
			for _, acc := range staleAccounts {
				if s.Router.DeleteLease(plat.ID, acc) {
					evicted++
				}
			}
			return true
		})
	}

	return &ResidentialPlatformsResponse{
		Config:        cfg,
		Platforms:     s.listManagedResidentialPlatforms(cfg.Suffix),
		Created:       created,
		EvictedLeases: evicted,
	}, nil
}
