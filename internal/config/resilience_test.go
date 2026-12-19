package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadResilience(t *testing.T) {
	for key, value := range map[string]string{
		"PUSH_RETRY_MAX_ATTEMPTS": "3", "PUSH_BACKOFF_INITIAL": "100ms", "PUSH_BACKOFF_MAX": "2s",
		"PUSH_BACKOFF_MULTIPLIER": "2.0", "PUSH_BACKOFF_JITTER": "0.2",
		"PUSH_RATE_LIMIT_RPS": "20", "PUSH_RATE_LIMIT_BURST": "40",
		"PUSH_BREAKER_FAILURES": "5", "PUSH_BREAKER_SUCCESSES": "2", "PUSH_BREAKER_COOLDOWN": "10s",
		"CACHE_MAX_ENTRIES": "100", "CACHE_SHARDS": "4", "CACHE_TTL": "30s",
	} {
		t.Setenv(key, value)
	}
	var cfg Config
	if err := loadResilience(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Push.Burst != 40 || cfg.Retry.Max != 2*time.Second || cfg.Cache.Shards != 4 {
		t.Fatalf("invalid configuration: %v %v %v", cfg.Push, cfg.Retry, cfg.Cache)
	}
	for key, value := range map[string]string{
		"PUSH_RETRY_MAX_ATTEMPTS": "0", "PUSH_BACKOFF_INITIAL": "3s", "PUSH_BACKOFF_MAX": "",
		"PUSH_BACKOFF_MULTIPLIER": "NaN", "PUSH_BACKOFF_JITTER": "1.1",
		"PUSH_RATE_LIMIT_RPS": "-1", "PUSH_RATE_LIMIT_BURST": "0",
		"PUSH_BREAKER_FAILURES": "0", "PUSH_BREAKER_SUCCESSES": "0", "PUSH_BREAKER_COOLDOWN": "0s",
		"CACHE_MAX_ENTRIES": "0", "CACHE_SHARDS": "101", "CACHE_TTL": "-1s",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if err := loadResilience(&Config{}); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
