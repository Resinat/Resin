package riskcheck

import (
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const upstreamResidentialASNCSVURL = "https://raw.githubusercontent.com/nanoip-org/residential-asn-dataset/main/data/residential-asns.csv"

// Curated residential ISP ASN baseline (22 countries, ~641 verified residential ISPs).
// Always merged with upstream nanoip-org/residential-asn-dataset updates so vetted Asian/EU/US ISPs are never lost.
//
//go:embed residential_asn_data.json
var embeddedResidentialASNJSON []byte

// ResidentialASNStatus summarizes the curated residential ASN whitelist resource for UI/API display.
type ResidentialASNStatus struct {
	Loaded              bool   `json:"loaded"`
	CountryCount        int    `json:"country_count"`
	ASNCount            int    `json:"asn_count"`
	Source              string `json:"source"`
	RefreshedAt         string `json:"refreshed_at"`
	NextScheduledUpdate string `json:"next_scheduled_update"`
	LastError           string `json:"last_error,omitempty"`
}

type resASNSnapshot struct {
	global      map[uint32]struct{}
	byCC        map[string]map[uint32]struct{}
	asnCount    int
	refreshedAt time.Time
	source      string
}

type resASNDiskCache struct {
	RefreshedAt string              `json:"refreshed_at"`
	Countries   map[string][]string `json:"countries"`
}

type resASNEngine struct {
	mu              sync.Mutex
	cachePath       string
	refreshInterval time.Duration
	lastErr         string
	snap            atomic.Pointer[resASNSnapshot]
	embedded        map[string][]uint32
}

var defaultResASNEngine = &resASNEngine{
	refreshInterval: 24 * time.Hour,
}

var excludedUpstreamASNs = map[uint32]struct{}{
	14593:  {}, // SpaceX Starlink
	174:    {}, // Cogent
	15169:  {}, // Google
	16591:  {}, // Google Fiber
	212238: {}, // Datacamp
}

var excludedUpstreamOrgKeywords = []string{
	"starlink", "space exploration", "datacamp", "cogent",
	"amazon", "google", "cloudflare", "digitalocean",
	"hetzner", "ovh", "linode", "vultr", "oracle",
	"microsoft", "alibaba", "tencent",
}

func isExcludedUpstreamASN(asn uint32, org string) bool {
	if _, bad := excludedUpstreamASNs[asn]; bad {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(org))
	for _, kw := range excludedUpstreamOrgKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func init() {
	base := make(map[string][]uint32, 32)
	var raw map[string][]string
	if err := json.Unmarshal(embeddedResidentialASNJSON, &raw); err == nil {
		for cc, list := range raw {
			code := strings.ToLower(strings.TrimSpace(cc))
			if code == "" {
				continue
			}
			for _, entry := range list {
				if n := ParseASNNumber(entry); n > 0 {
					base[code] = append(base[code], n)
				}
			}
		}
	}
	defaultResASNEngine.embedded = base
	defaultResASNEngine.snap.Store(buildResASNSnapshot(base, nil, time.Time{}, "内置精选"))
}

func buildResASNSnapshot(base map[string][]uint32, extra map[string][]uint32, refreshedAt time.Time, source string) *resASNSnapshot {
	global := make(map[uint32]struct{}, 2000)
	byCC := make(map[string]map[uint32]struct{}, 48)
	addMap := func(src map[string][]uint32) {
		for cc, list := range src {
			code := strings.ToLower(strings.TrimSpace(cc))
			if len(code) != 2 {
				continue
			}
			set, ok := byCC[code]
			if !ok {
				set = make(map[uint32]struct{}, len(list))
				byCC[code] = set
			}
			for _, asn := range list {
				if asn == 0 {
					continue
				}
				set[asn] = struct{}{}
				global[asn] = struct{}{}
			}
		}
	}
	addMap(base)
	addMap(extra)
	totalPairs := 0
	for _, set := range byCC {
		totalPairs += len(set)
	}
	return &resASNSnapshot{
		global:      global,
		byCC:        byCC,
		asnCount:    totalPairs,
		refreshedAt: refreshedAt,
		source:      source,
	}
}

// InitResidentialASN configures disk cache persistence under cacheDir, loads any cached
// upstream dataset immediately, and starts a daily background auto-refresh loop.
func InitResidentialASN(cacheDir string) {
	if strings.TrimSpace(cacheDir) == "" {
		return
	}
	defaultResASNEngine.init(cacheDir)
}

func (e *resASNEngine) init(cacheDir string) {
	e.mu.Lock()
	e.cachePath = filepath.Join(cacheDir, "residential-asn-cache.json")
	e.mu.Unlock()

	if err := e.loadFromDisk(); err != nil && !os.IsNotExist(err) {
		log.Printf("[risk-check] load residential-asn cache failed: %v", err)
	}

	go func() {
		if snap := e.snap.Load(); snap == nil || snap.refreshedAt.IsZero() || time.Since(snap.refreshedAt) >= e.refreshInterval {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			_, err := e.refreshFromUpstream(ctx, upstreamResidentialASNCSVURL)
			cancel()
			if err != nil {
				log.Printf("[risk-check] startup residential-asn refresh failed: %v", err)
			}
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			snap := e.snap.Load()
			if snap == nil || snap.refreshedAt.IsZero() || time.Since(snap.refreshedAt) >= e.refreshInterval {
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				_, err := e.refreshFromUpstream(ctx, upstreamResidentialASNCSVURL)
				cancel()
				if err != nil {
					log.Printf("[risk-check] scheduled residential-asn refresh failed: %v", err)
				}
			}
		}
	}()
}

func (e *resASNEngine) loadFromDisk() error {
	e.mu.Lock()
	path := e.cachePath
	e.mu.Unlock()
	if path == "" {
		return os.ErrNotExist
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var disk resASNDiskCache
	if err := json.Unmarshal(raw, &disk); err != nil {
		return err
	}
	extra := make(map[string][]uint32, len(disk.Countries))
	for cc, list := range disk.Countries {
		for _, s := range list {
			if n := ParseASNNumber(s); n > 0 {
				extra[cc] = append(extra[cc], n)
			}
		}
	}
	ts, _ := time.Parse(time.RFC3339, disk.RefreshedAt)
	snap := buildResASNSnapshot(e.embedded, extra, ts, "内置 + 上游开源库")
	e.snap.Store(snap)
	log.Printf("[risk-check] loaded residential-asn cache: countries=%d asns=%d", len(snap.byCC), snap.asnCount)
	return nil
}

func (e *resASNEngine) refreshFromUpstream(ctx context.Context, csvURL string) (ResidentialASNStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, csvURL, nil)
	if err != nil {
		e.lastErr = err.Error()
		return e.statusLocked(), err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		e.lastErr = err.Error()
		return e.statusLocked(), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("residential-asn http %d", resp.StatusCode)
		e.lastErr = err.Error()
		return e.statusLocked(), err
	}

	reader := csv.NewReader(io.LimitReader(resp.Body, 4*1024*1024))
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		e.lastErr = err.Error()
		return e.statusLocked(), err
	}
	ccIdx, asnIdx, orgIdx := 0, 2, 3
	for i, col := range header {
		switch strings.ToLower(strings.TrimSpace(col)) {
		case "country_code":
			ccIdx = i
		case "asn":
			asnIdx = i
		case "org":
			orgIdx = i
		}
	}

	extra := make(map[string][]uint32, 40)
	parsedCount := 0
	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}
		if ccIdx >= len(rec) || asnIdx >= len(rec) {
			continue
		}
		cc := strings.ToLower(strings.TrimSpace(rec[ccIdx]))
		if len(cc) != 2 {
			continue
		}
		asn := ParseASNNumber(rec[asnIdx])
		if asn == 0 {
			continue
		}
		org := ""
		if orgIdx >= 0 && orgIdx < len(rec) {
			org = rec[orgIdx]
		}
		if isExcludedUpstreamASN(asn, org) {
			continue
		}
		extra[cc] = append(extra[cc], asn)
		parsedCount++
	}
	if parsedCount < 100 {
		err = fmt.Errorf("upstream residential-asn parsed too few entries (%d)", parsedCount)
		e.lastErr = err.Error()
		return e.statusLocked(), err
	}

	now := time.Now().UTC()
	snap := buildResASNSnapshot(e.embedded, extra, now, "内置 + 上游开源库")
	e.snap.Store(snap)
	e.lastErr = ""

	if e.cachePath != "" {
		disk := resASNDiskCache{
			RefreshedAt: now.Format(time.RFC3339),
			Countries:   make(map[string][]string, len(extra)),
		}
		for cc, list := range extra {
			seen := make(map[uint32]struct{}, len(list))
			uniq := make([]uint32, 0, len(list))
			for _, n := range list {
				if _, ok := seen[n]; !ok {
					seen[n] = struct{}{}
					uniq = append(uniq, n)
				}
			}
			sort.Slice(uniq, func(i, j int) bool { return uniq[i] < uniq[j] })
			strs := make([]string, len(uniq))
			for i, n := range uniq {
				strs[i] = fmt.Sprintf("AS%d", n)
			}
			disk.Countries[cc] = strs
		}
		if mkErr := os.MkdirAll(filepath.Dir(e.cachePath), 0o755); mkErr == nil {
			if data, mErr := json.Marshal(disk); mErr == nil {
				tmp := e.cachePath + ".tmp"
				if wErr := os.WriteFile(tmp, data, 0o644); wErr == nil {
					_ = os.Rename(tmp, e.cachePath)
				}
			}
		}
	}

	log.Printf("[risk-check] residential-asn refreshed from upstream: countries=%d asns=%d", len(snap.byCC), snap.asnCount)
	return e.statusLocked(), nil
}

