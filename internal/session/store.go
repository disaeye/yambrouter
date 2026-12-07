package session

import (
	"sync"
	"time"
)

// Entry holds the affinity data for a single session.
type Entry struct {
	SessionID  string
	ProviderID string
	ModelName  string
	LastActive time.Time
	Hits       int
}

// Store maintains in-memory session-to-provider mappings to preserve Prompt Cache.
type Store struct {
	mu      sync.RWMutex
	entries map[string]*Entry
	ttl     time.Duration

	// stop ends the background cleanup goroutine.
	stop     chan struct{}
	stopOnce sync.Once
}

// NewStore initializes a SessionStore with default TTL (e.g. 5 minutes).
//
// The background cleanup goroutine runs until Close is called. Without that
// exit, a store that is replaced — on reload, in a test that builds many
// handlers — leaves a goroutine and a ticker alive forever, and the old
// store's map keeps being swept.
func NewStore(ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	s := &Store{
		entries: make(map[string]*Entry),
		ttl:     ttl,
		stop:    make(chan struct{}),
	}
	go s.cleanupLoop()
	return s
}

// Close stops the background cleanup goroutine. The store stays readable
// afterwards; only the periodic sweep stops.
func (s *Store) Close() {
	s.stopOnce.Do(func() {
		close(s.stop)
	})
}

// Get retrieves the active provider ID bound to the session if not expired.
func (s *Store) Get(sessionID string) (providerID string, found bool) {
	if sessionID == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[sessionID]
	if !ok {
		return "", false
	}

	if time.Since(entry.LastActive) > s.ttl {
		delete(s.entries, sessionID)
		return "", false
	}

	entry.LastActive = time.Now()
	entry.Hits++
	return entry.ProviderID, true
}

// Bind assigns a session to a specific provider.
func (s *Store) Bind(sessionID, providerID, modelName string) {
	if sessionID == "" || providerID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries[sessionID] = &Entry{
		SessionID:  sessionID,
		ProviderID: providerID,
		ModelName:  modelName,
		LastActive: time.Now(),
		Hits:       1,
	}
}

// Unbind removes a session affinity (e.g. when provider fails and needs fallback).
func (s *Store) Unbind(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, sessionID)
}

// Count returns the number of active sessions in memory.
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}

func (s *Store) cleanupLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.mu.Lock()
			now := time.Now()
			for id, entry := range s.entries {
				if now.Sub(entry.LastActive) > s.ttl {
					delete(s.entries, id)
				}
			}
			s.mu.Unlock()
		}
	}
}
