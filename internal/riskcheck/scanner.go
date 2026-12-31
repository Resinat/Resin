package riskcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Resinat/Resin/internal/platform"
)

// Hooks connect the risk scanner to Resin's pool and blacklist actions.
type Hooks struct {
	CollectEgressIPs   func() []netip.Addr
	BlockIPs           func(ips []string, evictLeases bool) (int, error)
	NewProxyHTTPClient func(platformID string) (*http.Client, func(), error)
	OnScanUpdated      func()
}

func isRateLimitOrBlockErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range []string{"429", "403", "denied", "limit", "quota", "rate", "score not found", "too many"} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// Scanner periodically inspects unique egress IPs and optionally auto-blocks high-risk ones.
type Scanner struct {
	cfgPath   string
	cachePath string
	hooks     Hooks
	client    *ProviderClient
	store     jsonFileStore

	mu              sync.RWMutex
	cfg             Config
	cache           map[string]Result
	currentTotal    int
	currentDone     int
	currentIP       string
	lastScanAt      time.Time
	lastScanChecked int
	lastScanBlocked int
	lastError       string

	running atomic.Bool
	stopCh  chan struct{}
	wakeCh  chan struct{}
}

// NewScanner loads persisted config & cache from stateDir and prepares the scanner.
func NewScanner(stateDir string, hooks Hooks) *Scanner {
	s := &Scanner{
		cfgPath:   filepath.Join(stateDir, "ip-risk-config.json"),
		cachePath: filepath.Join(stateDir, "ip-risk-cache.json"),
		hooks:     hooks,
		client:    NewProviderClient(),
		cfg:       DefaultConfig(),
		cache:     make(map[string]Result),
		stopCh:    make(chan struct{}),
		wakeCh:    make(chan struct{}, 1),
	}
	s.loadFromDisk()
	return s
}

func (s *Scanner) loadFromDisk() {
	if raw, err := os.ReadFile(s.cfgPath); err == nil {
		var parsed Config
		if err := json.Unmarshal(raw, &parsed); err == nil {
			if norm, normErr := parsed.Normalize(); normErr == nil {
				s.cfg = norm
			}
		}
	}
	if raw, err := os.ReadFile(s.cachePath); err == nil {
		var parsed map[string]Result
		if err := json.Unmarshal(raw, &parsed); err == nil && parsed != nil {
			s.cache = parsed
		}
	}
}

// Start launches the background periodic scan loop.
func (s *Scanner) Start() {
	go s.loop()
}

// Stop terminates the background loop.
func (s *Scanner) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
}

func (s *Scanner) loop() {
	// Wait briefly after startup so initial egress probes populate the pool.
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-s.wakeCh:
			s.RunScanOnce(context.Background())
		case <-timer.C:
			if s.GetConfig().Enabled {
				s.RunScanOnce(context.Background())
			}
		}
		interval := time.Duration(s.GetConfig().ScanIntervalMinutes) * time.Minute
		if interval < 5*time.Minute {
			interval = 5 * time.Minute
		}
		timer.Reset(interval)
	}
}

// TriggerScan requests an asynchronous immediate scan.
func (s *Scanner) TriggerScan() bool {
	if s.running.Load() {
		return false
	}
	select {
	case s.wakeCh <- struct{}{}:
		return true
	default:
		return false
	}
}

// GetConfig returns the current scanner config.
func (s *Scanner) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func shouldAutoBlockResult(res Result, threshold int) (bool, string) {
	if res.CountryCode != "" && platform.IsRegionBlocked(res.CountryCode) {
		return true, fmt.Sprintf("blocked_region=%s", res.CountryCode)
	}
	if res.Score >= threshold {
		return true, fmt.Sprintf("score=%d>=%d", res.Score, threshold)
	}
	return false, ""
}

