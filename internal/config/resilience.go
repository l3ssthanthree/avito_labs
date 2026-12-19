package config

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

type RetryConfig struct {
	Attempts           int
	Initial, Max       time.Duration
	Multiplier, Jitter float64
}

type PushConfig struct {
	RPS, Burst          int
	Failures, Successes int
	Cooldown            time.Duration
}

type CacheConfig struct {
	TTL                time.Duration
	MaxEntries, Shards int
}

func loadResilience(cfg *Config) error {
	for name, target := range map[string]*int{
		"PUSH_RETRY_MAX_ATTEMPTS": &cfg.Retry.Attempts,
		"PUSH_RATE_LIMIT_RPS":     &cfg.Push.RPS,
		"PUSH_RATE_LIMIT_BURST":   &cfg.Push.Burst,
		"PUSH_BREAKER_FAILURES":   &cfg.Push.Failures,
		"PUSH_BREAKER_SUCCESSES":  &cfg.Push.Successes,
		"CACHE_MAX_ENTRIES":       &cfg.Cache.MaxEntries,
		"CACHE_SHARDS":            &cfg.Cache.Shards,
	} {
		v, err := integer(name)
		if err != nil {
			return err
		}
		if v <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
		*target = int(v)
	}
	for name, target := range map[string]*time.Duration{
		"PUSH_BACKOFF_INITIAL":  &cfg.Retry.Initial,
		"PUSH_BACKOFF_MAX":      &cfg.Retry.Max,
		"PUSH_BREAKER_COOLDOWN": &cfg.Push.Cooldown,
		"CACHE_TTL":             &cfg.Cache.TTL,
	} {
		v, err := duration(name)
		if err != nil {
			return err
		}
		*target = v
	}
	if cfg.Cache.Shards > cfg.Cache.MaxEntries {
		return fmt.Errorf("CACHE_SHARDS exceeds CACHE_MAX_ENTRIES")
	}
	if cfg.Retry.Initial > cfg.Retry.Max {
		return fmt.Errorf("PUSH_BACKOFF_INITIAL exceeds PUSH_BACKOFF_MAX")
	}
	var err error
	cfg.Retry.Multiplier, err = decimal("PUSH_BACKOFF_MULTIPLIER")
	if err != nil {
		return err
	}
	if cfg.Retry.Multiplier <= 1 {
		return fmt.Errorf("PUSH_BACKOFF_MULTIPLIER must exceed 1")
	}
	cfg.Retry.Jitter, err = decimal("PUSH_BACKOFF_JITTER")
	if err != nil {
		return err
	}
	if cfg.Retry.Jitter <= 0 || cfg.Retry.Jitter > 1 {
		return fmt.Errorf("PUSH_BACKOFF_JITTER must be in (0,1]")
	}
	return nil
}

func decimal(name string) (float64, error) {
	raw, err := required(name)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s must be finite", name)
	}
	return v, nil
}
