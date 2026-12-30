package riskcheck

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type blocklistFeed struct {
	Name       string
	URL        string
	BaseScore  int
	IsProxy    bool
	MaxEntries int
}

// Curated lightweight high-signal open-source IP/CIDR blocklists.
// Total resident memory stays ~3-6 MB via compact netip.Addr/Prefix + uint16 bitmask storage.
var defaultBlocklistFeeds = []blocklistFeed{
	{
		Name:       "Spamhaus DROP",
		URL:        "https://www.spamhaus.org/drop/drop.txt",
		BaseScore:  90,
		MaxEntries: 10000,
	},
	{
		Name:       "FireHOL L1",
		URL:        "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/firehol_level1.netset",
		BaseScore:  85,
		MaxEntries: 15000,
	},
	{
		Name:       "IPsum L3+",
		URL:        "https://raw.githubusercontent.com/stamparm/ipsum/master/levels/3.txt",
		BaseScore:  80,
		MaxEntries: 50000,
	},
	{
		Name:       "proxifly",
		URL:        "https://cdn.jsdelivr.net/gh/proxifly/free-proxy-list@main/proxies/all/data.txt",
		BaseScore:  80,
		IsProxy:    true,
		MaxEntries: 30000,
	},
	{
		Name:       "Blocklist.de",
		URL:        "https://lists.blocklist.de/lists/all.txt",
		BaseScore:  75,
		MaxEntries: 40000,
	},
	{
		Name:       "Stop Forum Spam",
		URL:        "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/stopforumspam_7d.ipset",
		BaseScore:  75,
		MaxEntries: 40000,
	},
}

type blocklistPrefix struct {
	prefix netip.Prefix
	mask   uint16
}

type BlocklistFeedStatus struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	IPs    int    `json:"ips"`
	CIDRs  int    `json:"cidrs"`
	Loaded bool   `json:"loaded"`
	Error  string `json:"error,omitempty"`
}

type BlocklistsStatus struct {
	Loaded              bool                  `json:"loaded"`
	LoadedFeeds         int                   `json:"loaded_feeds"`
	TotalFeeds          int                   `json:"total_feeds"`
	IPCount             int                   `json:"ip_count"`
	CIDRCount           int                   `json:"cidr_count"`
	RefreshedAt         string                `json:"refreshed_at"`
	NextScheduledUpdate string                `json:"next_scheduled_update"`
	Feeds               []BlocklistFeedStatus `json:"feeds"`
}

type blocklistSnapshot struct {
	ips          map[netip.Addr]uint16
	prefixes     []blocklistPrefix
	loadedFeeds  int
	totalFeeds   int
	refreshedAt  time.Time
	partialError bool
	feedStats    []BlocklistFeedStatus
}

type blocklistEngine struct {
	feeds           []blocklistFeed
	refreshInterval time.Duration
	retryInterval   time.Duration

	snap      atomic.Pointer[blocklistSnapshot]
	refreshMu sync.Mutex
	cacheMu   sync.RWMutex
	cachePath string
}

type blocklistDiskCache struct {
	LoadedFeeds  int                   `json:"loaded_feeds"`
	TotalFeeds   int                   `json:"total_feeds"`
	RefreshedAt  string                `json:"refreshed_at"`
	PartialError bool                  `json:"partial_error"`
	FeedStats    []BlocklistFeedStatus `json:"feed_stats"`
	IPs          map[string]uint16     `json:"ips"`
	Prefixes     map[string]uint16     `json:"prefixes"`
}

var defaultBlocklistEngine = newBlocklistEngine(defaultBlocklistFeeds, 24*time.Hour, 30*time.Minute)

// InitBlocklists configures disk persistence for the built-in open-source blocklists
// under cacheDir, loads any existing snapshot immediately, and triggers a background
// refresh if the cache is missing or stale.
func InitBlocklists(cacheDir string) {
	if strings.TrimSpace(cacheDir) == "" {
		return
	}
	path := filepath.Join(cacheDir, "open-blocklists-cache.json.gz")
	defaultBlocklistEngine.SetCachePath(path)
	if err := defaultBlocklistEngine.LoadFromDisk(); err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[risk-check] failed to load blocklists disk cache %s: %v", path, err)
		}
	}
	if snap := defaultBlocklistEngine.snap.Load(); snap == nil || defaultBlocklistEngine.needsRefresh(snap) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if _, err := defaultBlocklistEngine.EnsureFresh(ctx, nil); err != nil {
				log.Printf("[risk-check] startup blocklists refresh failed: %v", err)
			}
		}()
	}
}

