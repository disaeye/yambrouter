// Package responsecache stores completed responses so an identical request can
// be answered without calling the upstream again.
//
// Scope, stated plainly: this is an EXACT-match cache. Two requests hit the same
// entry only when their normalized IR is byte-for-byte equivalent after the
// non-semantic fields are removed. It is not a semantic cache.
//
// The reason is a dependency and correctness trade-off, not a limitation
// overlooked. Real semantic matching needs an embedding model plus a vector
// index: that is a large dependency and an operational burden (a model to host
// or pay for, vectors to store and re-index when the model changes), and it
// introduces false hits, where a "similar enough" request receives an answer to
// a different question. For a gateway whose whole value proposition is that
// conversions are faithful and losses are reported, silently answering a
// different question is a worse failure than spending an extra upstream call.
//
// An operator who genuinely needs similarity can supply a SimilarityFunc through
// WithSimilarity; the cache then reuses entries the function declares
// equivalent. Nothing is approximated by default.
//
// The cache is off unless explicitly enabled. Caching changes what a caller
// receives (an answer that was computed earlier, under different sampling
// conditions), so it must be an informed choice, never a surprise.
//
// Streaming and cache lookups are on different sides of it: the entry holds the
// accumulated IR response, and whichever client asks next gets it rendered in
// its own protocol and streaming mode. The cache therefore does not need to
// store anything protocol-specific.
package responsecache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// Config controls the cache.
//
// Every field carries an explicit json tag. Without one, encoding/json matches
// the Go field name case-insensitively but ignores underscores, so an operator
// writing `model_scope` would have the setting silently discarded — the same
// failure mode as a request struct that omits a field.
type Config struct {
	// Enabled turns the cache on. The zero value is off.
	Enabled bool `json:"enabled"`
	// TTL is how long an entry stays valid. Zero uses DefaultTTL. It accepts a
	// human-friendly string ("10m") or nanoseconds as a number.
	TTL Duration `json:"ttl,omitempty"`
	// MaxEntries bounds the cache. Zero uses DefaultMaxEntries. A bound is
	// mandatory: an unbounded response cache is a memory leak with a friendly
	// name, since responses are large and the key space is caller-controlled.
	MaxEntries int `json:"max_entries,omitempty"`
	// MaxEntryBytes rejects responses too large to be worth caching. Caching a
	// huge response evicts many useful small ones for one entry.
	MaxEntryBytes int `json:"max_entry_bytes,omitempty"`
	// Namespace separates cache keys, so two deployments sharing a store (or a
	// test suite) cannot read each other's entries.
	Namespace string `json:"namespace,omitempty"`
	// ModelScope includes the resolved model in the key. Almost always wanted:
	// the same prompt sent to a different model must not return the other
	// model's answer. Exposed as a knob because a deployment that routes one
	// logical model across interchangeable providers may want to share.
	ModelScope bool `json:"model_scope,omitempty"`
}

// Defaults.
const (
	DefaultTTL           = 10 * time.Minute
	DefaultMaxEntries    = 512
	DefaultMaxEntryBytes = 1 << 20 // 1 MiB
)

// Entry is one cached response.
type Entry struct {
	// Key is the cache key.
	Key string `json:"key"`
	// Model is the model the response was produced for.
	Model string `json:"model"`
	// Response is the accumulated IR response, protocol-neutral so it can be
	// rendered for any client.
	Response *ir.Response `json:"response"`
	// PromptTokens and friends are the ORIGINAL usage. Reporting them on a hit
	// keeps the token accounting honest about what the upstream actually spent,
	// while SavedTokens records what the hit avoided.
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	// Created is when the entry was stored, used for TTL.
	Created time.Time `json:"created"`
	// Hits counts how many lookups were served from this entry.
	Hits int64 `json:"hits"`
	// ApproxBytes is the entry's serialized size, used for the size bound.
	ApproxBytes int `json:"approx_bytes"`
}

// SimilarityFunc decides whether two cache keys are interchangeable.
//
// It exists so an operator with real embedding infrastructure can add semantic
// matching without this package depending on a model. It must be conservative:
// returning true for non-equivalent requests returns a wrong answer, which is
// worse than a cache miss.
type SimilarityFunc func(a, b string) bool

