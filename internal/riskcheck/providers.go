package riskcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// splitAPIKeys parses one or more API keys separated by newlines, commas, or semicolons.
func splitAPIKeys(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';'
	})
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		k := strings.TrimSpace(p)
		if k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

var (
	keyRotationMu       sync.Mutex
	keyRotationCounters = map[string]*atomic.Uint64{}
)

func nextKeyStartIndex(providerID string, count int) int {
	if count <= 1 {
		return 0
	}
	keyRotationMu.Lock()
	c, ok := keyRotationCounters[providerID]
	if !ok {
		c = &atomic.Uint64{}
		keyRotationCounters[providerID] = c
	}
	keyRotationMu.Unlock()
	idx := c.Add(1) - 1
	return int(idx % uint64(count))
}

func isKeyFailoverErr(err error) bool {
	if err == nil {
		return false
	}
	if isRateLimitOrBlockErr(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range []string{"401", "402", "unauthorized", "invalid key", "exceeded", "exhausted"} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

func runWithKeyRotation[T any](providerID, rawKeys string, fn func(key string) (T, error)) (T, error) {
	keys := splitAPIKeys(rawKeys)
	if len(keys) == 0 {
		return fn("")
	}
	if len(keys) == 1 {
		return fn(keys[0])
	}
	start := nextKeyStartIndex(providerID, len(keys))
	var lastErr error
	var zero T
	for i := 0; i < len(keys); i++ {
		k := keys[(start+i)%len(keys)]
		res, err := fn(k)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !isKeyFailoverErr(err) {
			return zero, err
		}
	}
	return zero, lastErr
}

// ProviderMeta describes a registered IP risk data source for UI/API discovery.
type ProviderMeta struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	RequiresAPIKey bool   `json:"requires_api_key"`
	SupportsAPIKey bool   `json:"supports_api_key"`
}

// Provider is the extension interface for pluggable IP risk sources.
// To add a new source, implement Provider and call RegisterProvider in init().
type Provider interface {
	Meta() ProviderMeta
	Check(ctx context.Context, client *http.Client, ip string, apiKey string) (Result, error)
}

// BatchProvider is an optional interface for providers supporting multi-IP batch queries.
type BatchProvider interface {
	CheckBatch(ctx context.Context, client *http.Client, ips []string, apiKey string) (map[string]Result, error)
}

// MultiKeyProvider is an optional interface for composite providers that can query
// multiple upstream sources using independent per-provider API keys.
type MultiKeyProvider interface {
	CheckWithKeys(ctx context.Context, client *http.Client, ip string, keys APIKeys) (Result, error)
}

var (
	providerRegistryMu sync.RWMutex
	providerRegistry   = map[string]Provider{}
)

// RegisterProvider registers a pluggable risk provider by its lowercase ID.
func RegisterProvider(p Provider) {
	if p == nil {
		return
	}
	id := strings.ToLower(strings.TrimSpace(p.Meta().ID))
	if id == "" {
		return
	}
	providerRegistryMu.Lock()
	providerRegistry[id] = p
	providerRegistryMu.Unlock()
}

// GetProvider looks up a registered provider by ID.
func GetProvider(id string) (Provider, bool) {
	providerRegistryMu.RLock()
	defer providerRegistryMu.RUnlock()
	p, ok := providerRegistry[strings.ToLower(strings.TrimSpace(id))]
	return p, ok
}

// ListProviders returns metadata for all registered providers in stable order.
func ListProviders() []ProviderMeta {
	providerRegistryMu.RLock()
	defer providerRegistryMu.RUnlock()
	order := map[string]int{
		ProviderBlocklists:     1,
		ProviderBlocklistsBoth: 2,
		ProviderProxyCheck:     3,
		ProviderScamalytics:    4,
		ProviderBoth:           5,
		ProviderIPAPI:          6,
		ProviderAbuseIPDB:      7,
	}
	out := make([]ProviderMeta, 0, len(providerRegistry))
	for _, p := range providerRegistry {
		out = append(out, p.Meta())
	}
	sort.Slice(out, func(i, j int) bool {
		oi, okI := order[out[i].ID]
		oj, okJ := order[out[j].ID]
		if okI && okJ && oi != oj {
			return oi < oj
		}
		if okI != okJ {
			return okI
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ProviderClient dispatches IP risk lookups to registered providers.
type ProviderClient struct {
	httpClient *http.Client
}

func NewProviderClient() *ProviderClient {
	return &ProviderClient{
		httpClient: &http.Client{
			Timeout: 12 * time.Second,
		},
	}
}

func (c *ProviderClient) Check(ctx context.Context, ip, providerID, apiKey string) (Result, error) {
	return c.CheckWithClient(ctx, c.httpClient, ip, providerID, apiKey)
}

// CheckWithClient dispatches IP risk lookups using a caller-supplied http.Client
// (e.g. routed through a Resin proxy node when direct requests hit rate limits).
func (c *ProviderClient) CheckWithClient(ctx context.Context, client *http.Client, ip, providerID, apiKey string) (Result, error) {
	p, ok := GetProvider(providerID)
	if !ok {
		return Result{}, fmt.Errorf("unknown risk provider %q", providerID)
	}
	if client == nil {
		client = c.httpClient
	}
	return p.Check(ctx, client, ip, apiKey)
}

// CheckWithKeys dispatches IP risk lookups with per-provider API keys so composite
// providers can cross-validate across all configured keyed and keyless sources.
func (c *ProviderClient) CheckWithKeys(ctx context.Context, client *http.Client, ip, providerID string, keys APIKeys) (Result, error) {
	p, ok := GetProvider(providerID)
	if !ok {
		return Result{}, fmt.Errorf("unknown risk provider %q", providerID)
	}
	if client == nil {
		client = c.httpClient
	}
	if mkp, ok := p.(MultiKeyProvider); ok {
		return mkp.CheckWithKeys(ctx, client, ip, keys)
	}
	return p.Check(ctx, client, ip, keys.ForProvider(providerID))
}

// CheckBatchWithClient runs a multi-IP batch lookup if the provider supports BatchProvider.
func (c *ProviderClient) CheckBatchWithClient(ctx context.Context, client *http.Client, ips []string, providerID, apiKey string) (map[string]Result, bool, error) {
	p, ok := GetProvider(providerID)
	if !ok {
		return nil, false, fmt.Errorf("unknown risk provider %q", providerID)
	}
	bp, supportsBatch := p.(BatchProvider)
	if !supportsBatch {
		return nil, false, nil
	}
	if client == nil {
		client = c.httpClient
	}
	res, err := bp.CheckBatch(ctx, client, ips, apiKey)
	return res, true, err
}

func scoreToLevel(score int) string {
	switch {
	case score >= 75:
		return "very high"
	case score >= 50:
		return "high"
	case score >= 25:
		return "medium"
	default:
		return "low"
	}
}

func init() {
	RegisterProvider(&blocklistsProvider{})
	RegisterProvider(&blocklistsBothProvider{})
	RegisterProvider(&proxyCheckProvider{})
	RegisterProvider(&scamalyticsProvider{})
	RegisterProvider(&bothProvider{})
	RegisterProvider(&ipapiProvider{})
	RegisterProvider(&abuseIPDBProvider{})
}

// --- Built-in Provider 0: Open-Source Blocklists (0ms local memory lookup, 24h auto-refresh) ---

type blocklistsProvider struct{}

func (p *blocklistsProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderBlocklists,
		Name:           "开源黑名单库 (Spamhaus / FireHOL / IPsum / proxifly)",
		Description:    "免 Key 无限流，内置 6 大公开黑名单每日自动更新，毫秒级全量检测",
		RequiresAPIKey: false,
		SupportsAPIKey: false,
	}
}

func (p *blocklistsProvider) Check(ctx context.Context, client *http.Client, ip, _ string) (Result, error) {
	hits, score, isProxy, err := defaultBlocklistEngine.Match(ctx, client, ip)
	if err != nil {
		return Result{}, err
	}
	var tags []string
	if isProxy {
		tags = append(tags, "proxy")
	}
	return Result{
		IP:         ip,
		Score:      score,
		RiskLevel:  scoreToLevel(score),
		Provider:   ProviderBlocklists,
		IsProxy:    isProxy,
		Tags:       tags,
		Blacklists: hits,
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// --- Built-in Provider 0.5: Open-Source Blocklists + Dual-Source (fast-path local, fallback online) ---

type blocklistsBothProvider struct{}

func (p *blocklistsBothProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderBlocklistsBoth,
		Name:           "开源黑名单 + 多源交叉 (推荐)",
		Description:    "先 0ms 过开源黑名单，未命中再走 proxycheck + Scamalytics；配置 ipapi.is / AbuseIPDB Key 后自动加入多源并行交叉校准",
		RequiresAPIKey: false,
		SupportsAPIKey: true,
	}
}

func (p *blocklistsBothProvider) Check(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	return p.CheckWithKeys(ctx, client, ip, APIKeys{ProxyCheck: apiKey, Legacy: apiKey})
}

func (p *blocklistsBothProvider) CheckWithKeys(ctx context.Context, client *http.Client, ip string, keys APIKeys) (Result, error) {
	hits, score, isProxy, err := defaultBlocklistEngine.Match(ctx, client, ip)
	if err == nil && len(hits) > 0 {
		var tags []string
		if isProxy {
			tags = append(tags, "proxy")
		}
		return Result{
			IP:         ip,
			Score:      score,
			RiskLevel:  scoreToLevel(score),
			Provider:   ProviderBlocklistsBoth,
			Sources:    []string{ProviderBlocklists},
			IsProxy:    isProxy,
			Tags:       tags,
			Blacklists: hits,
			CheckedAt:  time.Now().UTC().Format(time.RFC3339),
		}, nil
	}

	bp, _ := GetProvider(ProviderBoth)
	var res Result
	if mkp, ok := bp.(MultiKeyProvider); ok {
		res, err = mkp.CheckWithKeys(ctx, client, ip, keys)
	} else {
		res, err = bp.Check(ctx, client, ip, keys.ForProvider(ProviderProxyCheck))
	}
	if err != nil {
		return Result{}, err
	}
	res.Provider = ProviderBlocklistsBoth
	return res, nil
}

// --- Built-in Provider 1: proxycheck.io (single + batch up to 50 IPs/request) ---

type proxyCheckProvider struct {
	baseURL string // optional override for unit tests
}

func (p *proxyCheckProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderProxyCheck,
		Name:           "proxycheck.io (支持批量加速)",
		Description:    "免 Key 每天 1000 次（可选填 Key），支持每批 50 个 IP 批量高速检测",
		RequiresAPIKey: false,
		SupportsAPIKey: true,
	}
}

func (p *proxyCheckProvider) apiBase() string {
	if p.baseURL != "" {
		return strings.TrimRight(p.baseURL, "/")
	}
	return "https://proxycheck.io/v2"
}

func parseProxyCheckEntry(ip string, entryRaw json.RawMessage) (Result, error) {
	var entry struct {
		Proxy   string `json:"proxy"`
		Type    string `json:"type"`
		Risk    int    `json:"risk"`
		ISOCode string `json:"isocode"`
	}
	if err := json.Unmarshal(entryRaw, &entry); err != nil {
		return Result{}, fmt.Errorf("proxycheck entry decode: %w", err)
	}
	isProxy := strings.EqualFold(entry.Proxy, "yes")
	ipType := strings.TrimSpace(entry.Type)
	return Result{
		IP:          ip,
		Score:       entry.Risk,
		RiskLevel:   scoreToLevel(entry.Risk),
		Provider:    ProviderProxyCheck,
		IsProxy:     isProxy,
		IPType:      ipType,
		CountryCode: strings.ToLower(strings.TrimSpace(entry.ISOCode)),
		Tags:        NormalizeTags(ipType, isProxy),
		CheckedAt:   time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (p *proxyCheckProvider) Check(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	return runWithKeyRotation(ProviderProxyCheck, apiKey, func(key string) (Result, error) {
		return p.checkSingle(ctx, client, ip, key)
	})
}

func (p *proxyCheckProvider) checkSingle(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	q := url.Values{}
	q.Set("vpn", "1")
	q.Set("risk", "1")
	q.Set("asn", "1")
	if apiKey != "" {
		q.Set("key", apiKey)
	}
	endpoint := fmt.Sprintf("%s/%s?%s", p.apiBase(), url.PathEscape(ip), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("proxycheck http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return Result{}, err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return Result{}, fmt.Errorf("proxycheck decode: %w", err)
	}
	var status string
	if sRaw, ok := raw["status"]; ok {
		_ = json.Unmarshal(sRaw, &status)
	}
	if status != "ok" && status != "warning" {
		var msg string
		if mRaw, ok := raw["message"]; ok {
			_ = json.Unmarshal(mRaw, &msg)
		}
		return Result{}, fmt.Errorf("proxycheck status=%s %s", status, msg)
	}

	entryRaw, ok := raw[ip]
	if !ok {
		return Result{}, fmt.Errorf("proxycheck missing ip entry for %s", ip)
	}
	return parseProxyCheckEntry(ip, entryRaw)
}

func (p *proxyCheckProvider) CheckBatch(ctx context.Context, client *http.Client, ips []string, apiKey string) (map[string]Result, error) {
	if len(ips) == 0 {
		return map[string]Result{}, nil
	}
	return runWithKeyRotation(ProviderProxyCheck, apiKey, func(key string) (map[string]Result, error) {
		return p.checkBatchSingle(ctx, client, ips, key)
	})
}

func (p *proxyCheckProvider) checkBatchSingle(ctx context.Context, client *http.Client, ips []string, apiKey string) (map[string]Result, error) {
	q := url.Values{}
	q.Set("vpn", "1")
	q.Set("risk", "1")
	q.Set("asn", "1")
	if apiKey != "" {
		q.Set("key", apiKey)
	}
	endpoint := fmt.Sprintf("%s/?%s", p.apiBase(), q.Encode())
	form := url.Values{}
	form.Set("ips", strings.Join(ips, ","))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("proxycheck batch http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("proxycheck batch decode: %w", err)
	}
	var status string
	if sRaw, ok := raw["status"]; ok {
		_ = json.Unmarshal(sRaw, &status)
	}
	if status != "ok" && status != "warning" {
		var msg string
		if mRaw, ok := raw["message"]; ok {
			_ = json.Unmarshal(mRaw, &msg)
		}
		return nil, fmt.Errorf("proxycheck batch status=%s %s", status, msg)
	}

	out := make(map[string]Result, len(ips))
	for _, ip := range ips {
		entryRaw, ok := raw[ip]
		if !ok {
			continue
		}
		if res, err := parseProxyCheckEntry(ip, entryRaw); err == nil {
			out[ip] = res
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("proxycheck batch returned 0 parsed entries")
	}
	return out, nil
}

// --- Built-in Provider 2: Scamalytics public page ---

var (
	scamalyticsScoreRe = regexp.MustCompile(`"score"\s*:\s*"(\d+)"`)
	scamalyticsRiskRe  = regexp.MustCompile(`"risk"\s*:\s*"([^"]+)"`)
)

type scamalyticsProvider struct{}

func (p *scamalyticsProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderScamalytics,
		Name:           "Scamalytics",
		Description:    "免 Key 公开欺诈评分（0-100）",
		RequiresAPIKey: false,
		SupportsAPIKey: false,
	}
}

func (p *scamalyticsProvider) Check(ctx context.Context, client *http.Client, ip, _ string) (Result, error) {
	endpoint := fmt.Sprintf("https://scamalytics.com/ip/%s", url.PathEscape(ip))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("scamalytics http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return Result{}, err
	}
	text := string(body)

	scoreMatch := scamalyticsScoreRe.FindStringSubmatch(text)
	if len(scoreMatch) < 2 {
		return Result{}, fmt.Errorf("scamalytics score not found in response")
	}
	score, err := strconv.Atoi(scoreMatch[1])
	if err != nil {
		return Result{}, err
	}
	riskLevel := scoreToLevel(score)
	if riskMatch := scamalyticsRiskRe.FindStringSubmatch(text); len(riskMatch) >= 2 {
		riskLevel = strings.ToLower(strings.TrimSpace(riskMatch[1]))
	}

	isProxy := score >= 50
	return Result{
		IP:        ip,
		Score:     score,
		RiskLevel: riskLevel,
		Provider:  ProviderScamalytics,
		IsProxy:   isProxy,
		Tags:      NormalizeTags("", isProxy),
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// combineCrossScores calibrates two independent risk scores to reduce single-source
// false positives on clean residential ISPs while keeping confirmed high-risk proxies high.
func combineCrossScores(pcScore int, pcIsProxy bool, scamScore int) int {
	if pcIsProxy && pcScore >= 75 {
		if scamScore > pcScore {
			return scamScore
		}
		return pcScore
	}
	low, high := pcScore, scamScore
	if low > high {
		low, high = high, low
	}
	// Weighted cross-check: 40% lower + 60% higher (e.g. 0 & 50 -> 30; 80 & 90 -> 86).
	return (low*4 + high*6 + 5) / 10
}

// combineMultiCrossScores calibrates 2..N independent risk results.
// - 2 sources: 40% lower + 60% higher (keeps max if a source confirms high-risk proxy >= 75).
// - 3+ sources:
//   * If >=2 sources report >=60, take average of the top two scores (strong consensus high risk).
//   * Else if any source confirms proxy/abuser with score >=80, blend 40% median + 60% max.
//   * Else blend 50% median + 50% mean to suppress single-source false positives on clean ISPs.
func combineMultiCrossScores(results []Result) int {
	n := len(results)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return results[0].Score
	}
	if n == 2 {
		// Preserve exact 2-source calibration semantics.
		strongProxy := (results[0].IsProxy && results[0].Score >= 75) || (results[1].IsProxy && results[1].Score >= 75)
		low, high := results[0].Score, results[1].Score
		if low > high {
			low, high = high, low
		}
		if strongProxy {
			return high
		}
		return (low*4 + high*6 + 5) / 10
	}

	scores := make([]int, n)
	highConsensus := 0
	strongSingle := false
	sum := 0
	for i, r := range results {
		scores[i] = r.Score
		sum += r.Score
		if r.Score >= 60 {
			highConsensus++
		}
		if r.IsProxy && r.Score >= 80 {
			strongSingle = true
		}
	}
	sort.Ints(scores)
	maxScore := scores[n-1]
	median := scores[n/2]
	if n%2 == 0 {
		median = (scores[n/2-1] + scores[n/2] + 1) / 2
	}
	if highConsensus >= 2 {
		return (scores[n-1] + scores[n-2] + 1) / 2
	}
	if strongSingle {
		return (median*4 + maxScore*6 + 5) / 10
	}
	mean := (sum + n/2) / n
	return (median + mean + 1) / 2
}

// --- Built-in Provider 3: Multi-source cross-calibrated (proxycheck + scamalytics + optional ipapi/abuseipdb) ---

type bothProvider struct{}

func (p *bothProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderBoth,
		Name:           "多源交叉 (proxycheck + Scamalytics + 已配 Key 源)",
		Description:    "默认免 Key 双源交叉；填写 ipapi.is / AbuseIPDB Key 后自动并行接入多源校准",
		RequiresAPIKey: false,
		SupportsAPIKey: true,
	}
}

func (p *bothProvider) Check(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	return p.CheckWithKeys(ctx, client, ip, APIKeys{ProxyCheck: apiKey, Legacy: apiKey})
}

func (p *bothProvider) CheckWithKeys(ctx context.Context, client *http.Client, ip string, keys APIKeys) (Result, error) {
	type sourceSpec struct {
		id  string
		key string
	}
	specs := []sourceSpec{
		{id: ProviderProxyCheck, key: keys.ForProvider(ProviderProxyCheck)},
		{id: ProviderScamalytics, key: ""},
	}
	if strings.TrimSpace(keys.IPAPI) != "" {
		specs = append(specs, sourceSpec{id: ProviderIPAPI, key: strings.TrimSpace(keys.IPAPI)})
	}
	if strings.TrimSpace(keys.AbuseIPDB) != "" {
		specs = append(specs, sourceSpec{id: ProviderAbuseIPDB, key: strings.TrimSpace(keys.AbuseIPDB)})
	}

	type outcome struct {
		id  string
		res Result
		err error
	}
	outcomes := make([]outcome, len(specs))
	var ipAPIComInfo ipAPIComResult
	var ipAPIComOK bool
	var wg sync.WaitGroup
	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, sp sourceSpec) {
			defer wg.Done()
			prov, ok := GetProvider(sp.id)
			if !ok {
				outcomes[idx] = outcome{id: sp.id, err: fmt.Errorf("provider %q not found", sp.id)}
				return
			}
			r, err := prov.Check(ctx, client, ip, sp.key)
			outcomes[idx] = outcome{id: sp.id, res: r, err: err}
		}(i, spec)
	}
	// Run free ip-api.com lookup concurrently for hosting/proxy/mobile/ASN confirmation.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if info, err := fetchIPAPICom(ctx, client, ip); err == nil {
			ipAPIComInfo = info
			ipAPIComOK = true
		}
	}()
	wg.Wait()

	var okResults []Result
	var sources []string
	var errMsgs []string
	for _, o := range outcomes {
		if o.err != nil {
			errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", o.id, o.err))
			continue
		}
		okResults = append(okResults, o.res)
		sources = append(sources, o.id)
	}
	if len(okResults) == 0 {
		return Result{}, fmt.Errorf("%s", strings.Join(errMsgs, "; "))
	}

	merged := okResults[0]
	merged.Provider = ProviderBoth
	merged.Sources = sources
	merged.Score = combineMultiCrossScores(okResults)
	merged.RiskLevel = scoreToLevel(merged.Score)
	merged.CheckedAt = time.Now().UTC().Format(time.RFC3339)

	// Merge metadata & tags across all succeeded sources.
	var allTags []string
	proxyVotes := 0
	strongProxy := false
	for _, r := range okResults {
		allTags = MergeTags(allTags, r.Tags)
		if r.CountryCode != "" && merged.CountryCode == "" {
			merged.CountryCode = r.CountryCode
		}
		if r.IPType != "" && (merged.IPType == "" || r.Provider == ProviderIPAPI) {
			merged.IPType = r.IPType
		}
		if r.IsProxy {
			proxyVotes++
			if r.Score >= 75 {
				strongProxy = true
			}
		}
	}
	merged.Tags = allTags
	if len(okResults) >= 3 {
		merged.IsProxy = proxyVotes >= 2 || strongProxy
	} else {
		merged.IsProxy = proxyVotes > 0 && merged.Score >= 50 || strongProxy
	}

	// Enrich with ip-api.com hosting/proxy/mobile/curated-ASN verdict (like ur_pin.py).
	if ipAPIComOK {
		merged.Sources = append(merged.Sources, "ip-api")
		if merged.CountryCode == "" && ipAPIComInfo.CountryCode != "" {
			merged.CountryCode = ipAPIComInfo.CountryCode
		}
		if ipAPIComInfo.Hosting {
			merged.IPType = "hosting"
			merged.Tags = MergeTags([]string{"datacenter"}, merged.Tags)
		}
		if ipAPIComInfo.Proxy {
			merged.IsProxy = true
			merged.Tags = MergeTags(merged.Tags, []string{"proxy"})
			if merged.Score < 50 {
				merged.Score = 50
				merged.RiskLevel = scoreToLevel(merged.Score)
			}
		}
		if !ipAPIComInfo.Hosting && !ipAPIComInfo.Proxy {
			if ipAPIComInfo.Mobile {
				if merged.IPType == "" {
					merged.IPType = "mobile"
				}
				merged.Tags = MergeTags(merged.Tags, []string{"mobile"})
			} else if asnNum := ParseASNNumber(ipAPIComInfo.AS); IsCuratedResidentialASN(ipAPIComInfo.CountryCode, asnNum) {
				if merged.IPType == "" {
					merged.IPType = "residential"
				}
				merged.Tags = MergeTags(merged.Tags, []string{"residential"})
			}
		}
	}
	return merged, nil
}

type ipAPIComResult struct {
	CountryCode string
	ISP         string
	Org         string
	AS          string
	Hosting     bool
	Proxy       bool
	Mobile      bool
}

func fetchIPAPICom(ctx context.Context, client *http.Client, ip string) (ipAPIComResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("http://ip-api.com/json/%s?fields=status,countryCode,isp,org,as,hosting,proxy,mobile", url.PathEscape(ip))
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ipAPIComResult{}, err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return ipAPIComResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ipAPIComResult{}, fmt.Errorf("ip-api.com http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return ipAPIComResult{}, err
	}
	var payload struct {
		Status      string `json:"status"`
		CountryCode string `json:"countryCode"`
		ISP         string `json:"isp"`
		Org         string `json:"org"`
		AS          string `json:"as"`
		Hosting     bool   `json:"hosting"`
		Proxy       bool   `json:"proxy"`
		Mobile      bool   `json:"mobile"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ipAPIComResult{}, err
	}
	if payload.Status != "success" {
		return ipAPIComResult{}, fmt.Errorf("ip-api.com status=%s", payload.Status)
	}
	return ipAPIComResult{
		CountryCode: strings.ToLower(strings.TrimSpace(payload.CountryCode)),
		ISP:         strings.TrimSpace(payload.ISP),
		Org:         strings.TrimSpace(payload.Org),
		AS:          strings.TrimSpace(payload.AS),
		Hosting:     payload.Hosting,
		Proxy:       payload.Proxy,
		Mobile:      payload.Mobile,
	}, nil
}

// --- Built-in Provider 4: AbuseIPDB (optional API key) ---

type abuseIPDBProvider struct{}

func (p *abuseIPDBProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderAbuseIPDB,
		Name:           "AbuseIPDB",
		Description:    "需免费 API Key（每天 1000 次），专注滥用/黑产库",
		RequiresAPIKey: true,
		SupportsAPIKey: true,
	}
}

func (p *abuseIPDBProvider) Check(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	if len(splitAPIKeys(apiKey)) == 0 {
		return Result{}, fmt.Errorf("abuseipdb requires an API key")
	}
	return runWithKeyRotation(ProviderAbuseIPDB, apiKey, func(key string) (Result, error) {
		return p.checkSingle(ctx, client, ip, key)
	})
}

func (p *abuseIPDBProvider) checkSingle(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	endpoint := fmt.Sprintf("https://api.abuseipdb.com/api/v2/check?ipAddress=%s&maxAgeInDays=90", url.QueryEscape(ip))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Key", apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("abuseipdb http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return Result{}, err
	}
	var payload struct {
		Data struct {
			AbuseConfidenceScore int    `json:"abuseConfidenceScore"`
			UsageType            string `json:"usageType"`
			CountryCode          string `json:"countryCode"`
			IsTor                bool   `json:"isTor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, fmt.Errorf("abuseipdb decode: %w", err)
	}
	score := payload.Data.AbuseConfidenceScore
	isProxy := payload.Data.IsTor || score >= 50
	ipType := strings.TrimSpace(payload.Data.UsageType)
	return Result{
		IP:          ip,
		Score:       score,
		RiskLevel:   scoreToLevel(score),
		Provider:    ProviderAbuseIPDB,
		IsProxy:     isProxy,
		IPType:      ipType,
		CountryCode: strings.ToLower(strings.TrimSpace(payload.Data.CountryCode)),
		Tags:        NormalizeTags(ipType, isProxy),
		CheckedAt:   time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// --- Built-in Provider 5: ipapi.is (free API key: 1000/day) ---

type ipapiProvider struct{}

func (p *ipapiProvider) Meta() ProviderMeta {
	return ProviderMeta{
		ID:             ProviderIPAPI,
		Name:           "ipapi.is",
		Description:    "需免费 API Key（每天 1000 次），精准识别机房/住宅/VPN/代理/Tor/滥用",
		RequiresAPIKey: true,
		SupportsAPIKey: true,
	}
}

func parseIPAPIAbuserScore(raw string) int {
	// Format example: "0.0042 (Low)" or "0.025 (Elevated)"
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || v <= 0 {
		return 0
	}
	// Map 0.01 -> ~35, 0.03 -> ~75, 0.05+ -> 100
	score := int(v * 2500)
	if score > 100 {
		score = 100
	}
	return score
}

func (p *ipapiProvider) Check(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	if len(splitAPIKeys(apiKey)) == 0 {
		return Result{}, fmt.Errorf("ipapi.is requires a free API key")
	}
	return runWithKeyRotation(ProviderIPAPI, apiKey, func(key string) (Result, error) {
		return p.checkSingle(ctx, client, ip, key)
	})
}

func (p *ipapiProvider) checkSingle(ctx context.Context, client *http.Client, ip, apiKey string) (Result, error) {
	q := url.Values{}
	q.Set("q", ip)
	q.Set("key", strings.TrimSpace(apiKey))
	endpoint := fmt.Sprintf("https://api.ipapi.is/?%s", q.Encode())

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", "Resin-RiskCheck/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("ipapi.is http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return Result{}, err
	}

	var payload struct {
		Error        string `json:"error"`
		IsDatacenter bool   `json:"is_datacenter"`
		IsTor        bool   `json:"is_tor"`
		IsProxy      bool   `json:"is_proxy"`
		IsVPN        bool   `json:"is_vpn"`
		IsAbuser     bool   `json:"is_abuser"`
		IsMobile     bool   `json:"is_mobile"`
		Company      struct {
			Type        string `json:"type"`
			AbuserScore string `json:"abuser_score"`
		} `json:"company"`
		ASN struct {
			Type        string `json:"type"`
			AbuserScore string `json:"abuser_score"`
		} `json:"asn"`
		Location struct {
			CountryCode string `json:"country_code"`
		} `json:"location"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, fmt.Errorf("ipapi.is decode: %w", err)
	}
	if payload.Error != "" {
		return Result{}, fmt.Errorf("ipapi.is error: %s", payload.Error)
	}

	score := 0
	if s := parseIPAPIAbuserScore(payload.Company.AbuserScore); s > score {
		score = s
	}
	if s := parseIPAPIAbuserScore(payload.ASN.AbuserScore); s > score {
		score = s
	}
	if payload.IsDatacenter && score < 35 {
		score = 35
	}
	if payload.IsVPN && score < 60 {
		score = 60
	}
	if payload.IsProxy && score < 75 {
		score = 75
	}
	if payload.IsAbuser && score < 80 {
		score = 80
	}
	if payload.IsTor && score < 95 {
		score = 95
	}

	ipType := strings.TrimSpace(payload.Company.Type)
	if ipType == "" {
		ipType = strings.TrimSpace(payload.ASN.Type)
	}
	if ipType == "" {
		if payload.IsDatacenter {
			ipType = "hosting"
		} else if payload.IsMobile {
			ipType = "mobile"
		}
	}
	isProxy := payload.IsProxy || payload.IsVPN || payload.IsTor
	tags := NormalizeTags(ipType, isProxy)
	if payload.IsDatacenter {
		hasDC := false
		for _, t := range tags {
			if t == "datacenter" {
				hasDC = true
				break
			}
		}
		if !hasDC {
			tags = append([]string{"datacenter"}, tags...)
		}
	}

	return Result{
		IP:          ip,
		Score:       score,
		RiskLevel:   scoreToLevel(score),
		Provider:    ProviderIPAPI,
		IsProxy:     isProxy,
		IPType:      ipType,
		CountryCode: strings.ToLower(strings.TrimSpace(payload.Location.CountryCode)),
		Tags:        tags,
		CheckedAt:   time.Now().UTC().Format(time.RFC3339),
	}, nil
}
