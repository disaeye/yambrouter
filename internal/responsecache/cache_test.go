package responsecache

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func testResponse(text string) *ir.Response {
	return &ir.Response{
		ID: "resp", Model: "m",
		Choices: []ir.Choice{{Parts: []ir.Part{{Kind: ir.PartText, Text: text}}}},
		Usage:   ir.Usage{InputTokens: 10, OutputTokens: 5},
	}
}

func simpleReq(text string) *ir.Request {
	return &ir.Request{
		Model:    "gpt-4o",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: text}}}},
	}
}

// TestDisabledByDefault: caching changes what a caller receives, so it must be
// an informed choice and never a surprise.
func TestDisabledByDefault(t *testing.T) {
	c := New(Config{})
	if c.Enabled() {
		t.Fatal("the zero config must be disabled")
	}
	key := Key(simpleReq("hi"), "gpt-4o", Config{})
	if c.Put(key, "gpt-4o", testResponse("x"), 1, 1) {
		t.Error("a disabled cache must not store")
	}
	if _, ok := c.Get(key); ok {
		t.Error("a disabled cache must not serve")
	}

	var nilCache *Cache
	if nilCache.Enabled() {
		t.Error("a nil cache is never enabled")
	}
	if _, ok := nilCache.Get("k"); ok {
		t.Error("a nil cache must be inert")
	}
	nilCache.Put("k", "m", testResponse("x"), 0, 0)
	nilCache.Reset()
	if nilCache.Purge() != 0 {
		t.Error("a nil cache purges nothing")
	}
}

func TestPutAndGet(t *testing.T) {
	c := New(Config{Enabled: true})
	key := Key(simpleReq("hello"), "gpt-4o", Config{ModelScope: true})

	if !c.Put(key, "gpt-4o", testResponse("world"), 10, 5) {
		t.Fatal("a normal response should be cached")
	}
	e, ok := c.Get(key)
	if !ok {
		t.Fatal("expected a hit")
	}
	if e.Response.Choices[0].Parts[0].Text != "world" {
		t.Errorf("wrong payload: %+v", e.Response)
	}
	if e.Hits != 1 {
		t.Errorf("hits should be tracked, got %d", e.Hits)
	}

	st := c.Stats()
	if st.Hits != 1 || st.Misses != 0 {
		t.Errorf("stats: %+v", st)
	}
	// Saved tokens are the upstream work the cache avoided.
	if st.SavedPromptTokens != 10 || st.SavedCompletionTokens != 5 {
		t.Errorf("saved tokens should accumulate: %+v", st)
	}
}

// TestKeyExcludesNonSemanticFields is the core correctness property: a key must
// not change because of fields that do not affect the answer, or the cache would
// miss constantly; and must change when semantics change, or it would return a
// wrong answer.
func TestKeyExcludesNonSemanticFields(t *testing.T) {
	cfg := Config{ModelScope: true}

	base := simpleReq("same question")
	baseKey := Key(base, "gpt-4o", cfg)

	t.Run("streaming mode does not change the key", func(t *testing.T) {
		r := simpleReq("same question")
		r.Stream = true
		r.StreamOptions = ir.StreamOptions{IncludeUsage: true}
		if Key(r, "gpt-4o", cfg) != baseKey {
			t.Error("a cached answer is replayable in either mode, so stream must not fork the key")
		}
	})

	t.Run("caller tracking metadata does not change the key", func(t *testing.T) {
		r := simpleReq("same question")
		r.Metadata = map[string]string{"trace": "abc"}
		r.User = "alice"
		if Key(r, "gpt-4o", cfg) != baseKey {
			t.Error("tracking values are not semantics")
		}
	})

	t.Run("prompt cache hint does not change the key", func(t *testing.T) {
		r := simpleReq("same question")
		r.PromptCacheKey = "upstream-hint"
		if Key(r, "gpt-4o", cfg) != baseKey {
			t.Error("a routing hint is not semantics")
		}
	})

	t.Run("different text changes the key", func(t *testing.T) {
		if Key(simpleReq("different question"), "gpt-4o", cfg) == baseKey {
			t.Error("different content must not share an entry")
		}
	})

	t.Run("different model changes the key", func(t *testing.T) {
		if Key(simpleReq("same question"), "claude-3-7", cfg) == baseKey {
			t.Error("the same prompt to another model must not return this answer")
		}
	})

	t.Run("generation parameters change the key", func(t *testing.T) {
		r := simpleReq("same question")
		temp := 0.9
		r.Generation.Temperature = &temp
		if Key(r, "gpt-4o", cfg) == baseKey {
			t.Error("sampling parameters change the output")
		}
	})

	t.Run("message order changes the key", func(t *testing.T) {
		a := &ir.Request{Model: "gpt-4o", Messages: []ir.Message{
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "a"}}},
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "b"}}},
		}}
		b := &ir.Request{Model: "gpt-4o", Messages: []ir.Message{
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "b"}}},
			{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "a"}}},
		}}
		if Key(a, "gpt-4o", cfg) == Key(b, "gpt-4o", cfg) {
			t.Error("a conversation's order is its meaning")
		}
	})

	t.Run("beta feature order is normalized", func(t *testing.T) {
		a := simpleReq("same question")
		a.BetaFeatures = []string{"x", "y"}
		b := simpleReq("same question")
		b.BetaFeatures = []string{"y", "x"}
		if Key(a, "gpt-4o", cfg) != Key(b, "gpt-4o", cfg) {
			t.Error("the same flags in a different order are the same request")
		}
		// But a different set is different.
		cc := simpleReq("same question")
		cc.BetaFeatures = []string{"x"}
		if Key(cc, "gpt-4o", cfg) == Key(a, "gpt-4o", cfg) {
			t.Error("a different flag set changes semantics")
		}
	})
}