// Stats reports cache activity.
type Stats struct {
	Enabled    bool  `json:"enabled"`
	Entries    int   `json:"entries"`
	MaxEntries int   `json:"max_entries"`
	Hits       int64 `json:"hits"`
	Misses     int64 `json:"misses"`
	Evictions  int64 `json:"evictions"`
	Expired    int64 `json:"expired"`
	// SavedPromptTokens and SavedCompletionTokens are the upstream tokens the
	// cache avoided spending.
	SavedPromptTokens     int64 `json:"saved_prompt_tokens"`
	SavedCompletionTokens int64 `json:"saved_completion_tokens"`
	Bytes                 int64 `json:"bytes"`
}

// Cache is a bounded, TTL'd response cache.
type Cache struct {
	cfg        Config
	mu         sync.Mutex
	entries    map[string]*Entry
	order      []string // insertion order, for FIFO eviction
	similarity SimilarityFunc
	// enabled is the live switch. It starts from the configured value and can
	// be changed at runtime from the console without rebuilding the cache.
	enabled atomic.Bool
	// stats
	hits, misses, evictions, expired int64
	savedPrompt, savedCompletion     int64
	now                              func() time.Time
}

// New builds a cache. A nil cache (from NewCache(nil)) is valid and inert, so
// callers never need a nil check.
func New(cfg Config) *Cache {
	if cfg.TTL <= 0 {
		cfg.TTL = D(DefaultTTL)
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = DefaultMaxEntries
	}
	if cfg.MaxEntryBytes <= 0 {
		cfg.MaxEntryBytes = DefaultMaxEntryBytes
	}
	cache := &Cache{
		cfg:     cfg,
		entries: map[string]*Entry{},
		now:     time.Now,
	}
	cache.enabled.Store(cfg.Enabled)
	return cache
}

// WithSimilarity attaches a similarity function, enabling approximate reuse.
//
// It is separate from New so the conservative default (exact match only) is
// impossible to enable by accident.
func (c *Cache) WithSimilarity(f SimilarityFunc) *Cache {
	if c == nil {
		return c
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.similarity = f
	return c
}

// SetNow overrides the clock, for tests.
func (c *Cache) SetNow(f func() time.Time) {
	if c == nil || f == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = f
}

// Enabled reports whether the cache will store or serve anything.
func (c *Cache) Enabled() bool { return c != nil && c.enabled.Load() }

// SetEnabled turns the cache on or off at runtime. Existing entries are kept so
// a temporary switch-off does not discard a warm cache.
func (c *Cache) SetEnabled(enabled bool) {
	if c == nil {
		return
	}
	c.enabled.Store(enabled)
}

// Get returns a cached response for a key.
//
// A hit refreshes the entry's position, so a frequently used entry is not
// evicted by a wave of one-off requests. This is the cheap approximation of LRU
// that fits a FIFO list without a second data structure.
func (c *Cache) Get(key string) (*Entry, bool) {
	if !c.Enabled() || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if e, ok := c.entries[key]; ok {
		if c.isExpired(e) {
			c.removeLocked(key)
			c.expired++
			c.misses++
			return nil, false
		}
		e.Hits++
		c.hits++
		c.savedPrompt += int64(e.PromptTokens)
		c.savedCompletion += int64(e.CompletionTokens)
		c.touchLocked(key)
		return e, true
	}

	// Only consult the similarity function when patterns could actually match;
	// with no function configured this stays an exact-match cache.
	if c.similarity != nil {
		for existing, e := range c.entries {
			if c.isExpired(e) {
				continue
			}
			if c.similarity(key, existing) {
				e.Hits++
				c.hits++
				c.savedPrompt += int64(e.PromptTokens)
				c.savedCompletion += int64(e.CompletionTokens)
				c.touchLocked(existing)
				return e, true
			}
		}
	}

	c.misses++
	return nil, false
}

// Put stores a response. Entries that are too large, empty, or would exceed the
// bound are declined rather than silently degrading the cache.
func (c *Cache) Put(key, model string, resp *ir.Response, promptTokens, completionTokens int) bool {
	if !c.Enabled() || key == "" || resp == nil {
		return false
	}
	// An empty response is not worth caching and would poison later requests
	// with a wrong, empty answer.
	if len(resp.Choices) == 0 {
		return false
	}
	blob, err := json.Marshal(resp)
	if err != nil {
		return false
	}
	if len(blob) > c.cfg.MaxEntryBytes {
		return false
	}

	entry := &Entry{
		Key:              key,
		Model:            model,
		Response:         resp,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		Created:          c.now(),
		ApproxBytes:      len(blob),
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	c.entries[key] = entry
	c.evictLocked()
	return true
}

// isExpired reports whether an entry is past its TTL.
func (c *Cache) isExpired(e *Entry) bool {
	return c.now().Sub(e.Created) > c.cfg.TTL.Std()
}

// touchLocked moves a key to the end of the eviction order.
func (c *Cache) touchLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, key)
}

