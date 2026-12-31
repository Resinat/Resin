package riskcheck

import (
	"errors"
	"testing"
)

func TestConfigNormalize(t *testing.T) {
	cfg := DefaultConfig()
	norm, err := cfg.Normalize()
	if err != nil {
		t.Fatalf("DefaultConfig.Normalize: %v", err)
	}
	if norm.Provider != ProviderProxyCheck || norm.Threshold != 75 || norm.CacheTTLHours != 168 {
		t.Fatalf("unexpected normalized config: %+v", norm)
	}

	bad := cfg
	bad.Provider = "unknown"
	if _, err := bad.Normalize(); err == nil {
		t.Fatalf("expected error on unknown provider")
	}

	bad2 := cfg
	bad2.Threshold = 0
	if _, err := bad2.Normalize(); err == nil {
		t.Fatalf("expected error on threshold=0")
	}
}

func TestScoreToLevel(t *testing.T) {
	if scoreToLevel(0) != "low" || scoreToLevel(30) != "medium" || scoreToLevel(60) != "high" || scoreToLevel(85) != "very high" {
		t.Fatalf("unexpected score levels")
	}
}

func TestIsRateLimitOrBlockErr(t *testing.T) {
	if !isRateLimitOrBlockErr(errors.New("proxycheck http 429")) {
		t.Fatalf("expected 429 to match rate limit")
	}
	if !isRateLimitOrBlockErr(errors.New("proxycheck status=denied daily limit reached")) {
		t.Fatalf("expected denied/limit to match rate limit")
	}
	if isRateLimitOrBlockErr(errors.New("context deadline exceeded")) {
		t.Fatalf("timeout should not be classified as rate limit")
	}
}

func TestPerProviderAPIKeysAndMigration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Provider = ProviderIPAPI
	cfg.APIKey = "legacy-ipapi-key"
	norm, err := cfg.Normalize()
	if err != nil {
		t.Fatalf("normalize ipapi with legacy key: %v", err)
	}
	if norm.IPAPIKey != "legacy-ipapi-key" || norm.KeyForProvider(ProviderIPAPI) != "legacy-ipapi-key" {
		t.Fatalf("expected legacy key migration to ipapi_api_key, got %+v", norm)
	}

	multi := DefaultConfig()
	multi.Provider = ProviderBlocklistsBoth
	multi.ProxyCheckAPIKey = "pc-key"
	multi.IPAPIKey = "ipapi-key"
	multi.AbuseIPDBAPIKey = "abuse-key"
	normMulti, err := multi.Normalize()
	if err != nil {
		t.Fatalf("normalize multi-key config: %v", err)
	}
	if normMulti.KeyForProvider(ProviderProxyCheck) != "pc-key" ||
		normMulti.KeyForProvider(ProviderIPAPI) != "ipapi-key" ||
		normMulti.KeyForProvider(ProviderAbuseIPDB) != "abuse-key" {
		t.Fatalf("unexpected resolved keys: %+v", normMulti.Keys())
	}
}

func TestCombineMultiCrossScores(t *testing.T) {
	// 2 sources: single-source 50 vs 0 -> calibrated 30
	s2 := combineMultiCrossScores([]Result{
		{Score: 0, IsProxy: false},
		{Score: 50, IsProxy: true},
	})
	if s2 != 30 {
		t.Fatalf("expected 30 for 2-source [0,50], got %d", s2)
	}

	// 3 sources: clean residential ISP misflagged by 1 source [0, 0, 50] -> low score ~9
	s3Clean := combineMultiCrossScores([]Result{
		{Score: 0, IsProxy: false},
		{Score: 0, IsProxy: false},
		{Score: 50, IsProxy: true},
	})
	if s3Clean > 15 {
		t.Fatalf("expected single-source false positive to be suppressed (<=15), got %d", s3Clean)
	}

	// 3 sources: 2 sources confirm high risk [0, 75, 85] -> top-2 avg 80
	s3High := combineMultiCrossScores([]Result{
		{Score: 0, IsProxy: false},
		{Score: 75, IsProxy: true},
		{Score: 85, IsProxy: true},
	})
	if s3High != 80 {
		t.Fatalf("expected 80 for 3-source consensus [0,75,85], got %d", s3High)
	}

	// 4 sources: 1 strong confirmed proxy [0, 10, 10, 85] -> blended high enough to catch
	s4Strong := combineMultiCrossScores([]Result{
		{Score: 0, IsProxy: false},
		{Score: 10, IsProxy: false},
		{Score: 10, IsProxy: false},
		{Score: 85, IsProxy: true},
	})
	if s4Strong != 55 {
		t.Fatalf("expected 55 for 4-source single strong proxy [0,10,10,85], got %d", s4Strong)
	}
}

func TestSplitAPIKeysAndRotation(t *testing.T) {
	keys := splitAPIKeys(" k1 , k2\nk3;k2 \n ")
	if len(keys) != 3 || keys[0] != "k1" || keys[1] != "k2" || keys[2] != "k3" {
		t.Fatalf("unexpected split keys: %v", keys)
	}

	// Simulate first key hitting 429 rate limit, second key succeeding.
	tried := []string{}
	val, err := runWithKeyRotation("test_rot", "keyA,keyB", func(k string) (string, error) {
		tried = append(tried, k)
		if k == "keyA" {
			return "", errors.New("http 429 too many requests")
		}
		return "ok-" + k, nil
	})
	if err != nil || val != "ok-keyB" {
		t.Fatalf("expected failover to keyB, got val=%q err=%v tried=%v", val, err, tried)
	}
	if len(tried) != 2 {
		t.Fatalf("expected 2 attempts, got %v", tried)
	}
}