// UpdateConfig validates, persists, and applies a new scanner config.
func (s *Scanner) UpdateConfig(next Config) (Config, error) {
	norm, err := next.Normalize()
	if err != nil {
		return Config{}, err
	}
	if err := s.store.writeJSON(s.cfgPath, norm); err != nil {
		return Config{}, err
	}
	s.mu.Lock()
	s.cfg = norm
	var toBlock []string
	if norm.AutoBlock && s.hooks.BlockIPs != nil {
		for ipStr, item := range s.cache {
			if addr, parseErr := netip.ParseAddr(ipStr); parseErr == nil && platform.IsEgressIPAllowed(addr) {
				continue
			}
			if hit, _ := shouldAutoBlockResult(item, norm.Threshold); hit && !item.AutoBlocked {
				toBlock = append(toBlock, ipStr)
			}
		}
	}
	s.mu.Unlock()

	if len(toBlock) > 0 {
		sort.Strings(toBlock)
		if n, err := s.hooks.BlockIPs(toBlock, norm.EvictLeases); err != nil {
			log.Printf("[risk-check] immediate auto-block on threshold update failed: %v", err)
		} else {
			s.mu.Lock()
			for _, ipStr := range toBlock {
				if item, ok := s.cache[ipStr]; ok {
					item.AutoBlocked = true
					s.cache[ipStr] = item
				}
			}
			snapshot := make(map[string]Result, len(s.cache))
			for k, v := range s.cache {
				snapshot[k] = v
			}
			s.mu.Unlock()
			if n > 0 {
				_ = s.store.writeJSON(s.cachePath, snapshot)
				log.Printf("[risk-check] threshold updated to %d: immediately auto-blocked %d cached IP(s)", norm.Threshold, n)
			}
		}
	}
	return norm, nil
}

// GetStatus returns live runtime status and cache summary.
func (s *Scanner) GetStatus() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()

	highRisk := 0
	for _, item := range s.cache {
		if item.Score >= s.cfg.Threshold {
			highRisk++
		}
	}
	lastAt := ""
	if !s.lastScanAt.IsZero() {
		lastAt = s.lastScanAt.UTC().Format(time.RFC3339)
	}
	running := s.running.Load()
	curTotal := 0
	curDone := 0
	curRemaining := 0
	curIP := ""
	if running {
		curTotal = s.currentTotal
		curDone = s.currentDone
		if curTotal > curDone {
			curRemaining = curTotal - curDone
		}
		curIP = s.currentIP
	}
	return Status{
		Running:          running,
		CurrentTotal:     curTotal,
		CurrentDone:      curDone,
		CurrentRemaining: curRemaining,
		CurrentIP:        curIP,
		LastScanAt:       lastAt,
		LastScanChecked:  s.lastScanChecked,
		LastScanBlocked:  s.lastScanBlocked,
		LastError:        s.lastError,
		CachedCount:      len(s.cache),
		HighRiskCount:    highRisk,
	}
}

// Lookup returns the cached risk assessment for ip in O(1) memory time.
func (s *Scanner) Lookup(ip string) (Result, bool) {
	if s == nil || ip == "" {
		return Result{}, false
	}
	s.mu.RLock()
	res, ok := s.cache[ip]
	s.mu.RUnlock()
	if !ok {
		return Result{}, false
	}
	if len(res.Tags) == 0 {
		res.Tags = NormalizeTags(res.IPType, res.IsProxy)
	}
	return res, true
}

// ListResults returns cached risk scan results sorted by score descending.
func (s *Scanner) ListResults(highOnly bool) []Result {
	s.mu.RLock()
	threshold := s.cfg.Threshold
	out := make([]Result, 0, len(s.cache))
	for _, item := range s.cache {
		if highOnly && item.Score < threshold {
			continue
		}
		out = append(out, item)
	}
	s.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].IP < out[j].IP
	})
	return out
}

