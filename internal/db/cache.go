package db

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// registryCache keeps hot-path routing data (providers + route rules) in memory.
// Mutations go through Store write methods, which invalidate the snapshot; the
// request path then reads a shared snapshot without touching SQLite.
type registryCache struct {
	mu          sync.RWMutex
	providers   []model.Provider
	rules       []model.RouteRule
	apiKeys     []model.ApiKey
	valid       bool
	gen         uint64
	stats       *model.OverviewStats
	statsExpiry time.Time
}

func (s *Store) invalidate() {
	s.cache.mu.Lock()
	s.cache.valid = false
	s.cache.gen++
	s.cache.mu.Unlock()
}

func (s *Store) ensureSnapshotLocked() ([]model.Provider, []model.RouteRule, []model.ApiKey, error) {
	for {
		s.cache.mu.RLock()
		if s.cache.valid {
			p, r, k := s.cache.providers, s.cache.rules, s.cache.apiKeys
			s.cache.mu.RUnlock()
			return p, r, k, nil
		}
		gen := s.cache.gen
		s.cache.mu.RUnlock()

		providers, rules, apiKeys, err := s.reloadAll()
		if err != nil {
			return nil, nil, nil, err
		}

		s.cache.mu.Lock()
		if s.cache.gen == gen {
			s.cache.providers = providers
			s.cache.rules = rules
			s.cache.apiKeys = apiKeys
			s.cache.valid = true
			s.cache.mu.Unlock()
			return providers, rules, apiKeys, nil
		}
		s.cache.mu.Unlock()
	}
}

// snapshotProviders returns a consistent providers snapshot, loading from SQLite
// only when invalidated. The returned slice is shared and MUST be treated as
// read-only.
func (s *Store) snapshotProviders() ([]model.Provider, error) {
	p, _, _, err := s.ensureSnapshotLocked()
	return p, err
}

// snapshotRules returns a consistent route rules snapshot (see snapshotProviders).
func (s *Store) snapshotRules() ([]model.RouteRule, error) {
	_, r, _, err := s.ensureSnapshotLocked()
	return r, err
}

func (s *Store) snapshotApiKeys() ([]model.ApiKey, error) {
	_, _, k, err := s.ensureSnapshotLocked()
	return k, err
}

func (s *Store) getCachedStats() *model.OverviewStats {
	s.cache.mu.RLock()
	defer s.cache.mu.RUnlock()
	if s.cache.stats != nil && time.Now().Before(s.cache.statsExpiry) {
		cp := *s.cache.stats
		return &cp
	}
	return nil
}

func (s *Store) setCachedStats(stats *model.OverviewStats, ttl time.Duration) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	cp := *stats
	s.cache.stats = &cp
	s.cache.statsExpiry = time.Now().Add(ttl)
}

// updateCachedProviderLatency records a probe latency in the snapshot.
//
// The snapshot slice is shared with every reader, so the update is a
// copy-on-write: mutating an element in place would race with a reader
// iterating the same slice.
func (s *Store) updateCachedProviderLatency(id string, latencyMs int64) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if !s.cache.valid {
		return
	}
	for i := range s.cache.providers {
		if s.cache.providers[i].ID == id {
			updated := make([]model.Provider, len(s.cache.providers))
			copy(updated, s.cache.providers)
			updated[i].LastLatencyMs = latencyMs
			s.cache.providers = updated
			break
		}
	}
}

// updateCachedProviderQuota records a balance in the snapshot.
//
// Like the latency update, it replaces the slice instead of mutating it, so a
// reader holding the previous snapshot never observes a torn value.
func (s *Store) updateCachedProviderQuota(id string, quota *model.ProviderQuota) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if !s.cache.valid {
		return
	}
	for i := range s.cache.providers {
		if s.cache.providers[i].ID == id {
			updated := make([]model.Provider, len(s.cache.providers))
			copy(updated, s.cache.providers)
			updated[i].Quota = quota
			s.cache.providers = updated
			break
		}
	}
}

func (s *Store) reloadAll() ([]model.Provider, []model.RouteRule, []model.ApiKey, error) {
	providers, err := s.listProvidersFromDB()
	if err != nil {
		return nil, nil, nil, err
	}
	rules, err := s.listRouteRulesFromDB()
	if err != nil {
		return nil, nil, nil, err
	}
	apiKeys, err := s.listApiKeysFromDB()
	if err != nil {
		return nil, nil, nil, err
	}
	return providers, rules, apiKeys, nil
}

// StartRetentionLoop prunes decision_logs older than the retention window and
// checkpoints/truncates the WAL, on the given interval. Stops when ctx is done.
func (s *Store) StartRetentionLoop(ctx context.Context, retention, interval time.Duration) {
	if retention <= 0 {
		retention = 7 * 24 * time.Hour
	}
	if interval <= 0 {
		interval = time.Hour
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		s.prune(context.Background(), retention)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.prune(context.Background(), retention)
			}
		}
	}()
}

func (s *Store) prune(ctx context.Context, retention time.Duration) {
	cutoff := time.Now().Add(-retention)
	res, err := s.db.ExecContext(ctx, "DELETE FROM decision_logs WHERE created_at < ?", cutoff)
	if err != nil {
		log.Printf("[db] retention prune failed: %v", err)
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("[db] pruned %d decision logs older than %s", n, retention)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		log.Printf("[db] wal checkpoint failed: %v", err)
	}
}
