package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Resinat/Resin/internal/model"
	"github.com/Resinat/Resin/internal/node"
	"github.com/Resinat/Resin/internal/state"
	"github.com/Resinat/Resin/internal/subscription"
	"github.com/Resinat/Resin/internal/topology"
)

// ------------------------------------------------------------------
// Subscription
// ------------------------------------------------------------------

// SubscriptionUserinfoResponse holds provider-reported traffic quota metadata.
type SubscriptionUserinfoResponse struct {
	Upload    int64  `json:"upload"`
	Download  int64  `json:"download"`
	Total     int64  `json:"total"`
	Expire    string `json:"expire,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// SubscriptionResponse is the API response for a subscription.
type SubscriptionResponse struct {
	ID                      string                        `json:"id"`
	Name                    string                        `json:"name"`
	SourceType              string                        `json:"source_type"`
	URL                     string                        `json:"url"`
	Content                 string                        `json:"content"`
	UpdateInterval          string                        `json:"update_interval"`
	NodeCount               int                           `json:"node_count"`
	HealthyNodeCount        int                           `json:"healthy_node_count"`
	Ephemeral               bool                          `json:"ephemeral"`
	IncrementalAliveNodes   bool                          `json:"incremental_alive_nodes"`
	ChainProxy              bool                          `json:"chain_proxy"`
	ChainRelay              bool                          `json:"chain_relay"`
	EphemeralNodeEvictDelay string                        `json:"ephemeral_node_evict_delay"`
	Enabled                 bool                          `json:"enabled"`
	DefaultRoutingDisabled  bool                          `json:"default_routing_disabled"`
	CreatedAt               string                        `json:"created_at"`
	LastChecked             string                        `json:"last_checked,omitempty"`
	LastUpdated             string                        `json:"last_updated,omitempty"`
	LastError               string                        `json:"last_error,omitempty"`
	Userinfo                *SubscriptionUserinfoResponse `json:"userinfo,omitempty"`
}

func (s *ControlPlaneService) subToResponse(sub *subscription.Subscription) SubscriptionResponse {
	chainProxy, chainRelay := sub.ChainConfig()
	nodeCount := 0
	healthyNodeCount := 0
	var isHealthyAndEnabled func(*node.NodeEntry) bool
	if sub.Enabled() && s != nil && s.Pool != nil {
		isHealthyAndEnabled = s.Pool.MakeHealthyAndEnabledEvaluator()
	}
	if managed := sub.ManagedNodes(); managed != nil {
		managed.RangeNodes(func(h node.Hash, n subscription.ManagedNode) bool {
			if n.Evicted {
				return true
			}
			nodeCount++
			if isHealthyAndEnabled != nil {
				entry, ok := s.Pool.GetEntry(h)
				if ok && isHealthyAndEnabled(entry) {
					healthyNodeCount++
				}
			}
			return true
		})
	}

	resp := SubscriptionResponse{
		ID:                      sub.ID,
		Name:                    sub.Name(),
		SourceType:              sub.SourceType(),
		URL:                     sub.URL(),
		Content:                 sub.Content(),
		UpdateInterval:          time.Duration(sub.UpdateIntervalNs()).String(),
		NodeCount:               nodeCount,
		HealthyNodeCount:        healthyNodeCount,
		Ephemeral:               sub.Ephemeral(),
		IncrementalAliveNodes:   sub.IncrementalAliveNodes(),
		ChainProxy:              chainProxy,
		ChainRelay:              chainRelay,
		EphemeralNodeEvictDelay: time.Duration(sub.EphemeralNodeEvictDelayNs()).String(),
		Enabled:                 sub.Enabled(),
		DefaultRoutingDisabled:  sub.DefaultRoutingDisabled(),
		CreatedAt:               time.Unix(0, sub.CreatedAtNs).UTC().Format(time.RFC3339Nano),
	}
	if lc := sub.LastCheckedNs.Load(); lc > 0 {
		resp.LastChecked = time.Unix(0, lc).UTC().Format(time.RFC3339Nano)
	}
	if lu := sub.LastUpdatedNs.Load(); lu > 0 {
		resp.LastUpdated = time.Unix(0, lu).UTC().Format(time.RFC3339Nano)
	}
	resp.LastError = sub.GetLastError()
	if ui := sub.Userinfo(); ui != nil {
		uiResp := &SubscriptionUserinfoResponse{
			Upload:   ui.Upload,
			Download: ui.Download,
			Total:    ui.Total,
		}
		if ui.Expire > 0 {
			uiResp.Expire = time.Unix(ui.Expire, 0).UTC().Format(time.RFC3339)
		}
		if ui.UpdatedAtNs > 0 {
			uiResp.UpdatedAt = time.Unix(0, ui.UpdatedAtNs).UTC().Format(time.RFC3339Nano)
		}
		resp.Userinfo = uiResp
	}
	return resp
}

// ListSubscriptions returns all subscriptions, optionally filtered by enabled.
func (s *ControlPlaneService) ListSubscriptions(enabled *bool) ([]SubscriptionResponse, error) {
	var result []SubscriptionResponse
	s.SubMgr.Range(func(id string, sub *subscription.Subscription) bool {
		if enabled != nil && sub.Enabled() != *enabled {
			return true
		}
		result = append(result, s.subToResponse(sub))
		return true
	})
	if result == nil {
		result = []SubscriptionResponse{}
	}
	return result, nil
}

// GetSubscription returns a single subscription by ID.
func (s *ControlPlaneService) GetSubscription(id string) (*SubscriptionResponse, error) {
	sub := s.SubMgr.Lookup(id)
	if sub == nil {
		return nil, notFound("subscription not found")
	}
	r := s.subToResponse(sub)
	return &r, nil
}

// CreateSubscriptionRequest holds create subscription parameters.
type CreateSubscriptionRequest struct {
	Name                    *string `json:"name"`
	SourceType              *string `json:"source_type"`
	URL                     *string `json:"url"`
	Content                 *string `json:"content"`
	UpdateInterval          *string `json:"update_interval"`
	Enabled                 *bool   `json:"enabled"`
	DefaultRoutingDisabled  *bool   `json:"default_routing_disabled"`
	Ephemeral               *bool   `json:"ephemeral"`
	IncrementalAliveNodes   *bool   `json:"incremental_alive_nodes"`
	ChainProxy              *bool   `json:"chain_proxy"`
	ChainRelay              *bool   `json:"chain_relay"`
	EphemeralNodeEvictDelay *string `json:"ephemeral_node_evict_delay"`
}

const minSubscriptionUpdateInterval = 30 * time.Second
const defaultSubscriptionEphemeralNodeEvictDelay = 72 * time.Hour

func parseSubscriptionSourceType(raw *string) (string, *ServiceError) {
	if raw == nil {
		return subscription.SourceTypeRemote, nil
	}
	value := strings.ToLower(strings.TrimSpace(*raw))
	switch value {
	case subscription.SourceTypeRemote, subscription.SourceTypeLocal:
		return value, nil
	default:
		return "", invalidArg("source_type: must be remote or local")
	}
}

// CreateSubscription creates a new subscription.
func (s *ControlPlaneService) CreateSubscription(req CreateSubscriptionRequest) (*SubscriptionResponse, error) {
	if req.Name == nil || strings.TrimSpace(*req.Name) == "" {
		return nil, invalidArg("name is required")
	}
	name := strings.TrimSpace(*req.Name)

	sourceType, verr := parseSubscriptionSourceType(req.SourceType)
	if verr != nil {
		return nil, verr
	}

	subURL := ""
	content := ""
	switch sourceType {
	case subscription.SourceTypeRemote:
		if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
			return nil, invalidArg("url is required for remote subscription")
		}
		subURL = strings.TrimSpace(*req.URL)
		if _, verr := parseHTTPAbsoluteURL("url", subURL); verr != nil {
			return nil, verr
		}
		if req.Content != nil && strings.TrimSpace(*req.Content) != "" {
			return nil, invalidArg("content is not allowed for remote subscription")
		}
	case subscription.SourceTypeLocal:
		if req.Content == nil || strings.TrimSpace(*req.Content) == "" {
			return nil, invalidArg("content is required for local subscription")
		}
		content = *req.Content
		if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
			return nil, invalidArg("url is not allowed for local subscription")
		}
	default:
		return nil, invalidArg("source_type: must be remote or local")
	}

	updateInterval := 5 * time.Minute
	if req.UpdateInterval != nil {
		d, err := time.ParseDuration(*req.UpdateInterval)
		if err != nil {
			return nil, invalidArg("update_interval: " + err.Error())
		}
		if d < minSubscriptionUpdateInterval {
			return nil, invalidArg("update_interval: must be >= 30s")
		}
		updateInterval = d
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	defaultRoutingDisabled := false
	if req.DefaultRoutingDisabled != nil {
		defaultRoutingDisabled = *req.DefaultRoutingDisabled
	}
	ephemeral := false
	if req.Ephemeral != nil {
		ephemeral = *req.Ephemeral
	}
	incrementalAliveNodes := false
	if req.IncrementalAliveNodes != nil {
		incrementalAliveNodes = *req.IncrementalAliveNodes
	}
	chainProxy, chainRelay := false, false
	if req.ChainProxy != nil {
		chainProxy = *req.ChainProxy
	}
	if req.ChainRelay != nil {
		chainRelay = *req.ChainRelay
	}
	if chainProxy && chainRelay {
		return nil, invalidArg("chain_proxy and chain_relay are mutually exclusive")
	}
	ephemeralNodeEvictDelay := defaultSubscriptionEphemeralNodeEvictDelay
	if req.EphemeralNodeEvictDelay != nil {
		d, err := time.ParseDuration(*req.EphemeralNodeEvictDelay)
		if err != nil {
			return nil, invalidArg("ephemeral_node_evict_delay: " + err.Error())
		}
		if d < 0 {
			return nil, invalidArg("ephemeral_node_evict_delay: must be non-negative")
		}
		ephemeralNodeEvictDelay = d
	}

	id := uuid.New().String()
	now := time.Now().UnixNano()

	ms := model.Subscription{
		ID:                        id,
		Name:                      name,
		SourceType:                sourceType,
		URL:                       subURL,
		Content:                   content,
		UpdateIntervalNs:          int64(updateInterval),
		Enabled:                   enabled,
		DefaultRoutingDisabled:    defaultRoutingDisabled,
		Ephemeral:                 ephemeral,
		IncrementalAliveNodes:     incrementalAliveNodes,
		ChainProxy:                chainProxy,
		ChainRelay:                chainRelay,
		EphemeralNodeEvictDelayNs: int64(ephemeralNodeEvictDelay),
		CreatedAtNs:               now,
		UpdatedAtNs:               now,
	}
	if err := s.Engine.UpsertSubscription(ms); err != nil {
		return nil, internal("persist subscription", err)
	}

	sub := subscription.NewSubscription(id, name, subURL, enabled, ephemeral)
	sub.SetFetchConfig(subURL, int64(updateInterval))
	sub.SetSourceType(sourceType)
	sub.SetContent(content)
	sub.SetIncrementalAliveNodes(incrementalAliveNodes)
	sub.SetDefaultRoutingDisabled(defaultRoutingDisabled)
	sub.SetChainConfig(chainProxy, chainRelay)
	sub.SetEphemeralNodeEvictDelayNs(int64(ephemeralNodeEvictDelay))
	sub.CreatedAtNs = now
	sub.UpdatedAtNs = now
	s.SubMgr.Register(sub)

	r := s.subToResponse(sub)
	return &r, nil
}

// UpdateSubscription applies a constrained partial patch to a subscription.
// This is not RFC 7396 JSON Merge Patch: patch must be a non-empty object and
// null values are rejected.
func (s *ControlPlaneService) UpdateSubscription(id string, patchJSON json.RawMessage) (*SubscriptionResponse, error) {
	sub := s.SubMgr.Lookup(id)
	if sub == nil {
		return nil, notFound("subscription not found")
	}
	var result *SubscriptionResponse
	var updateErr error
	var effects subscriptionUpdateEffects
	sub.WithOpLock(func() {
		if s.SubMgr.Lookup(id) != sub {
			updateErr = notFound("subscription not found")
			return
		}
		result, updateErr = s.updateSubscriptionLocked(sub, patchJSON, &effects)
	})
	if updateErr != nil {
		return nil, updateErr
	}
	if s.Pool != nil && effects.chainChanged {
		sub.ManagedNodes().RangeNodes(func(hash node.Hash, managed subscription.ManagedNode) bool {
			if !managed.Evicted {
				s.Pool.ReconcileNodeRole(hash)
			}
			return true
		})
	}
	if s.Pool != nil && effects.viewsChanged {
		s.Pool.RebuildAllPlatforms()
	}
	if s.Scheduler != nil {
		s.Scheduler.RecheckNodes(effects.reenabled)
		if effects.refresh {
			go s.Scheduler.UpdateSubscription(sub)
		}
	}
	if result != nil {
		response := s.subToResponse(sub)
		result = &response
	}
	return result, nil
}

type subscriptionUpdateEffects struct {
	chainChanged, viewsChanged, refresh bool
	reenabled                           []node.Hash
}

// The subscription operation lock spans merge, validation, durable write and
// publication. External rebuild/probe callbacks run after releasing it.
func (s *ControlPlaneService) updateSubscriptionLocked(sub *subscription.Subscription, patchJSON json.RawMessage, effects *subscriptionUpdateEffects) (*SubscriptionResponse, error) {
	id := sub.ID
	patch, verr := parseMergePatch(patchJSON)
	if verr != nil {
		return nil, verr
	}
	if err := patch.validateFields(subscriptionPatchAllowedFields, func(key string) string {
		return fmt.Sprintf("field %q is read-only or unknown", key)
	}); err != nil {
		return nil, err
	}

	// Track what changed for side-effects.
	nameChanged := false
	enabledChanged := false
	urlChanged := false
	contentChanged := false
	sourceType := sub.SourceType()

	newName := sub.Name()
	if nameStr, ok, err := patch.optionalNonEmptyString("name"); err != nil {
		return nil, err
	} else if ok {
		newName = nameStr
		if newName != sub.Name() {
			nameChanged = true
		}
	}

	newURL := sub.URL()
	if urlStr, ok, err := patch.optionalString("url"); err != nil {
		return nil, err
	} else if ok {
		if sourceType != subscription.SourceTypeRemote {
			return nil, invalidArg("url: field is not allowed for local subscription")
		}
		if _, verr := parseHTTPAbsoluteURL("url", urlStr); verr != nil {
			return nil, verr
		}
		newURL = urlStr
		if newURL != sub.URL() {
			urlChanged = true
		}
	}

	newContent := sub.Content()
	if contentStr, ok, err := patch.optionalString("content"); err != nil {
		return nil, err
	} else if ok {
		if sourceType != subscription.SourceTypeLocal {
			return nil, invalidArg("content: field is not allowed for remote subscription")
		}
		if strings.TrimSpace(contentStr) == "" {
			return nil, invalidArg("content: must be a non-empty string")
		}
		newContent = contentStr
		if newContent != sub.Content() {
			contentChanged = true
		}
	}

	newInterval := sub.UpdateIntervalNs()
	if d, ok, err := patch.optionalDurationString("update_interval"); err != nil {
		return nil, err
	} else if ok {
		if d < minSubscriptionUpdateInterval {
			return nil, invalidArg("update_interval: must be >= 30s")
		}
		newInterval = int64(d)
	}

	newEnabled := sub.Enabled()
	if b, ok, err := patch.optionalBool("enabled"); err != nil {
		return nil, err
	} else if ok {
		if b != newEnabled {
			enabledChanged = true
		}
		newEnabled = b
	}

	oldDefaultRoutingDisabled := sub.DefaultRoutingDisabled()
	newDefaultRoutingDisabled := oldDefaultRoutingDisabled
	if b, ok, err := patch.optionalBool("default_routing_disabled"); err != nil {
		return nil, err
	} else if ok {
		newDefaultRoutingDisabled = b
	}

	newEphemeral := sub.Ephemeral()
	if b, ok, err := patch.optionalBool("ephemeral"); err != nil {
		return nil, err
	} else if ok {
		newEphemeral = b
	}

	newIncrementalAliveNodes := sub.IncrementalAliveNodes()
	if b, ok, err := patch.optionalBool("incremental_alive_nodes"); err != nil {
		return nil, err
	} else if ok {
		newIncrementalAliveNodes = b
	}
	oldChainProxy, oldChainRelay := sub.ChainConfig()
	newChainProxy, newChainRelay := oldChainProxy, oldChainRelay
	if b, ok, err := patch.optionalBool("chain_proxy"); err != nil {
		return nil, err
	} else if ok {
		newChainProxy = b
	}
	if b, ok, err := patch.optionalBool("chain_relay"); err != nil {
		return nil, err
	} else if ok {
		newChainRelay = b
	}
	if newChainProxy && newChainRelay {
		return nil, invalidArg("chain_proxy and chain_relay are mutually exclusive")
	}

	newEphemeralNodeEvictDelay := sub.EphemeralNodeEvictDelayNs()
	if d, ok, err := patch.optionalDurationString("ephemeral_node_evict_delay"); err != nil {
		return nil, err
	} else if ok {
		if d < 0 {
			return nil, invalidArg("ephemeral_node_evict_delay: must be non-negative")
		}
		newEphemeralNodeEvictDelay = int64(d)
	}

	now := time.Now().UnixNano()
	ms := model.Subscription{
		ID:                        id,
		Name:                      newName,
		SourceType:                sourceType,
		URL:                       newURL,
		Content:                   newContent,
		UpdateIntervalNs:          newInterval,
		Enabled:                   newEnabled,
		DefaultRoutingDisabled:    newDefaultRoutingDisabled,
		Ephemeral:                 newEphemeral,
		IncrementalAliveNodes:     newIncrementalAliveNodes,
		ChainProxy:                newChainProxy,
		ChainRelay:                newChainRelay,
		EphemeralNodeEvictDelayNs: newEphemeralNodeEvictDelay,
		CreatedAtNs:               sub.CreatedAtNs,
		UpdatedAtNs:               now,
	}
	if err := s.Engine.UpsertSubscription(ms); err != nil {
		return nil, internal("persist subscription", err)
	}
	if enabledChanged && newEnabled && s.Pool != nil {
		sub.ManagedNodes().RangeNodes(func(hash node.Hash, managed subscription.ManagedNode) bool {
			if !managed.Evicted && s.Pool.IsNodeDisabled(hash) {
				effects.reenabled = append(effects.reenabled, hash)
			}
			return true
		})
	}

	// Apply side-effects via scheduler.
	sub.SetFetchConfig(newURL, newInterval)
	sub.SetContent(newContent)
	sub.SetEphemeral(newEphemeral)
	sub.SetIncrementalAliveNodes(newIncrementalAliveNodes)
	sub.SetChainConfig(newChainProxy, newChainRelay)
	sub.SetName(newName)
	sub.SetEnabled(newEnabled)
	sub.SetDefaultRoutingDisabled(newDefaultRoutingDisabled)
	sub.SetEphemeralNodeEvictDelayNs(newEphemeralNodeEvictDelay)
	sub.UpdatedAtNs = now
	if urlChanged {
		sub.SetUserinfo(nil)
		if s.Engine != nil {
			s.Engine.MarkSubscriptionUserinfoDelete(sub.ID)
		}
	}

	effects.chainChanged = oldChainProxy != newChainProxy || oldChainRelay != newChainRelay
	effects.viewsChanged = nameChanged || enabledChanged || oldDefaultRoutingDisabled != newDefaultRoutingDisabled
	effects.refresh = urlChanged || contentChanged

	r := s.subToResponse(sub)
	return &r, nil
}

// DeleteSubscription deletes a subscription and evicts its nodes.
func (s *ControlPlaneService) DeleteSubscription(id string) error {
	sub := s.SubMgr.Lookup(id)
	if sub == nil {
		return notFound("subscription not found")
	}

	var (
		managedHashes []node.Hash
		deleteErr     error
	)

	// Keep delete atomic across persistence + in-memory runtime state:
	// if DB delete fails, do not mutate runtime subscription/node state.
	sub.WithOpLock(func() {
		// Re-check under lock in case another goroutine removed it between
		// the initial Lookup and lock acquisition.
		lockedSub := s.SubMgr.Lookup(id)
		if lockedSub == nil {
			deleteErr = notFound("subscription not found")
			return
		}

		lockedSub.ManagedNodes().RangeNodes(func(h node.Hash, _ subscription.ManagedNode) bool {
			managedHashes = append(managedHashes, h)
			return true
		})

		if err := s.Engine.DeleteSubscription(id); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				deleteErr = notFound("subscription not found")
			} else {
				deleteErr = internal("delete subscription", err)
			}
			return
		}

		// Persist succeeded; now apply in-memory cleanup.
		for _, h := range managedHashes {
			s.Pool.RemoveNodeFromSub(h, id)
		}
		s.SubMgr.Unregister(id)
		if s.Engine != nil {
			s.Engine.MarkSubscriptionUserinfoDelete(id)
		}
	})

	return deleteErr
}

// RefreshSubscription triggers an immediate subscription refresh (blocks).
func (s *ControlPlaneService) RefreshSubscription(id string) error {
	sub := s.SubMgr.Lookup(id)
	if sub == nil {
		return notFound("subscription not found")
	}
	s.Scheduler.UpdateSubscription(sub)
	return nil
}

// CleanupSubscriptionCircuitOpenNodes removes problematic nodes from a subscription.
// It marks nodes as evicted (while keeping managed hashes) for nodes currently
// circuit-open, and nodes with no outbound while carrying a non-empty last error.
func (s *ControlPlaneService) CleanupSubscriptionCircuitOpenNodes(id string) (int, error) {
	return s.cleanupSubscriptionCircuitOpenNodesWithHook(id, nil)
}

// cleanupSubscriptionCircuitOpenNodesWithHook performs cleanup with an optional
// hook between first scan and second confirmation scan. The hook is only used
// by tests to simulate TOCTOU recovery.
func (s *ControlPlaneService) cleanupSubscriptionCircuitOpenNodesWithHook(
	id string,
	betweenScans func(),
) (int, error) {
	sub := s.SubMgr.Lookup(id)
	if sub == nil {
		return 0, notFound("subscription not found")
	}

	var (
		cleanedCount int
		evicted      []node.Hash
		cleanupErr   error
	)

	sub.WithOpLock(func() {
		// Re-check under lock in case another goroutine deleted the subscription
		// between lookup and lock acquisition.
		lockedSub := s.SubMgr.Lookup(id)
		if lockedSub == nil {
			cleanupErr = notFound("subscription not found")
			return
		}

		cleanedCount, evicted = topology.CleanupSubscriptionNodesWithConfirmNoLock(
			lockedSub,
			s.Pool,
			shouldCleanupSubscriptionNode,
			betweenScans,
		)
	})
	if cleanupErr != nil {
		return 0, cleanupErr
	}

	if s.Engine != nil {
		for _, h := range evicted {
			s.Engine.MarkSubscriptionNode(id, h.Hex())
		}
	}

	return cleanedCount, nil
}

func shouldCleanupSubscriptionNode(entry *node.NodeEntry) bool {
	if entry == nil {
		return false
	}
	return entry.IsCircuitOpen() || (!entry.HasOutbound() && entry.GetLastError() != "")
}
