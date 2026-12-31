package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var (
	platformDialRetryMu   sync.RWMutex
	platformDialRetryPath string
	disableDialRetryIDs   = map[string]struct{}{}
)

// InitPlatformDialRetry configures persistence under stateDir and loads
// per-platform stateless dial-retry overrides if present.
func InitPlatformDialRetry(stateDir string) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	path := filepath.Join(stateDir, "platform-dial-retry.json")
	platformDialRetryMu.Lock()
	platformDialRetryPath = path
	platformDialRetryMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var payload struct {
		DisableDialRetryIDs []string `json:"disable_dial_retry_ids"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	next := make(map[string]struct{}, len(payload.DisableDialRetryIDs))
	for _, id := range payload.DisableDialRetryIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			next[trimmed] = struct{}{}
		}
	}
	platformDialRetryMu.Lock()
	disableDialRetryIDs = next
	platformDialRetryMu.Unlock()
}

func persistPlatformDialRetryLocked() error {
	path := platformDialRetryPath
	if path == "" {
		return nil
	}
	ids := make([]string, 0, len(disableDialRetryIDs))
	for k := range disableDialRetryIDs {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		DisableDialRetryIDs []string `json:"disable_dial_retry_ids"`
	}{
		DisableDialRetryIDs: ids,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// IsPlatformDialRetryEnabled reports whether stateless tunnel dial retry is enabled for platformID.
// Defaults to true for all platforms unless explicitly disabled.
func IsPlatformDialRetryEnabled(platformID string) bool {
	if platformID == "" {
		return true
	}
	platformDialRetryMu.RLock()
	_, disabled := disableDialRetryIDs[platformID]
	platformDialRetryMu.RUnlock()
	return !disabled
}

// SetPlatformDialRetryEnabled updates and persists whether stateless dial retry is enabled for platformID.
func SetPlatformDialRetryEnabled(platformID string, enabled bool) error {
	id := strings.TrimSpace(platformID)
	if id == "" {
		return nil
	}
	platformDialRetryMu.Lock()
	defer platformDialRetryMu.Unlock()
	if enabled {
		delete(disableDialRetryIDs, id)
	} else {
		disableDialRetryIDs[id] = struct{}{}
	}
	return persistPlatformDialRetryLocked()
}
