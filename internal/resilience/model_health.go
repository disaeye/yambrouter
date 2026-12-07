package resilience

import (
	"strings"
	"sync"
	"time"
)

// ModelAvailabilityState classifies the observed availability of a (provider, model) pair.
type ModelAvailabilityState string

const (
	ModelAvailable      ModelAvailabilityState = "available"
	ModelRateLimited    ModelAvailabilityState = "rate_limited"
	ModelQuotaExhausted ModelAvailabilityState = "quota_exhausted"
	ModelAuthError      ModelAvailabilityState = "auth_error"
	ModelNotFound       ModelAvailabilityState = "model_not_found"
	ModelUnavailable    ModelAvailabilityState = "unavailable"
	ModelUnknown        ModelAvailabilityState = "unknown"
)

// ModelHealthRecord records the latest availability probe or live observation for
// a single (provider, model) pair.
type ModelHealthRecord struct {
	ProviderID   string                 `json:"provider_id"`
	ProviderName string                 `json:"provider_name,omitempty"`
	Model        string                 `json:"model"`
	TargetModel  string                 `json:"target_model,omitempty"`
	APIFormat    string                 `json:"api_format,omitempty"`
	State        ModelAvailabilityState `json:"state"`
	LatencyMs    int64                  `json:"latency_ms"`
	StatusCode   int                    `json:"status_code,omitempty"`
	Error        string                 `json:"error,omitempty"`
	ProbedAt     time.Time              `json:"probed_at"`
	Mode         string                 `json:"mode"` // "inference" | "passive"
}

// ModelHealthTracker stores per-(provider, model) availability records in memory.
type ModelHealthTracker struct {
	mu      sync.RWMutex
	records map[string]ModelHealthRecord
}

// NewModelHealthTracker creates an empty tracker.
func NewModelHealthTracker() *ModelHealthTracker {
	return &ModelHealthTracker{
		records: make(map[string]ModelHealthRecord),
	}
}

func modelHealthKey(providerID, modelName string) string {
	return providerID + "|" + strings.ToLower(strings.TrimSpace(modelName))
}

// Record stores or overwrites the latest observation for a (provider, model) pair.
func (t *ModelHealthTracker) Record(rec ModelHealthRecord) {
	if rec.ProviderID == "" || strings.TrimSpace(rec.Model) == "" {
		return
	}
	if rec.ProbedAt.IsZero() {
		rec.ProbedAt = time.Now()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.records[modelHealthKey(rec.ProviderID, rec.Model)] = rec
}

// Get returns the latest record for a (provider, model) pair.
func (t *ModelHealthTracker) Get(providerID, modelName string) (ModelHealthRecord, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	rec, ok := t.records[modelHealthKey(providerID, modelName)]
	return rec, ok
}

// Snapshot returns all recorded (provider, model) health observations.
func (t *ModelHealthTracker) Snapshot() []ModelHealthRecord {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]ModelHealthRecord, 0, len(t.records))
	for _, rec := range t.records {
		out = append(out, rec)
	}
	return out
}

// ForgetProvider removes all model records belonging to a deleted or updated provider.
func (t *ModelHealthTracker) ForgetProvider(providerID string) {
	prefix := providerID + "|"
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.records {
		if strings.HasPrefix(k, prefix) {
			delete(t.records, k)
		}
	}
}

// IsModelUnhealthy reports whether a (provider, model) pair recently failed an
// availability check (model_not_found / auth_error / quota_exhausted) within ttl.
func (t *ModelHealthTracker) IsModelUnhealthy(providerID, modelName string, now time.Time, ttl time.Duration) bool {
	rec, ok := t.Get(providerID, modelName)
	if !ok {
		return false
	}
	if ttl > 0 && now.Sub(rec.ProbedAt) > ttl {
		return false
	}
	switch rec.State {
	case ModelNotFound, ModelAuthError, ModelQuotaExhausted:
		return true
	default:
		return false
	}
}
