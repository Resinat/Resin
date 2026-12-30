package riskcheck

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oschwald/maxminddb-golang"
)

const openASNMMDBURL = "https://github.com/openasn/openasn/releases/download/latest/openasn.mmdb"

// OpenASNInfo holds the core-v1 classification returned by openasn.mmdb.
type OpenASNInfo struct {
	ASN     uint32
	Country string
	Verdict string
	Org     string
	Tags    []string
	IsProxy bool
}

// OpenASNStatus summarizes the local openasn.mmdb resource for UI/API display.
type OpenASNStatus struct {
	Loaded              bool   `json:"loaded"`
	FileSizeBytes       int64  `json:"file_size_bytes"`
	DBModTime           string `json:"db_mtime"`
	NextScheduledUpdate string `json:"next_scheduled_update"`
	LastError           string `json:"last_error,omitempty"`
}

type openASNRecord struct {
	ASN         uint32 `maxminddb:"asn"`
	Country     string `maxminddb:"country"`
	CoreVerdict string `maxminddb:"core_verdict"`
	ASOrg       string `maxminddb:"as_org"`
	VPNRange    bool   `maxminddb:"vpn_range"`
	VPNProvider bool   `maxminddb:"vpn_provider"`
}

type openASNSnapshot struct {
	reader    *maxminddb.Reader
	mtime     time.Time
	sizeBytes int64
}

type openASNEngine struct {
	mu              sync.Mutex
	filePath        string
	refreshInterval time.Duration
	lastErr         string
	snap            atomic.Pointer[openASNSnapshot]
}

var defaultOpenASNEngine = &openASNEngine{
	refreshInterval: 24 * time.Hour,
}

// InitOpenASN configures the cache directory for openasn.mmdb and loads an existing file if present.
func InitOpenASN(cacheDir string) {
	defaultOpenASNEngine.init(cacheDir)
}

func (e *openASNEngine) init(cacheDir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(cacheDir) == "" {
		return
	}
	e.filePath = filepath.Join(cacheDir, "openasn.mmdb")
	if err := e.openExistingLocked(); err != nil && !os.IsNotExist(err) {
		e.lastErr = err.Error()
		log.Printf("[risk-check] open existing openasn.mmdb failed: %v", err)
	}
}

func (e *openASNEngine) openExistingLocked() error {
	if e.filePath == "" {
		return os.ErrNotExist
	}
	st, err := os.Stat(e.filePath)
	if err != nil {
		return err
	}
	reader, err := maxminddb.Open(e.filePath)
	if err != nil {
		return err
	}
	old := e.snap.Swap(&openASNSnapshot{
		reader:    reader,
		mtime:     st.ModTime().UTC(),
		sizeBytes: st.Size(),
	})
	if old != nil && old.reader != nil {
		_ = old.reader.Close()
	}
	e.lastErr = ""
	log.Printf("[risk-check] loaded openasn.mmdb (%.2f MB)", float64(st.Size())/(1024*1024))
	return nil
}

// LookupOpenASN queries the local openasn.mmdb in O(1) mmap time without network IO.
func LookupOpenASN(ip netip.Addr) (OpenASNInfo, bool) {
	return defaultOpenASNEngine.lookup(ip)
}

func (e *openASNEngine) lookup(ip netip.Addr) (OpenASNInfo, bool) {
	snap := e.snap.Load()
	if snap == nil || snap.reader == nil || !ip.IsValid() {
		return OpenASNInfo{}, false
	}
	stdIP := net.IP(ip.Unmap().AsSlice())
	var rec openASNRecord
	if err := snap.reader.Lookup(stdIP, &rec); err != nil {
		return OpenASNInfo{}, false
	}
	verdict := strings.ToLower(strings.TrimSpace(rec.CoreVerdict))
	if verdict == "" || verdict == "unknown" {
		return OpenASNInfo{}, false
	}
	cc := strings.ToLower(strings.TrimSpace(rec.Country))
	tags, isProxy := mapOpenASNVerdictToTags(verdict, rec.VPNRange || rec.VPNProvider)
	// For countries covered by the curated residential ASN dataset (33 countries, ~1,390 vetted ISPs),
	// drop OpenASN's coarse "residential" tag if the ASN is not in the vetted dataset (e.g. xTom AS3258, Bunny AS5065).
	if rec.ASN > 0 && HasCuratedResidentialCountry(cc) {
		if verdict == "residential_isp" && !IsCuratedResidentialASN(cc, rec.ASN) {
			filtered := make([]string, 0, len(tags))
			for _, t := range tags {
				if t != "residential" {
					filtered = append(filtered, t)
				}
			}
			tags = filtered
		}
	}
	return OpenASNInfo{
		ASN:     rec.ASN,
		Country: cc,
		Verdict: verdict,
		Org:     strings.TrimSpace(rec.ASOrg),
		Tags:    tags,
		IsProxy: isProxy,
	}, true
}

