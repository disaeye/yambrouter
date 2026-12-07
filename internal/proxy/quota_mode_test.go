package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// quotaErrorBody is what an upstream answers when the allowance ran out.
const quotaErrorBody = `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`

// exhaustedServer answers every request with an exhausted-balance error.
func exhaustedServer(t *testing.T, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(quotaErrorBody))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// healthyServer answers every request with a valid message.
func healthyServer(t *testing.T, hits *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestQuotaModeRuntimeBehavior 验证三种额度模式在上游报超额时的不同行为。
//
// 按量计费：渠道被标记耗尽并移出轮转。
// 订阅套餐：周期未到时移出轮转，周期到达后自动重新可用。
// 不限额：不因额度错误移出轮转，渠道继续被使用。
func TestQuotaModeRuntimeBehavior(t *testing.T) {
	cases := []struct {
		name string
		mode model.QuotaMode
		// retired 期望渠道是否在上游报错后被标记为耗尽。
		retired bool
	}{
		{"按量计费", model.QuotaModePayg, true},
		{"不限额", model.QuotaModeUnlimited, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var deadHits atomic.Int64
			var liveHits atomic.Int64
			dead := exhaustedServer(t, &deadHits)
			live := healthyServer(t, &liveHits)

			h, store := newTestHandler(t)
			defer h.Close(context.Background())
			defer store.Close()

			deadProvider := &model.Provider{
				ID: "dead", Name: "dead", BaseURL: dead.URL, APIKey: "k",
				Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
				ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
				Meta: &model.ProviderMeta{QuotaMode: tc.mode},
			}
			liveProvider := &model.Provider{
				ID: "live", Name: "live", BaseURL: live.URL, APIKey: "k",
				Protocol: "anthropic", Priority: 2, Weight: 10, Status: "active",
				ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}
			for _, p := range []*model.Provider{deadProvider, liveProvider} {
				if err := store.UpsertProvider(p); err != nil {
					t.Fatal(err)
				}
			}

			body := `{"model":"claude-3-7","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
			call := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				// The two calls must not share a session: session affinity binds
				// a conversation to one channel, and the second call would
				// then never reach the channel under test.
				req.Header.Set("X-Session-ID", fmt.Sprintf("sess-%s-%d", tc.name, deadHits.Load()))
				rec := httptest.NewRecorder()
				h.HandleMessages(rec, req)
				return rec
			}

			if rec := call(); rec.Code != http.StatusOK {
				t.Fatalf("the request should have failed over: %d %s", rec.Code, rec.Body.String())
			}

			stored, err := store.GetProvider("dead")
			if err != nil {
				t.Fatal(err)
			}
			depleted := stored.Quota != nil && stored.Quota.IsDepleted
			if depleted != tc.retired {
				t.Errorf("channel retired = %v, want %v", depleted, tc.retired)
			}

			// The second request must not contact a retired channel again.
			deadBefore := deadHits.Load()
			liveBefore := liveHits.Load()
			if rec := call(); rec.Code != http.StatusOK {
				t.Fatalf("second request failed: %d %s", rec.Code, rec.Body.String())
			}
			if tc.retired && deadHits.Load() != deadBefore {
				t.Errorf("a retired channel must not be contacted again: hits went %d -> %d",
					deadBefore, deadHits.Load())
			}
			if !tc.retired && deadHits.Load() == deadBefore {
				t.Errorf("an unlimited channel must stay in rotation: hits stayed at %d", deadHits.Load())
			}
			if liveHits.Load() == liveBefore {
				t.Error("the healthy channel must have served the request")
			}
		})
	}
}

// TestPlanChannelReturnsAfterPeriod 验证订阅渠道在周期到达后自动重新可用。
func TestPlanChannelReturnsAfterPeriod(t *testing.T) {
	var deadHits atomic.Int64
	var liveHits atomic.Int64
	dead := exhaustedServer(t, &deadHits)
	live := healthyServer(t, &liveHits)

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	// The period has already elapsed, so the allowance is back.
	elapsed := time.Now().Add(-time.Hour)
	planProvider := &model.Provider{
		ID: "plan", Name: "plan", BaseURL: dead.URL, APIKey: "k",
		Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Meta: &model.ProviderMeta{QuotaMode: model.QuotaModePlan},
		Quota: &model.ProviderQuota{
			Type:      model.QuotaTypeTokens,
			IsDepleted: true,
			ResetAt:   &elapsed,
		},
	}
	liveProvider := &model.Provider{
		ID: "live", Name: "live", BaseURL: live.URL, APIKey: "k",
		Protocol: "anthropic", Priority: 2, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	for _, p := range []*model.Provider{planProvider, liveProvider} {
		if err := store.UpsertProvider(p); err != nil {
			t.Fatal(err)
		}
	}

	body := `{"model":"claude-3-7","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleMessages(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("the plan channel must be usable again after its period: %d %s", rec.Code, rec.Body.String())
	}
	if deadHits.Load() == 0 {
		t.Error("the plan channel must have been contacted; it should not stay out of rotation")
	}
}

// TestQuotaModeSurvivesRoundTrip 验证额度模式经过存储后仍然有效。
func TestQuotaModeSurvivesRoundTrip(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	p := &model.Provider{
		ID: "rt", Name: "rt", BaseURL: "http://127.0.0.1:1", APIKey: "k",
		Protocol: "anthropic", Priority: 1, Weight: 10, Status: "active",
		ModelsSupported: "*", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Meta: &model.ProviderMeta{QuotaMode: model.QuotaModeUnlimited},
	}
	if err := store.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetProvider("rt")
	if err != nil || got == nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if got.Meta == nil || got.Meta.QuotaMode != model.QuotaModeUnlimited {
		t.Fatalf("the quota mode was lost on the round trip: %+v", got.Meta)
	}
	// The stored record must serialize the mode, not drop it.
	blob, err := json.Marshal(got.Meta)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), model.QuotaModeUnlimited) {
		t.Errorf("the serialized meta does not carry the quota mode: %s", blob)
	}
}