// RunScanOnce scans all uncached/expired unique egress IPs in the pool.
func (s *Scanner) RunScanOnce(ctx context.Context) {
	if !s.running.CompareAndSwap(false, true) {
		return
	}
	defer s.running.Store(false)

	if s.hooks.CollectEgressIPs == nil {
		return
	}

	cfg := s.GetConfig()
	cacheTTL := time.Duration(cfg.CacheTTLHours) * time.Hour
	if cfg.Provider == ProviderBlocklists && cacheTTL > 24*time.Hour {
		cacheTTL = 24 * time.Hour
	}
	now := time.Now().UTC()

	// Prune expired cache entries and enforce the configured entry cap when > 0.
	maxCacheEntries := cfg.MaxCacheEntries
	s.mu.Lock()
	for ipKey, item := range s.cache {
		if ts, err := time.Parse(time.RFC3339, item.CheckedAt); err != nil || now.Sub(ts) >= cacheTTL {
			delete(s.cache, ipKey)
		}
	}
	if maxCacheEntries > 0 && len(s.cache) > maxCacheEntries {
		type kv struct {
			ip string
			ts string
		}
		all := make([]kv, 0, len(s.cache))
		for k, v := range s.cache {
			all = append(all, kv{ip: k, ts: v.CheckedAt})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ts < all[j].ts })
		for i := 0; i < len(all)-maxCacheEntries; i++ {
			delete(s.cache, all[i].ip)
		}
	}
	s.mu.Unlock()

	uniqueIPs := make(map[string]netip.Addr)
	for _, addr := range s.hooks.CollectEgressIPs() {
		if !addr.IsValid() {
			continue
		}
		u := addr.Unmap()
		if platform.IsEgressIPAllowed(u) || platform.IsEgressIPBlocked(u) {
			continue
		}
		uniqueIPs[u.String()] = u
	}

	var toCheck []string
	var cachedHighRisk []string
	s.mu.RLock()
	for ipStr := range uniqueIPs {
		cached, ok := s.cache[ipStr]
		if ok && cached.Provider == cfg.Provider {
			if ts, err := time.Parse(time.RFC3339, cached.CheckedAt); err == nil && now.Sub(ts) < cacheTTL {
				if hit, _ := shouldAutoBlockResult(cached, cfg.Threshold); cfg.AutoBlock && hit {
					cachedHighRisk = append(cachedHighRisk, ipStr)
				}
				continue
			}
		}
		toCheck = append(toCheck, ipStr)
	}
	s.mu.RUnlock()
	sort.Strings(toCheck)

	persistCache := func() {
		s.mu.RLock()
		snapshot := make(map[string]Result, len(s.cache))
		for k, v := range s.cache {
			snapshot[k] = v
		}
		s.mu.RUnlock()
		if err := s.store.writeJSON(s.cachePath, snapshot); err != nil {
			log.Printf("[risk-check] persist cache failed: %v", err)
		}
	}

	checked := 0
	blockedCount := 0
	var lastErr string
	directRateLimited := false

	// Immediately block previously cached high-risk IPs if auto-block is enabled.
	if cfg.AutoBlock && len(cachedHighRisk) > 0 && s.hooks.BlockIPs != nil {
		sort.Strings(cachedHighRisk)
		if n, err := s.hooks.BlockIPs(cachedHighRisk, cfg.EvictLeases); err != nil {
			lastErr = err.Error()
			log.Printf("[risk-check] auto-block cached high-risk IPs failed: %v", err)
		} else {
			blockedCount += n
			s.mu.Lock()
			for _, ip := range cachedHighRisk {
				if item, ok := s.cache[ip]; ok {
					item.AutoBlocked = true
					s.cache[ip] = item
				}
			}
			s.mu.Unlock()
			if n > 0 {
				persistCache()
			}
		}
	}

	checkIP := func(ipStr string) (Result, error) {
		keys := cfg.Keys()
		if !directRateLimited || !cfg.ProxyOnRateLimit || s.hooks.NewProxyHTTPClient == nil {
			res, err := s.client.CheckWithKeys(ctx, nil, ipStr, cfg.Provider, keys)
			if err == nil {
				return res, nil
			}
			if !cfg.ProxyOnRateLimit || s.hooks.NewProxyHTTPClient == nil || !isRateLimitOrBlockErr(err) {
				return Result{}, err
			}
			directRateLimited = true
			log.Printf("[risk-check] direct query hit rate limit (%v), switching to Resin proxy pool (platform=%q)", err, cfg.ProxyPlatformID)
		}

		var proxyErr error
		for attempt := 0; attempt < 3; attempt++ {
			proxyClient, cleanup, err := s.hooks.NewProxyHTTPClient(cfg.ProxyPlatformID)
			if err != nil {
				proxyErr = err
				break
			}
			res, err := s.client.CheckWithKeys(ctx, proxyClient, ipStr, cfg.Provider, keys)
			if cleanup != nil {
				cleanup()
			}
			if err == nil {
				return res, nil
			}
			proxyErr = err
		}
		return Result{}, proxyErr
	}

	s.mu.Lock()
	s.currentTotal = len(toCheck)
	s.currentDone = 0
	s.currentIP = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.currentTotal = 0
		s.currentDone = 0
		s.currentIP = ""
		s.mu.Unlock()
	}()

	// Enrich result tags & missing country code with local OpenASN classification (0ms mmap lookup).
	enrichWithOpenASN := func(ipStr string, res Result) Result {
		if addr, err := netip.ParseAddr(ipStr); err == nil {
			if asnInfo, ok := LookupOpenASN(addr); ok {
				res.Tags = MergeOpenASNTags(res.Tags, asnInfo.Tags)
				if asnInfo.IsProxy {
					res.IsProxy = true
				}
				if res.CountryCode == "" && asnInfo.Country != "" {
					res.CountryCode = asnInfo.Country
				}
			}
		}
		return res
	}

	commitResult := func(ipStr string, res Result) {
		res = enrichWithOpenASN(ipStr, res)
		checked++
		parsedAddr, parseErr := netip.ParseAddr(ipStr)
		isAllowed := parseErr == nil && platform.IsEgressIPAllowed(parsedAddr)
		if hit, reason := shouldAutoBlockResult(res, cfg.Threshold); !isAllowed && cfg.AutoBlock && hit && s.hooks.BlockIPs != nil {
			if n, blockErr := s.hooks.BlockIPs([]string{ipStr}, cfg.EvictLeases); blockErr != nil {
				lastErr = blockErr.Error()
				log.Printf("[risk-check] auto-block %s failed: %v", ipStr, blockErr)
			} else {
				res.AutoBlocked = true
				blockedCount += n
				log.Printf("[risk-check] auto-blocked IP %s (%s)", ipStr, reason)
			}
		}
		s.mu.Lock()
		s.cache[ipStr] = res
		s.currentDone++
		s.mu.Unlock()
		if checked%10 == 0 || res.AutoBlocked {
			persistCache()
		}
	}

	// Fast batch path for providers implementing BatchProvider (e.g. proxycheck.io 50 IPs/request).
	if p, ok := GetProvider(cfg.Provider); ok {
		if _, isBatch := p.(BatchProvider); isBatch && len(toCheck) > 1 {
			const batchSize = 50
			for start := 0; start < len(toCheck); start += batchSize {
				if ctx.Err() != nil {
					break
				}
				select {
				case <-s.stopCh:
					break
				default:
				}
				if start > 0 {
					select {
					case <-time.After(1200 * time.Millisecond):
					case <-ctx.Done():
						break
					case <-s.stopCh:
						break
					}
					if ctx.Err() != nil {
						break
					}
				}
				end := start + batchSize
				if end > len(toCheck) {
					end = len(toCheck)
				}
				chunk := toCheck[start:end]
				s.mu.Lock()
				s.currentIP = fmt.Sprintf("%s (+%d)", chunk[0], len(chunk)-1)
				s.mu.Unlock()

				var batchRes map[string]Result
				var batchErr error
				batchKey := cfg.KeyForProvider(cfg.Provider)
				if !directRateLimited || !cfg.ProxyOnRateLimit || s.hooks.NewProxyHTTPClient == nil {
					batchRes, _, batchErr = s.client.CheckBatchWithClient(ctx, nil, chunk, cfg.Provider, batchKey)
					if batchErr != nil && cfg.ProxyOnRateLimit && s.hooks.NewProxyHTTPClient != nil && isRateLimitOrBlockErr(batchErr) {
						directRateLimited = true
						log.Printf("[risk-check] direct batch query hit rate limit (%v), switching to proxy pool", batchErr)
					}
				}
				if (batchErr != nil || batchRes == nil) && directRateLimited && cfg.ProxyOnRateLimit && s.hooks.NewProxyHTTPClient != nil {
					for attempt := 0; attempt < 3; attempt++ {
						proxyClient, cleanup, err := s.hooks.NewProxyHTTPClient(cfg.ProxyPlatformID)
						if err != nil {
							batchErr = err
							break
						}
						resMap, _, err := s.client.CheckBatchWithClient(ctx, proxyClient, chunk, cfg.Provider, batchKey)
						if cleanup != nil {
							cleanup()
						}
						if err == nil {
							batchRes = resMap
							batchErr = nil
							break
						}
						batchErr = err
					}
				}

				if batchErr != nil {
					lastErr = batchErr.Error()
					log.Printf("[risk-check] batch %d..%d (%s) failed: %v", start, end, cfg.Provider, batchErr)
					s.mu.Lock()
					s.currentDone += len(chunk)
					s.mu.Unlock()
					continue
				}
				for _, ipStr := range chunk {
					if res, found := batchRes[ipStr]; found {
						commitResult(ipStr, res)
					} else {
						s.mu.Lock()
						s.currentDone++
						s.mu.Unlock()
					}
				}
			}

			s.mu.Lock()
			s.lastScanAt = time.Now().UTC()
			s.lastScanChecked = checked
			s.lastScanBlocked = blockedCount
			s.lastError = lastErr
			s.mu.Unlock()
			if checked > 0 || blockedCount > 0 {
				persistCache()
			}
			if s.hooks.OnScanUpdated != nil {
				s.hooks.OnScanUpdated()
			}
			return
		}
	}

	lastUsedOnlineAPI := false
	for i, ipStr := range toCheck {
		select {
		case <-ctx.Done():
			break
		case <-s.stopCh:
			break
		default:
		}
		if ctx.Err() != nil {
			break
		}
		if i > 0 && lastUsedOnlineAPI {
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-ctx.Done():
				break
			case <-s.stopCh:
				break
			}
			if ctx.Err() != nil {
				break
			}
		}

		s.mu.Lock()
		s.currentIP = ipStr
		s.mu.Unlock()

		res, err := checkIP(ipStr)
		lastUsedOnlineAPI = cfg.Provider != ProviderBlocklists && len(res.Blacklists) == 0
		if err != nil {
			lastErr = err.Error()
			log.Printf("[risk-check] %s (%s) failed: %v", ipStr, cfg.Provider, err)
			s.mu.Lock()
			s.currentDone++
			s.mu.Unlock()
			continue
		}
		commitResult(ipStr, res)
	}

	s.mu.Lock()
	s.lastScanAt = time.Now().UTC()
	s.lastScanChecked = checked
	s.lastScanBlocked = blockedCount
	s.lastError = lastErr
	s.mu.Unlock()

	if checked > 0 || blockedCount > 0 {
		persistCache()
	}
	if s.hooks.OnScanUpdated != nil {
		s.hooks.OnScanUpdated()
	}
}