func (e *blocklistEngine) SetCachePath(path string) {
	e.cacheMu.Lock()
	e.cachePath = path
	e.cacheMu.Unlock()
}

func (e *blocklistEngine) getCachePath() string {
	e.cacheMu.RLock()
	defer e.cacheMu.RUnlock()
	return e.cachePath
}

func (e *blocklistEngine) saveToDisk(snap *blocklistSnapshot) error {
	path := e.getCachePath()
	if path == "" || snap == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	disk := blocklistDiskCache{
		LoadedFeeds:  snap.loadedFeeds,
		TotalFeeds:   snap.totalFeeds,
		RefreshedAt:  snap.refreshedAt.UTC().Format(time.RFC3339),
		PartialError: snap.partialError,
		FeedStats:    snap.feedStats,
		IPs:          make(map[string]uint16, len(snap.ips)),
		Prefixes:     make(map[string]uint16, len(snap.prefixes)),
	}
	for addr, mask := range snap.ips {
		disk.IPs[addr.String()] = mask
	}
	for _, p := range snap.prefixes {
		disk.Prefixes[p.prefix.String()] = p.mask
	}

	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	encErr := json.NewEncoder(gz).Encode(&disk)
	gzCloseErr := gz.Close()
	fCloseErr := f.Close()
	if encErr != nil {
		_ = os.Remove(tmp)
		return encErr
	}
	if gzCloseErr != nil {
		_ = os.Remove(tmp)
		return gzCloseErr
	}
	if fCloseErr != nil {
		_ = os.Remove(tmp)
		return fCloseErr
	}
	return os.Rename(tmp, path)
}

func (e *blocklistEngine) LoadFromDisk() error {
	path := e.getCachePath()
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	var disk blocklistDiskCache
	if err := json.NewDecoder(gz).Decode(&disk); err != nil {
		return err
	}
	refreshedAt, err := time.Parse(time.RFC3339, disk.RefreshedAt)
	if err != nil {
		refreshedAt = time.Now().UTC()
	}
	ips := make(map[netip.Addr]uint16, len(disk.IPs))
	for s, mask := range disk.IPs {
		if addr, err := netip.ParseAddr(s); err == nil {
			ips[addr.Unmap()] = mask
		}
	}
	prefixes := make([]blocklistPrefix, 0, len(disk.Prefixes))
	for s, mask := range disk.Prefixes {
		if pfx, err := netip.ParsePrefix(s); err == nil {
			prefixes = append(prefixes, blocklistPrefix{prefix: pfx.Masked(), mask: mask})
		}
	}
	totalFeeds := disk.TotalFeeds
	if totalFeeds <= 0 {
		totalFeeds = len(e.feeds)
	}
	snap := &blocklistSnapshot{
		ips:          ips,
		prefixes:     prefixes,
		loadedFeeds:  disk.LoadedFeeds,
		totalFeeds:   totalFeeds,
		refreshedAt:  refreshedAt,
		partialError: disk.PartialError,
		feedStats:    disk.FeedStats,
	}
	e.snap.Store(snap)
	log.Printf("[risk-check] blocklists loaded from disk cache: feeds=%d/%d ips=%d cidrs=%d", snap.loadedFeeds, snap.totalFeeds, len(ips), len(prefixes))
	return nil
}

func newBlocklistEngine(feeds []blocklistFeed, refreshInterval, retryInterval time.Duration) *blocklistEngine {
	return &blocklistEngine{
		feeds:           feeds,
		refreshInterval: refreshInterval,
		retryInterval:   retryInterval,
	}
}

// EnsureFresh refreshes the in-memory blocklist snapshot if it is empty or older than TTL.
func (e *blocklistEngine) EnsureFresh(ctx context.Context, client *http.Client) (*blocklistSnapshot, error) {
	if snap := e.snap.Load(); snap != nil && !e.needsRefresh(snap) {
		return snap, nil
	}
	return e.refresh(ctx, client, false)
}

// ForceRefresh unconditionally re-fetches all open-source blocklist feeds.
func (e *blocklistEngine) ForceRefresh(ctx context.Context, client *http.Client) (*blocklistSnapshot, error) {
	return e.refresh(ctx, client, true)
}

