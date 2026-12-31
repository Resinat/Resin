package api

import (
	"net/http"
	"strings"

	"github.com/Resinat/Resin/internal/platform"
	"github.com/Resinat/Resin/internal/riskcheck"
	"github.com/Resinat/Resin/internal/service"
)

func filterBlockedIPsByKeyword(items []service.BlockedIPItemResponse, rawKeyword string) []service.BlockedIPItemResponse {
	keyword := strings.ToLower(strings.TrimSpace(rawKeyword))
	if keyword == "" {
		return items
	}
	filtered := make([]service.BlockedIPItemResponse, 0, len(items))
	for _, item := range items {
		if strings.Contains(strings.ToLower(item.Entry), keyword) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// HandleListBlockedIPs handles GET /api/v1/blocked-ips.
func HandleListBlockedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		items := cp.ListBlockedIPs()
		items = filterBlockedIPsByKeyword(items, r.URL.Query().Get("keyword"))
		pg, ok := parsePaginationOrWriteInvalid(w, r)
		if !ok {
			return
		}
		WritePage(w, http.StatusOK, items, pg)
	}
}

// HandleAddBlockedIPs handles POST /api/v1/blocked-ips.
func HandleAddBlockedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items       []string `json:"items"`
			EvictLeases *bool    `json:"evict_leases"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		evict := true
		if body.EvictLeases != nil {
			evict = *body.EvictLeases
		}
		resp, err := cp.AddBlockedIPs(body.Items, evict)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleReplaceBlockedIPs handles PUT /api/v1/blocked-ips.
func HandleReplaceBlockedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items       []string `json:"items"`
			EvictLeases *bool    `json:"evict_leases"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		evict := true
		if body.EvictLeases != nil {
			evict = *body.EvictLeases
		}
		resp, err := cp.ReplaceBlockedIPs(body.Items, evict)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleDeleteBlockedIP handles DELETE /api/v1/blocked-ips/{entry...}.
func HandleDeleteBlockedIP(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entry := PathParam(r, "entry")
		if strings.TrimSpace(entry) == "" {
			writeInvalidArgument(w, "entry must be provided in path")
			return
		}
		if err := cp.RemoveBlockedIP(entry); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleClearBlockedIPs handles POST /api/v1/blocked-ips/actions/clear.
func HandleClearBlockedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := cp.ClearBlockedIPs(); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleListAllowedIPs handles GET /api/v1/allowed-ips.
func HandleListAllowedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		items := cp.ListAllowedIPs()
		items = filterBlockedIPsByKeyword(items, r.URL.Query().Get("keyword"))
		pg, ok := parsePaginationOrWriteInvalid(w, r)
		if !ok {
			return
		}
		WritePage(w, http.StatusOK, items, pg)
	}
}

// HandleAddAllowedIPs handles POST /api/v1/allowed-ips.
func HandleAddAllowedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []string `json:"items"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		resp, err := cp.AddAllowedIPs(body.Items)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleDeleteAllowedIP handles DELETE /api/v1/allowed-ips/{entry...}.
func HandleDeleteAllowedIP(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entry := PathParam(r, "entry")
		if strings.TrimSpace(entry) == "" {
			writeInvalidArgument(w, "entry must be provided in path")
			return
		}
		if err := cp.RemoveAllowedIP(entry); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleClearAllowedIPs handles POST /api/v1/allowed-ips/actions/clear.
func HandleClearAllowedIPs(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := cp.ClearAllowedIPs(); err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleGetBlacklistStatus handles GET /api/v1/blacklist/status.
func HandleGetBlacklistStatus(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, cp.GetGlobalBlacklistStatus())
	}
}

// HandleSetBlacklistStatus handles PUT /api/v1/blacklist/status.
func HandleSetBlacklistStatus(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IPEnabled     *bool `json:"ip_enabled"`
			RegionEnabled *bool `json:"region_enabled"`
			EvictLeases   *bool `json:"evict_leases"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		if body.IPEnabled == nil && body.RegionEnabled == nil {
			writeInvalidArgument(w, "ip_enabled or region_enabled must be provided")
			return
		}
		evict := true
		if body.EvictLeases != nil {
			evict = *body.EvictLeases
		}
		resp, err := cp.SetGlobalBlacklistSwitches(body.IPEnabled, body.RegionEnabled, evict)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleListBlockedRegions handles GET /api/v1/blocked-regions.