// removeLocked drops an entry and its ordering record.
func (c *Cache) removeLocked(key string) {
	delete(c.entries, key)
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// evictLocked enforces the bound.
//
// It runs only when the cache is actually over its bound. Reclaiming expired
// entries on every write would make Purge() almost never find anything, which
// is surprising for a method whose whole job is to reclaim dead entries; and
// scanning the whole order list on each insert would make writes O(n) for no
// benefit while the cache is under its limit.
func (c *Cache) evictLocked() {
	if len(c.entries) <= c.cfg.MaxEntries {
		return
	}
	// Over the bound: reclaim dead space first, since that is free, and only
	// then discard entries that may still be useful.
	for _, key := range append([]string(nil), c.order...) {
		if len(c.entries) <= c.cfg.MaxEntries {
			break
		}
		if e, ok := c.entries[key]; ok && c.isExpired(e) {
			c.removeLocked(key)
			c.expired++
		}
	}
	for len(c.entries) > c.cfg.MaxEntries && len(c.order) > 0 {
		victim := c.order[0]
		c.removeLocked(victim)
		c.evictions++
	}
}

// Purge drops expired entries and reports how many were removed.
func (c *Cache) Purge() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, key := range append([]string(nil), c.order...) {
		if e, ok := c.entries[key]; ok && c.isExpired(e) {
			c.removeLocked(key)
			c.expired++
			n++
		}
	}
	return n
}

// Reset empties the cache but keeps the counters, so an operator can clear a
// poisoned cache (for example after changing an upstream prompt) and still see
// the session's hit rate.
func (c *Cache) Reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*Entry{}
	c.order = nil
}

// Stats returns a snapshot of cache activity.
func (c *Cache) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var bytes int64
	for _, e := range c.entries {
		bytes += int64(e.ApproxBytes)
	}
	return Stats{
		Enabled:               c.Enabled(),
		Entries:               len(c.entries),
		MaxEntries:            c.cfg.MaxEntries,
		Hits:                  c.hits,
		Misses:                c.misses,
		Evictions:             c.evictions,
		Expired:               c.expired,
		SavedPromptTokens:     c.savedPrompt,
		SavedCompletionTokens: c.savedCompletion,
		Bytes:                 bytes,
	}
}

// Config returns the cache configuration, for display.
func (c *Cache) Config() Config {
	if c == nil {
		return Config{}
	}
	return c.cfg
}