// TestKeyLengthPrefixing guards against a concatenation collision: ("ab","c")
// and ("a","bc") must not hash the same, or two different conversations share an
// answer.
func TestKeyLengthPrefixing(t *testing.T) {
	cfg := Config{ModelScope: true}
	a := &ir.Request{Model: "gpt-4o", Messages: []ir.Message{
		{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "ab"}, {Kind: ir.PartText, Text: "c"}}},
	}}
	b := &ir.Request{Model: "gpt-4o", Messages: []ir.Message{
		{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "a"}, {Kind: ir.PartText, Text: "bc"}}},
	}}
	if Key(a, "gpt-4o", cfg) == Key(b, "gpt-4o", cfg) {
		t.Fatal("field boundaries must be hashed, or distinct requests collide")
	}
}

// TestImageContentAffectsKey: two different images must never collide, or one
// user could receive an answer about another user's image.
func TestImageContentAffectsKey(t *testing.T) {
	cfg := Config{ModelScope: true}
	mk := func(data []byte) *ir.Request {
		return &ir.Request{Model: "gpt-4o", Messages: []ir.Message{{
			Role: ir.RoleUser,
			Parts: []ir.Part{{
				Kind:  ir.PartImage,
				Image: &ir.Image{Source: "base64", MediaType: "image/png", Data: data},
			}},
		}}}
	}
	if Key(mk([]byte("AAAA")), "m", cfg) == Key(mk([]byte("BBBB")), "m", cfg) {
		t.Fatal("different image bytes must not share a cache entry")
	}
}

// TestNamespaceIsolatesDeployments keeps two deployments sharing a store from
// reading each other's entries.
func TestNamespaceIsolatesDeployments(t *testing.T) {
	r := simpleReq("hi")
	a := Key(r, "m", Config{Namespace: "prod", ModelScope: true})
	b := Key(r, "m", Config{Namespace: "staging", ModelScope: true})
	if a == b {
		t.Error("namespaces must separate keys")
	}
}

// TestModelScopeCanBeDisabled: a deployment routing one logical model across
// interchangeable providers may want to share entries.
func TestModelScopeCanBeDisabled(t *testing.T) {
	r := simpleReq("hi")
	scoped := Key(r, "model-a", Config{ModelScope: true})
	unscoped := Key(r, "model-a", Config{ModelScope: false})
	if scoped == unscoped {
		t.Error("model scope should change the key when enabled")
	}
	if Key(r, "model-b", Config{ModelScope: false}) != unscoped {
		t.Error("with model scope off, the model must not affect the key")
	}
}