func (e *resASNEngine) statusLocked() ResidentialASNStatus {
	snap := e.snap.Load()
	if snap == nil {
		return ResidentialASNStatus{
			Loaded:    false,
			LastError: e.lastErr,
		}
	}
	refreshedAt := ""
	nextUpdate := ""
	if !snap.refreshedAt.IsZero() {
		refreshedAt = snap.refreshedAt.UTC().Format(time.RFC3339)
		nextUpdate = snap.refreshedAt.Add(e.refreshInterval).UTC().Format(time.RFC3339)
	}
	return ResidentialASNStatus{
		Loaded:              true,
		CountryCount:        len(snap.byCC),
		ASNCount:            snap.asnCount,
		Source:              snap.source,
		RefreshedAt:         refreshedAt,
		NextScheduledUpdate: nextUpdate,
		LastError:           e.lastErr,
	}
}

// GetResidentialASNStatus returns current residential ASN whitelist status.
func GetResidentialASNStatus() ResidentialASNStatus {
	defaultResASNEngine.mu.Lock()
	defer defaultResASNEngine.mu.Unlock()
	return defaultResASNEngine.statusLocked()
}

// RefreshResidentialASNNow forces an immediate refresh from upstream residential-asn-dataset.
func RefreshResidentialASNNow(ctx context.Context) (ResidentialASNStatus, error) {
	return defaultResASNEngine.refreshFromUpstream(ctx, upstreamResidentialASNCSVURL)
}

// ParseASNNumber extracts the numeric ASN from strings like "AS5065", "AS5065 Bunny", or "5065".
func ParseASNNumber(raw string) uint32 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0
	}
	tok := strings.ToUpper(fields[0])
	tok = strings.TrimPrefix(tok, "AS")
	n, err := strconv.ParseUint(tok, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// HasCuratedResidentialCountry reports whether country code cc is covered by the curated dataset.
func HasCuratedResidentialCountry(cc string) bool {
	code := strings.ToLower(strings.TrimSpace(cc))
	if code == "" {
		return false
	}
	snap := defaultResASNEngine.snap.Load()
	if snap == nil {
		return false
	}
	_, ok := snap.byCC[code]
	return ok
}

// IsCuratedResidentialASN reports whether asn is in the curated residential ISP dataset
// (scoped by country code when cc is covered by the dataset).
func IsCuratedResidentialASN(cc string, asn uint32) bool {
	if asn == 0 {
		return false
	}
	snap := defaultResASNEngine.snap.Load()
	if snap == nil {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(cc))
	if code != "" {
		if set, covered := snap.byCC[code]; covered {
			_, ok := set[asn]
			return ok
		}
	}
	_, ok := snap.global[asn]
	return ok
}