func HandleListBlockedRegions(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		items := cp.ListBlockedRegions()
		WriteJSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
	}
}

// HandleReplaceBlockedRegions handles PUT /api/v1/blocked-regions.
func HandleReplaceBlockedRegions(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Regions     []string `json:"regions"`
			EvictLeases *bool    `json:"evict_leases"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		evict := true
		if body.EvictLeases != nil {
			evict = *body.EvictLeases
		}
		resp, err := cp.ReplaceBlockedRegions(body.Regions, evict)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}


// HandleGetRiskCheckConfig handles GET /api/v1/risk-check/config.
func HandleGetRiskCheckConfig(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := cp.GetRiskCheckConfig()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleUpdateRiskCheckConfig handles PUT /api/v1/risk-check/config.
func HandleUpdateRiskCheckConfig(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body riskcheck.Config
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		resp, err := cp.UpdateRiskCheckConfig(body)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleTriggerRiskCheckScan handles POST /api/v1/risk-check/actions/scan-now.
func HandleTriggerRiskCheckScan(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started, err := cp.TriggerRiskCheckScan()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{
			"started": started,
		})
	}
}

// HandleCheckRiskIPNow handles POST /api/v1/risk-check/actions/check-ip.
func HandleCheckRiskIPNow(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IP string `json:"ip"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		res, err := cp.CheckRiskIPNow(r.Context(), body.IP)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, res)
	}
}

// HandleGetBlocklistsStatus handles GET /api/v1/risk-check/blocklists/status.
func HandleGetBlocklistsStatus(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, cp.GetBlocklistsStatus())
	}
}

// HandleRefreshBlocklistsNow handles POST /api/v1/risk-check/blocklists/actions/update-now.
func HandleRefreshBlocklistsNow(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, err := cp.RefreshBlocklistsNow(r.Context())
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, status)
	}
}

// HandleGetOpenASNStatus handles GET /api/v1/risk-check/openasn/status.
func HandleGetOpenASNStatus(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, cp.GetOpenASNStatus())
	}
}

// HandleRefreshOpenASNNow handles POST /api/v1/risk-check/openasn/actions/update-now.
func HandleRefreshOpenASNNow(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, err := cp.RefreshOpenASNNow(r.Context())
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, status)
	}
}

// HandleGetResidentialASNStatus handles GET /api/v1/risk-check/residential-asn/status.
func HandleGetResidentialASNStatus(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, cp.GetResidentialASNStatus())
	}
}

// HandleRefreshResidentialASNNow handles POST /api/v1/risk-check/residential-asn/actions/update-now.
func HandleRefreshResidentialASNNow(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, err := cp.RefreshResidentialASNNow(r.Context())
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, status)
	}
}

// HandleListRiskCheckResults handles GET /api/v1/risk-check/results.
func HandleListRiskCheckResults(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		highOnly := strings.EqualFold(r.URL.Query().Get("high_only"), "true") || r.URL.Query().Get("high_only") == "1"
		items, err := cp.ListRiskCheckResults(highOnly)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
	}
}

// HandleGetResidentialPlatformsConfig handles GET /api/v1/residential-platforms/config.
func HandleGetResidentialPlatformsConfig(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := cp.GetResidentialPlatformsConfig()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleUpdateResidentialPlatformsConfig handles PUT /api/v1/residential-platforms/config.
func HandleUpdateResidentialPlatformsConfig(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body platform.ResidentialConfig
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		resp, err := cp.UpdateResidentialPlatformsConfig(body)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleSyncResidentialPlatformsNow handles POST /api/v1/residential-platforms/actions/sync-now.
func HandleSyncResidentialPlatformsNow(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := cp.SyncResidentialPlatforms()
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}