func TestExpiry(t *testing.T) {
	now := time.Now()
	c := New(Config{Enabled: true, TTL: D(time.Minute)})
	c.SetNow(func() time.Time { return now })

	key := Key(simpleReq("hi"), "m", Config{})
	c.Put(key, "m", testResponse("x"), 1, 1)
	if _, ok := c.Get(key); !ok {
		t.Fatal("should hit before expiry")
	}

	now = now.Add(2 * time.Minute)
	if _, ok := c.Get(key); ok {
		t.Error("an expired entry must not be served")
	}
	if st := c.Stats(); st.Expired != 1 {
		t.Errorf("expiry should be counted, got %+v", st)
	}
}

// TestBoundIsEnforced: an unbounded response cache is a memory leak with a
// friendly name, since responses are large and the key space is caller-driven.
func TestBoundIsEnforced(t *testing.T) {
	c := New(Config{Enabled: true, MaxEntries: 3})
	for i := 0; i < 20; i++ {
		key := HashText(fmt.Sprintf("key-%d", i))
		c.Put(key, "m", testResponse(fmt.Sprintf("v%d", i)), 1, 1)
	}
	st := c.Stats()
	if st.Entries > 3 {
		t.Fatalf("bound exceeded: %d entries", st.Entries)
	}
	if st.Evictions == 0 {
		t.Error("evictions should be counted")
	}
}

// TestRecentHitsSurviveEviction: accessing an entry refreshes its position, so a
// hot entry outlives an entry of the same age that was never read.
//
// It asserts the guarantee the policy actually makes — recency is refreshed on
// access — rather than "a hot entry is immortal", which a bounded cache cannot
// promise: with a bound of 2, enough new insertions will eventually displace
// anything.
func TestRecentHitsSurviveEviction(t *testing.T) {
	c := New(Config{Enabled: true, MaxEntries: 2})
	hot := HashText("hot")
	cold := HashText("cold")

	c.Put(hot, "m", testResponse("hot"), 1, 1)
	c.Put(cold, "m", testResponse("cold"), 1, 1)
	// Touch the hot entry. It is now more recent than cold, so cold is the
	// eviction victim.
	c.Get(hot)

	c.Put(HashText("new"), "m", testResponse("new"), 1, 1)
	if _, ok := c.Get(hot); !ok {
		t.Error("the touched entry should outlive the untouched one")
	}
	if _, ok := c.Get(cold); ok {
		t.Error("the untouched entry should have been evicted first")
	}
}

func TestOversizeIsDeclined(t *testing.T) {
	c := New(Config{Enabled: true, MaxEntryBytes: 64})
	big := testResponse(strings.Repeat("x", 500))
	if c.Put(HashText("k"), "m", big, 1, 1) {
		t.Error("an oversize response should be declined rather than evicting many useful entries")
	}
	if st := c.Stats(); st.Entries != 0 {
		t.Errorf("nothing should have been stored: %+v", st)
	}
}

// TestEmptyResponseIsNotCached: caching an empty response would poison later
// requests with a wrong, empty answer.
func TestEmptyResponseIsNotCached(t *testing.T) {
	c := New(Config{Enabled: true})
	if c.Put(HashText("k"), "m", &ir.Response{}, 1, 1) {
		t.Error("an empty response must not be cached")
	}
	if c.Put(HashText("k"), "m", nil, 1, 1) {
		t.Error("a nil response must not be cached")
	}
}

// TestExactMatchOnlyByDefault: without a similarity function, near-misses must
// NOT hit. Silently answering a different question is worse than a cache miss.
func TestExactMatchOnlyByDefault(t *testing.T) {
	c := New(Config{Enabled: true})
	c.Put(HashText("what is 2+2"), "m", testResponse("4"), 1, 1)
	if _, ok := c.Get(HashText("what is 2+3")); ok {
		t.Fatal("a near-miss must not hit without an explicit similarity function")
	}
	if st := c.Stats(); st.Misses != 1 {
		t.Errorf("a near-miss is a miss: %+v", st)
	}
}