func mapOpenASNVerdictToTags(verdict string, isVPNFlag bool) ([]string, bool) {
	var tags []string
	isProxy := isVPNFlag
	switch verdict {
	case "residential_isp":
		tags = append(tags, "residential")
	case "mobile":
		tags = append(tags, "mobile")
	case "hosting", "enterprise_gateway":
		tags = append(tags, "datacenter")
	case "vpn", "tor":
		tags = append(tags, "proxy")
		isProxy = true
	}
	if isProxy {
		hasProxy := false
		for _, t := range tags {
			if t == "proxy" {
				hasProxy = true
				break
			}
		}
		if !hasProxy {
			tags = append(tags, "proxy")
		}
	}
	return tags, isProxy
}

// MergeTags merges canonical tags without duplicates while preserving order.
func MergeTags(base []string, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, t := range base {
		if t == "" {
			continue
		}
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	for _, t := range extra {
		if t == "" {
			continue
		}
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

// GetOpenASNStatus returns the current status of the local openasn.mmdb database.
func GetOpenASNStatus() OpenASNStatus {
	return defaultOpenASNEngine.status()
}

func (e *openASNEngine) status() OpenASNStatus {
	snap := e.snap.Load()
	e.mu.Lock()
	lastErr := e.lastErr
	e.mu.Unlock()
	if snap == nil || snap.reader == nil {
		return OpenASNStatus{
			Loaded:    false,
			LastError: lastErr,
		}
	}
	return OpenASNStatus{
		Loaded:              true,
		FileSizeBytes:       snap.sizeBytes,
		DBModTime:           snap.mtime.UTC().Format(time.RFC3339),
		NextScheduledUpdate: snap.mtime.Add(e.refreshInterval).UTC().Format(time.RFC3339),
		LastError:           lastErr,
	}
}

// EnsureOpenASNFresh refreshes openasn.mmdb in the background if missing or older than 24h.
func EnsureOpenASNFresh(ctx context.Context) {
	snap := defaultOpenASNEngine.snap.Load()
	if snap != nil && time.Since(snap.mtime) < defaultOpenASNEngine.refreshInterval {
		return
	}
	_, _ = RefreshOpenASNNow(ctx)
}

// RefreshOpenASNNow downloads and atomically installs the latest openasn.mmdb.
func RefreshOpenASNNow(ctx context.Context) (OpenASNStatus, error) {
	if err := defaultOpenASNEngine.downloadAndInstall(ctx, openASNMMDBURL); err != nil {
		return defaultOpenASNEngine.status(), err
	}
	return defaultOpenASNEngine.status(), nil
}

func (e *openASNEngine) downloadAndInstall(ctx context.Context, downloadURL string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.filePath == "" {
		return fmt.Errorf("openasn cache path not initialized")
	}
	if err := os.MkdirAll(filepath.Dir(e.filePath), 0o755); err != nil {
		e.lastErr = err.Error()
		return err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		e.lastErr = err.Error()
		return err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")

	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		e.lastErr = err.Error()
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("openasn download http %d", resp.StatusCode)
		e.lastErr = err.Error()
		return err
	}

	tmpPath := e.filePath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		e.lastErr = err.Error()
		return err
	}
	// Safety cap: 64 MB max for openasn.mmdb (~13 MB expected).
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, 64*1024*1024))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		e.lastErr = copyErr.Error()
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		e.lastErr = closeErr.Error()
		return closeErr
	}
	if written < 1024 {
		_ = os.Remove(tmpPath)
		err = fmt.Errorf("openasn download too small (%d bytes)", written)
		e.lastErr = err.Error()
		return err
	}

	// Validate MMDB before swapping into place.
	testReader, err := maxminddb.Open(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		e.lastErr = fmt.Errorf("invalid openasn.mmdb: %w", err).Error()
		return fmt.Errorf("invalid openasn.mmdb: %w", err)
	}
	_ = testReader.Close()

	if err := os.Rename(tmpPath, e.filePath); err != nil {
		_ = os.Remove(tmpPath)
		e.lastErr = err.Error()
		return err
	}
	return e.openExistingLocked()
}