// CheckIPNow performs an immediate on-demand risk check for a single IP using the
// active provider (with proxy-pool fallback on rate limits), updates cache, and
// applies auto-block if enabled and not whitelisted.
func (s *Scanner) CheckIPNow(ctx context.Context, rawIP string) (Result, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return Result{}, fmt.Errorf("invalid ip %q: %w", rawIP, err)
	}
	ipStr := addr.Unmap().String()
	cfg := s.GetConfig()
	keys := cfg.Keys()

	res, err := s.client.CheckWithKeys(ctx, nil, ipStr, cfg.Provider, keys)
	if err != nil && cfg.ProxyOnRateLimit && s.hooks.NewProxyHTTPClient != nil && isRateLimitOrBlockErr(err) {
		var proxyErr error
		for attempt := 0; attempt < 3; attempt++ {
			proxyClient, cleanup, pErr := s.hooks.NewProxyHTTPClient(cfg.ProxyPlatformID)
			if pErr != nil {
				proxyErr = pErr
				break
			}
			r, cErr := s.client.CheckWithKeys(ctx, proxyClient, ipStr, cfg.Provider, keys)
			if cleanup != nil {
				cleanup()
			}
			if cErr == nil {
				res = r
				err = nil
				break
			}
			proxyErr = cErr
		}
		if err != nil && proxyErr != nil {
			err = proxyErr
		}
	}
	if err != nil {
		return Result{}, err
	}
	if asnInfo, ok := LookupOpenASN(addr.Unmap()); ok {
		res.Tags = MergeOpenASNTags(res.Tags, asnInfo.Tags)
		if asnInfo.IsProxy {
			res.IsProxy = true
		}
		if res.CountryCode == "" && asnInfo.Country != "" {
			res.CountryCode = asnInfo.Country
		}
	}

	if hit, reason := shouldAutoBlockResult(res, cfg.Threshold); !platform.IsEgressIPAllowed(addr.Unmap()) && cfg.AutoBlock && hit && s.hooks.BlockIPs != nil {
		if _, blockErr := s.hooks.BlockIPs([]string{ipStr}, cfg.EvictLeases); blockErr == nil {
			res.AutoBlocked = true
			log.Printf("[risk-check] auto-blocked IP %s on-demand (%s)", ipStr, reason)
		}
	}

	s.mu.Lock()
	s.cache[ipStr] = res
	snapshot := make(map[string]Result, len(s.cache))
	for k, v := range s.cache {
		snapshot[k] = v
	}
	s.mu.Unlock()
	_ = s.store.writeJSON(s.cachePath, snapshot)
	if s.hooks.OnScanUpdated != nil {
		s.hooks.OnScanUpdated()
	}
	return res, nil
}