// TestSimilarityHookIsOptIn shows the extension point works for an operator who
// has real embedding infrastructure.
func TestSimilarityHookIsOptIn(t *testing.T) {
	c := New(Config{Enabled: true}).WithSimilarity(func(a, b string) bool {
		return strings.HasPrefix(a, "same") && strings.HasPrefix(b, "same")
	})
	c.Put("same-original", "m", testResponse("cached"), 7, 3)

	e, ok := c.Get("same-variant")
	if !ok {
		t.Fatal("the similarity function should have matched")
	}
	if e.Response.Choices[0].Parts[0].Text != "cached" {
		t.Errorf("wrong payload: %+v", e.Response)
	}
	if _, ok := c.Get("different"); ok {
		t.Error("a non-matching key must still miss")
	}
}

func TestResetKeepsCounters(t *testing.T) {
	c := New(Config{Enabled: true})
	key := HashText("k")
	c.Put(key, "m", testResponse("x"), 1, 1)
	c.Get(key)

	c.Reset()
	if st := c.Stats(); st.Entries != 0 {
		t.Errorf("reset should empty the cache: %+v", st)
	} else if st.Hits != 1 {
		t.Error("reset should keep the counters so an operator can still see the session's hit rate")
	}
}

// TestPurgeRemovesExpiredOnly checks Purge directly on a cache whose bound is
// large enough that Put never needs to reclaim space. (When the bound is tight,
// Put reclaims expired entries itself, so Purge finding nothing is correct rather
// than a bug — which is what an earlier version of this test got wrong.)
func TestPurgeRemovesExpiredOnly(t *testing.T) {
	now := time.Now()
	c := New(Config{Enabled: true, TTL: D(time.Minute), MaxEntries: 100})
	c.SetNow(func() time.Time { return now })

	old := HashText("old")
	c.Put(old, "m", testResponse("old"), 1, 1)
	now = now.Add(2 * time.Minute)
	fresh := HashText("fresh")
	c.Put(fresh, "m", testResponse("fresh"), 1, 1)

	if n := c.Purge(); n != 1 {
		t.Errorf("should purge exactly the expired entry, got %d", n)
	}
	if _, ok := c.Get(fresh); !ok {
		t.Error("a live entry must survive a purge")
	}
}

// TestPutReclaimsExpiredWithoutEvictingLive pins the other half of that
// behaviour: when the bound is reached, dead entries are reclaimed before any
// live one is discarded, because reclaiming dead space is free.
func TestPutReclaimsExpiredWithoutEvictingLive(t *testing.T) {
	now := time.Now()
	c := New(Config{Enabled: true, TTL: D(time.Minute), MaxEntries: 2})
	c.SetNow(func() time.Time { return now })

	c.Put(HashText("dead-1"), "m", testResponse("d"), 1, 1)
	c.Put(HashText("dead-2"), "m", testResponse("d"), 1, 1)

	// Both expire; a new insertion must reclaim rather than evict a live entry.
	now = now.Add(2 * time.Minute)
	live := HashText("live")
	c.Put(live, "m", testResponse("l"), 1, 1)

	if _, ok := c.Get(live); !ok {
		t.Fatal("the live entry must be present")
	}
	if st := c.Stats(); st.Evictions != 0 {
		t.Errorf("expired entries should be reclaimed before evicting live ones, got %d evictions", st.Evictions)
	}
}

func TestConcurrentAccess(t *testing.T) {
	c := New(Config{Enabled: true, MaxEntries: 50})
	done := make(chan struct{})
	for w := 0; w < 8; w++ {
		go func(n int) {
			defer func() { done <- struct{}{} }()
			for i := 0; i < 200; i++ {
				k := HashText(fmt.Sprintf("%d-%d", n, i%20))
				c.Put(k, "m", testResponse("v"), 1, 1)
				c.Get(k)
			}
		}(w)
	}
	for w := 0; w < 8; w++ {
		<-done
	}
	if st := c.Stats(); st.Entries > 50 {
		t.Errorf("bound must hold under concurrency: %+v", st)
	}
}

func TestDescribeKey(t *testing.T) {
	if got := DescribeKey("abc"); got != "abc" {
		t.Errorf("short keys pass through, got %q", got)
	}
	long := strings.Repeat("a", 64)
	if got := DescribeKey(long); !strings.HasSuffix(got, "...") || len(got) > 16 {
		t.Errorf("long keys should be abbreviated, got %q", got)
	}
}