func (e *blocklistEngine) refresh(ctx context.Context, client *http.Client, force bool) (*blocklistSnapshot, error) {
	e.refreshMu.Lock()
	defer e.refreshMu.Unlock()

	if !force {
		if snap := e.snap.Load(); snap != nil && !e.needsRefresh(snap) {
			return snap, nil
		}
	}

	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}

	ips := make(map[netip.Addr]uint16, 32768)
	prefixMasks := make(map[netip.Prefix]uint16, 4096)
	loaded := 0
	var lastErr error
	feedStats := make([]BlocklistFeedStatus, 0, len(e.feeds))

	for idx, feed := range e.feeds {
		if idx >= 16 {
			break
		}
		bit := uint16(1 << idx)
		nIPs, nCIDRs, err := fetchAndParseFeed(ctx, client, feed, bit, ips, prefixMasks)
		stat := BlocklistFeedStatus{
			Name:  feed.Name,
			URL:   feed.URL,
			IPs:   nIPs,
			CIDRs: nCIDRs,
		}
		if err != nil {
			lastErr = err
			stat.Error = err.Error()
			log.Printf("[risk-check] blocklist feed %s failed: %v", feed.Name, err)
		} else {
			stat.Loaded = true
			loaded++
		}
		feedStats = append(feedStats, stat)
	}

	if loaded == 0 {
		if prev := e.snap.Load(); prev != nil && !force {
			return prev, nil
		}
		if lastErr != nil {
			return nil, fmt.Errorf("all blocklist feeds failed: %w", lastErr)
		}
		return nil, fmt.Errorf("no blocklist feeds loaded")
	}

	prefixes := make([]blocklistPrefix, 0, len(prefixMasks))
	for pfx, mask := range prefixMasks {
		prefixes = append(prefixes, blocklistPrefix{prefix: pfx, mask: mask})
	}

	next := &blocklistSnapshot{
		ips:          ips,
		prefixes:     prefixes,
		loadedFeeds:  loaded,
		totalFeeds:   len(e.feeds),
		refreshedAt:  time.Now().UTC(),
		partialError: loaded < len(e.feeds),
		feedStats:    feedStats,
	}
	e.snap.Store(next)
	if err := e.saveToDisk(next); err != nil {
		log.Printf("[risk-check] persist blocklists cache failed: %v", err)
	}
	log.Printf("[risk-check] blocklists refreshed: feeds=%d/%d ips=%d cidrs=%d", loaded, len(e.feeds), len(ips), len(prefixes))
	return next, nil
}

// Status returns the current in-memory open-source blocklists status for UI/API display.
func (e *blocklistEngine) Status() BlocklistsStatus {
	snap := e.snap.Load()
	if snap == nil {
		feeds := make([]BlocklistFeedStatus, 0, len(e.feeds))
		for _, f := range e.feeds {
			feeds = append(feeds, BlocklistFeedStatus{
				Name: f.Name,
				URL:  f.URL,
			})
		}
		return BlocklistsStatus{
			Loaded:     false,
			TotalFeeds: len(e.feeds),
			Feeds:      feeds,
		}
	}
	nextUpdate := snap.refreshedAt.Add(e.refreshInterval)
	if snap.partialError {
		nextUpdate = snap.refreshedAt.Add(e.retryInterval)
	}
	feeds := make([]BlocklistFeedStatus, len(snap.feedStats))
	copy(feeds, snap.feedStats)
	return BlocklistsStatus{
		Loaded:              true,
		LoadedFeeds:         snap.loadedFeeds,
		TotalFeeds:          snap.totalFeeds,
		IPCount:             len(snap.ips),
		CIDRCount:           len(snap.prefixes),
		RefreshedAt:         snap.refreshedAt.UTC().Format(time.RFC3339),
		NextScheduledUpdate: nextUpdate.UTC().Format(time.RFC3339),
		Feeds:               feeds,
	}
}

// GetBlocklistsStatus returns the status of the built-in open-source blocklists engine.
func GetBlocklistsStatus() BlocklistsStatus {
	return defaultBlocklistEngine.Status()
}

// RefreshBlocklistsNow forces an immediate refresh of all built-in open-source blocklist feeds.
func RefreshBlocklistsNow(ctx context.Context) (BlocklistsStatus, error) {
	if _, err := defaultBlocklistEngine.ForceRefresh(ctx, nil); err != nil {
		return defaultBlocklistEngine.Status(), err
	}
	return defaultBlocklistEngine.Status(), nil
}

