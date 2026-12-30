package api

import (
	"net/http"

	"github.com/Resinat/Resin/internal/service"
)

// HandleGetPlatformFixedEgressIP handles GET /api/v1/platforms/{id}/fixed-egress-ip.
func HandleGetPlatformFixedEgressIP(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := PathParam(r, "id")
		resp, err := cp.GetPlatformFixedEgressIP(id)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleSetPlatformFixedEgressIP handles PUT /api/v1/platforms/{id}/fixed-egress-ip.
func HandleSetPlatformFixedEgressIP(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := PathParam(r, "id")
		var body struct {
			FixedEgressIP     string `json:"fixed_egress_ip"`
			FallbackOnFailure bool   `json:"fallback_on_failure"`
			EvictLeases       *bool  `json:"evict_leases"`
		}
		if err := DecodeBody(r, &body); err != nil {
			writeDecodeBodyError(w, err)
			return
		}
		evict := true
		if body.EvictLeases != nil {
			evict = *body.EvictLeases
		}
		resp, err := cp.SetPlatformFixedEgressIP(id, body.FixedEgressIP, body.FallbackOnFailure, evict)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}

// HandleClearPlatformFixedEgressIP handles DELETE /api/v1/platforms/{id}/fixed-egress-ip.
func HandleClearPlatformFixedEgressIP(cp *service.ControlPlaneService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := PathParam(r, "id")
		resp, err := cp.SetPlatformFixedEgressIP(id, "", false, false)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, resp)
	}
}