// Key derives a cache key from a request.
//
// Fields that would fragment the cache without changing the answer are excluded:
//
//   - Stream and StreamOptions: a cached answer is replayable in either mode, so
//     the same logical request must not occupy two entries.
//   - Metadata, User: caller-supplied tracking values, not semantics.
//   - PromptCacheKey: an upstream routing hint.
//   - BetaFeatures ordering is normalized because two clients listing the same
//     flags in different orders are making the same request.
//
// Extra is included: it carries protocol fields the IR did not model, and
// excluding it would return an answer computed under different parameters.
func Key(req *ir.Request, model string, cfg Config) string {
	if req == nil {
		return ""
	}
	h := sha256.New()
	writePart(h, cfg.Namespace)
	if cfg.ModelScope {
		writePart(h, model)
	}
	writePart(h, req.Model)

	// System prompt, in order: reordering it changes meaning.
	for _, p := range req.System {
		writePart(h, string(p.Kind))
		writePart(h, p.Text)
	}
	// Messages, in order: a conversation's order is its meaning.
	for _, m := range req.Messages {
		writePart(h, string(m.Role))
		for _, p := range m.Parts {
			writePart(h, string(p.Kind))
			writePart(h, p.Text)
			if p.ToolUse != nil {
				writePart(h, p.ToolUse.ID)
				writePart(h, p.ToolUse.Name)
				writePart(h, string(p.ToolUse.Arguments))
			}
			if p.ToolResult != nil {
				writePart(h, p.ToolResult.ToolUseID)
				// A tool result carries nested parts, so its content must be
				// walked rather than stringified: two different results must not
				// collide because their shape was flattened the same way.
				for _, rp := range p.ToolResult.Parts {
					writePart(h, string(rp.Kind))
					writePart(h, rp.Text)
				}
				if p.ToolResult.IsError {
					writePart(h, "error")
				}
			}
			if p.Image != nil {
				// Image identity: the source and bytes, so two different images
				// never collide. Data is fed directly rather than stringified to
				// avoid a large transient allocation on every lookup.
				writePart(h, p.Image.Source)
				writePart(h, p.Image.MediaType)
				writeBytes(h, p.Image.Data)
				writePart(h, p.Image.URL)
			}
			if p.Thinking != nil {
				writePart(h, p.Thinking.Text)
			}
		}
	}
	// Generation parameters determine the output, so they are part of identity.
	writeJSONPart(h, req.Generation)
	writeJSONPart(h, req.Tools)
	writeJSONPart(h, req.ToolChoice)
	writeJSONPart(h, req.Reasoning)
	writeJSONPart(h, req.ResponseFormat)
	writeJSONPart(h, req.SafetySettings)
	writeJSONPart(h, req.Extra)
	// Beta flags change semantics, so include them in a stable order.
	if len(req.BetaFeatures) > 0 {
		flags := append([]string(nil), req.BetaFeatures...)
		sort.Strings(flags)
		for _, f := range flags {
			writePart(h, f)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writePart feeds a length-prefixed field into the hash.
//
// The length prefix is what makes the encoding unambiguous: without it, the pair
// ("ab","c") and ("a","bc") would hash identically, so two different requests
// could share a cache entry.
func writePart(h interface{ Write([]byte) (int, error) }, s string) {
	var n [8]byte
	v := uint64(len(s))
	for i := 0; i < 8; i++ {
		n[i] = byte(v >> (8 * (7 - i)))
	}
	_, _ = h.Write(n[:])
	_, _ = h.Write([]byte(s))
}

// writeBytes feeds a length-prefixed byte slice into the hash.
func writeBytes(h interface{ Write([]byte) (int, error) }, b []byte) {
	var n [8]byte
	v := uint64(len(b))
	for i := 0; i < 8; i++ {
		n[i] = byte(v >> (8 * (7 - i)))
	}
	_, _ = h.Write(n[:])
	_, _ = h.Write(b)
}

// writeJSONPart feeds a JSON-marshalled value, tolerating nil.
func writeJSONPart(h interface{ Write([]byte) (int, error) }, v any) {
	if v == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	// A nil slice/pointer marshals to "null", which is the same as absent for
	// cache purposes; skipping it avoids a spurious distinction.
	if string(b) == "null" || string(b) == "{}" || string(b) == "[]" {
		return
	}
	writePart(h, string(b))
}

// HashText is a small helper for callers that need a stable key from plain text
// (for example an operator-supplied similarity function).
func HashText(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		writePart(h, p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// DescribeKey renders a short, human-readable key prefix for logs, so an
// operator can tell entries apart without exposing the full hash.
func DescribeKey(key string) string {
	if len(key) <= 12 {
		return key
	}
	return strings.TrimSpace(key[:12]) + "..."
}