func (e *blocklistEngine) needsRefresh(snap *blocklistSnapshot) bool {
	if snap == nil {
		return true
	}
	age := time.Since(snap.refreshedAt)
	if snap.partialError && age >= e.retryInterval {
		return true
	}
	return age >= e.refreshInterval
}

func (e *blocklistEngine) Match(ctx context.Context, client *http.Client, ipStr string) ([]string, int, bool, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return nil, 0, false, fmt.Errorf("invalid ip %q: %w", ipStr, err)
	}
	addr = addr.Unmap()

	snap, err := e.EnsureFresh(ctx, client)
	if err != nil {
		return nil, 0, false, err
	}

	mask := snap.ips[addr]
	for _, entry := range snap.prefixes {
		if entry.prefix.Contains(addr) {
			mask |= entry.mask
		}
	}
	if mask == 0 {
		return nil, 0, false, nil
	}

	var hits []string
	maxBase := 0
	isProxy := false
	for idx, feed := range e.feeds {
		if idx >= 16 {
			break
		}
		if mask&(1<<idx) != 0 {
			hits = append(hits, feed.Name)
			if feed.BaseScore > maxBase {
				maxBase = feed.BaseScore
			}
			if feed.IsProxy {
				isProxy = true
			}
		}
	}
	score := maxBase
	if len(hits) > 1 {
		score += 10 * (len(hits) - 1)
		if score > 100 {
			score = 100
		}
	}
	return hits, score, isProxy, nil
}

func fetchAndParseFeed(
	ctx context.Context,
	client *http.Client,
	feed blocklistFeed,
	bit uint16,
	ips map[netip.Addr]uint16,
	prefixMasks map[netip.Prefix]uint16,
) (int, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("http %d", resp.StatusCode)
	}

	// Stream line-by-line (max 16 MB safety limit per feed) to avoid memory spikes.
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 16*1024*1024))
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 256*1024)

	countIP := 0
	countCIDR := 0
	total := 0
	for scanner.Scan() {
		if feed.MaxEntries > 0 && total >= feed.MaxEntries {
			break
		}
		addr, pfx, ok := parseBlocklistLine(scanner.Text())
		if !ok {
			continue
		}
		if pfx.IsValid() {
			prefixMasks[pfx] |= bit
			countCIDR++
		} else if addr.IsValid() {
			ips[addr] |= bit
			countIP++
		}
		total++
	}
	if err := scanner.Err(); err != nil {
		return countIP, countCIDR, err
	}
	return countIP, countCIDR, nil
}

// parseBlocklistLine extracts a single IP or CIDR from common open-source feed formats:
// plain IP, CIDR, "CIDR ; SBL...", "IP\tcount", "scheme://ip:port", or "ip:port".
func parseBlocklistLine(line string) (netip.Addr, netip.Prefix, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' || line[0] == ';' {
		return netip.Addr{}, netip.Prefix{}, false
	}
	if i := strings.IndexAny(line, "#;"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if line == "" {
		return netip.Addr{}, netip.Prefix{}, false
	}

	// Take first whitespace-delimited token (handles IPsum "1.2.3.4\t5").
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return netip.Addr{}, netip.Prefix{}, false
	}
	token := fields[0]

	// Strip scheme if present (handles proxifly "http://1.2.3.4:8080").
	if idx := strings.Index(token, "://"); idx >= 0 {
		token = token[idx+3:]
	}
	// Strip path if any.
	if idx := strings.IndexByte(token, '/'); idx >= 0 {
		// Distinguish CIDR ("1.2.3.0/24") from URL path.
		if pfx, err := netip.ParsePrefix(token); err == nil {
			pfx = pfx.Masked()
			if pfx.Bits() == pfx.Addr().BitLen() {
				return pfx.Addr().Unmap(), netip.Prefix{}, true
			}
			return netip.Addr{}, pfx, true
		}
		token = token[:idx]
	}

	// Try direct IP first.
	if addr, err := netip.ParseAddr(token); err == nil {
		return addr.Unmap(), netip.Prefix{}, true
	}

	// Try host:port (handles "1.2.3.4:8080" or "[::1]:8080").
	if ap, err := netip.ParseAddrPort(token); err == nil {
		return ap.Addr().Unmap(), netip.Prefix{}, true
	}

	return netip.Addr{}, netip.Prefix{}, false
}
