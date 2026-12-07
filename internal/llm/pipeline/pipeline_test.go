package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/codec/anthropic"
	"github.com/yambrouter/yambrouter/internal/llm/codec/gemini"
	"github.com/yambrouter/yambrouter/internal/llm/codec/openaichat"
	"github.com/yambrouter/yambrouter/internal/llm/codec/responses"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func testRegistry() *codec.Registry {
	return codec.NewRegistry(anthropic.New(), openaichat.New(), gemini.New(), responses.New())
}

func capsFor(reg *codec.Registry) func(ir.APIFormat) (ir.Capability, bool) {
	return func(f ir.APIFormat) (ir.Capability, bool) {
		c, ok := reg.For(f)
		if !ok {
			return ir.Capability{}, false
		}
		return c.Capability(), true
	}
}

// ---- format selection ----

// TestSelectPrefersSameFormat verifies the fast path is preferred, because a
// same-protocol match enables verbatim forwarding.
func TestSelectPrefersSameFormat(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}}}

	choice, err := SelectFormat(SelectionInput{
		InFormat:     ir.FormatAnthropicMessages,
		Request:      req,
		RequestType:  ir.RequestChat,
		Endpoints:    []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat), ir.EndpointFor(ir.FormatAnthropicMessages)},
		Capabilities: capsFor(reg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if choice.Format != ir.FormatAnthropicMessages {
		t.Fatalf("expected the same-format endpoint to win, got %s", choice.Format)
	}
	if !choice.Passthrough {
		t.Error("same-format selection should enable passthrough")
	}
}

// TestSelectFallsBackWhenFormatMissing verifies mixed-protocol selection.
func TestSelectFallsBackWhenFormatMissing(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}}}

	choice, err := SelectFormat(SelectionInput{
		InFormat:     ir.FormatAnthropicMessages,
		Request:      req,
		RequestType:  ir.RequestChat,
		Endpoints:    []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
		Capabilities: capsFor(reg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if choice.Format != ir.FormatOpenAIChat {
		t.Fatalf("expected openai.chat, got %s", choice.Format)
	}
	if choice.Passthrough {
		t.Error("a cross-protocol selection must not claim passthrough")
	}
}

// TestSelectMinimizesLosses is the differentiating behavior: when a provider
// offers several protocols and none matches the client, the one that can
// express more of this request should win, not a static preference.
func TestSelectMinimizesLosses(t *testing.T) {
	reg := testRegistry()

	topK := 40
	// A request with top_k and a cache breakpoint: Anthropic can express both,
	// so it must beat OpenAI even though OpenAI is listed first.
	req := &ir.Request{
		Model: "m",
		Messages: []ir.Message{{
			Role: ir.RoleUser,
			Parts: []ir.Part{{
				Kind:         ir.PartText,
				Text:         "hi",
				CacheControl: &ir.CacheHint{Type: "ephemeral"},
			}},
		}},
	}
	req.Generation.TopK = &topK

	choice, err := SelectFormat(SelectionInput{
		InFormat:    ir.FormatGeminiContents, // neither endpoint matches
		Request:     req,
		RequestType: ir.RequestChat,
		Endpoints: []ir.Endpoint{
			ir.EndpointFor(ir.FormatOpenAIChat),
			ir.EndpointFor(ir.FormatAnthropicMessages),
		},
		Capabilities: capsFor(reg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if choice.Format != ir.FormatAnthropicMessages {
		t.Fatalf("loss-minimizing selection should pick anthropic, got %s (%s)", choice.Format, choice.Reason)
	}
	t.Logf("reason: %s", choice.Reason)
}

// TestSelectHonorsPreference checks the configured override order.
func TestSelectHonorsPreference(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{Model: "m", Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}}}

	choice, err := SelectFormat(SelectionInput{
		InFormat:    ir.FormatGeminiContents,
		Request:     req,
		RequestType: ir.RequestChat,
		Endpoints: []ir.Endpoint{
			ir.EndpointFor(ir.FormatOpenAIChat),
			ir.EndpointFor(ir.FormatAnthropicMessages),
		},
		Preferred:    []ir.APIFormat{ir.FormatOpenAIChat},
		Capabilities: capsFor(reg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if choice.Format != ir.FormatOpenAIChat {
		t.Fatalf("preference not honored, got %s", choice.Format)
	}
}

// TestSelectNoCapableFormat errors when nothing can serve the request.
func TestSelectNoCapableFormat(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{Model: "m"}
	_, err := SelectFormat(SelectionInput{
		InFormat:     ir.FormatOpenAIChat,
		Request:      req,
		RequestType:  ir.RequestEmbedding,
		Endpoints:    []ir.Endpoint{ir.EndpointFor(ir.FormatAnthropicMessages)},
		Capabilities: capsFor(reg),
	})
	if err == nil {
		t.Fatal("expected an error when no endpoint can serve the request type")
	}
}

// TestPassthroughOnlyForSameFormat guards the fast path.
func TestPassthroughOnlyForSameFormat(t *testing.T) {
	req := &ir.Request{Model: "m"}
	if !CanPassthrough(ir.FormatOpenAIChat, ir.FormatOpenAIChat, req) {
		t.Error("same format should allow passthrough")
	}
	if CanPassthrough(ir.FormatOpenAIChat, ir.FormatAnthropicMessages, req) {
		t.Error("different formats must not allow passthrough")
	}
	if CanPassthrough(ir.FormatOpenAIChat, ir.FormatOpenAIChat, nil) {
		t.Error("a nil request must not allow passthrough")
	}
}

// ---- retry policy ----

// TestRetryClassifiesQuota verifies depleted-credit errors ask the caller to
// mark the provider rather than repeatedly retrying a dead channel.
func TestRetryClassifiesQuota(t *testing.T) {
	p := DefaultRetryPolicy()
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrQuota}, "", 0, 5)
	if !d.Retry {
		t.Error("a quota error should fail over")
	}
	if !d.MarkDepleted {
		t.Error("a quota error should mark the provider depleted")
	}
}

// TestRetryStopsOnNonRetryable verifies a genuine bad request does not fan out.
func TestRetryStopsOnNonRetryable(t *testing.T) {
	p := DefaultRetryPolicy()
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrInvalidRequest}, "", 0, 5)
	if d.Retry {
		t.Error("an invalid request must not be retried")
	}
}

// TestRetryRespectsAttemptBudget bounds the fan-out.
func TestRetryRespectsAttemptBudget(t *testing.T) {
	p := DefaultRetryPolicy()
	p.MaxAttempts = 2
	if d := p.Evaluate(2, &ir.Error{Type: ir.ErrServer}, "", 0, 5); d.Retry {
		t.Error("attempt budget should stop retries")
	}
	if d := p.Evaluate(1, &ir.Error{Type: ir.ErrServer}, "", 0, 5); !d.Retry {
		t.Error("retry should be allowed within budget")
	}
}

// TestRetryRespectsTotalTimeout bounds wall-clock time.
func TestRetryRespectsTotalTimeout(t *testing.T) {
	p := DefaultRetryPolicy()
	p.TotalTimeout = 5 * time.Second
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrServer}, "", 10*time.Second, 5)
	if d.Retry {
		t.Error("total timeout should stop retries")
	}
}

// TestBackoffGrowsAndCaps verifies exponential backoff.
func TestBackoffGrowsAndCaps(t *testing.T) {
	p := RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 400 * time.Millisecond}
	d1 := p.Evaluate(1, &ir.Error{Type: ir.ErrServer}, "", 0, 5)
	d2 := p.Evaluate(2, &ir.Error{Type: ir.ErrServer}, "", 0, 5)
	d3 := p.Evaluate(4, &ir.Error{Type: ir.ErrServer}, "", 0, 5)
	if d1.Delay != 100*time.Millisecond {
		t.Errorf("first delay: %v", d1.Delay)
	}
	if d2.Delay != 200*time.Millisecond {
		t.Errorf("second delay: %v", d2.Delay)
	}
	if d3.Delay != 400*time.Millisecond {
		t.Errorf("delay should cap at MaxDelay, got %v", d3.Delay)
	}
}

// TestRetryAfterSecondsForm covers the delta-seconds hint.
func TestRetryAfterSecondsForm(t *testing.T) {
	p := RetryPolicy{MaxDelay: time.Minute, RespectRetryAfter: true}
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrRateLimit}, "3", 0, 5)
	if d.Delay != 3*time.Second {
		t.Fatalf("delay: %v", d.Delay)
	}
}

// TestRetryAfterHTTPDateForm is the regression for the previously ignored date
// form.
func TestRetryAfterHTTPDateForm(t *testing.T) {
	future := time.Now().Add(7 * time.Second).UTC().Format(http.TimeFormat)
	p := RetryPolicy{MaxDelay: time.Minute, RespectRetryAfter: true}
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrRateLimit}, future, 0, 5)
	if d.Delay < 5*time.Second || d.Delay > 8*time.Second {
		t.Fatalf("HTTP-date Retry-After not honored, delay=%v", d.Delay)
	}
}

// TestRetryAfterBeyondCapTriesAnotherCandidate avoids blocking on a long hint.
func TestRetryAfterBeyondCapTriesAnotherCandidate(t *testing.T) {
	p := RetryPolicy{MaxRetryAfter: 5 * time.Second, RespectRetryAfter: true}
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrRateLimit}, "600", 0, 3)
	if !d.Retry {
		t.Fatal("should still try another candidate")
	}
	if d.Delay != 0 {
		t.Fatalf("a hint beyond the cap must not delay the request, got %v", d.Delay)
	}
}

// TestRetryAfterPastDateRetriesImmediately covers a stale HTTP-date.
func TestRetryAfterPastDateRetriesImmediately(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	p := RetryPolicy{MaxDelay: time.Minute, RespectRetryAfter: true}
	d := p.Evaluate(1, &ir.Error{Type: ir.ErrRateLimit}, past, 0, 5)
	if !d.Retry || d.Delay != 0 {
		t.Fatalf("a past date means retry now, got retry=%v delay=%v", d.Retry, d.Delay)
	}
}

// TestParseRetryAfterMalformed ignores junk.
func TestParseRetryAfterMalformed(t *testing.T) {
	if _, ok := parseRetryAfter("soon", time.Now()); ok {
		t.Error("malformed hint should be ignored")
	}
	if _, ok := parseRetryAfter("", time.Now()); ok {
		t.Error("empty hint should be ignored")
	}
	if _, ok := parseRetryAfter("-5", time.Now()); ok {
		t.Error("negative hint should be ignored")
	}
}

// ---- usage tap ----

// TestUsageTapMergesSplitReports covers protocols that report usage in two
// places, which is why accounting needs merging rather than assignment.
func TestUsageTapMergesSplitReports(t *testing.T) {
	// Usage arrives in two separate frames: input tokens with the start of the
	// stream and output tokens at the end. Accounting must merge, not assign.
	stop := ir.StopEndTurn
	seq := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "m"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 10, CacheReadTokens: 4}},
		{Kind: ir.FramePartStart, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, Text: "hi"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{OutputTokens: 5}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}

	tap := NewUsageTap(&sliceStream{frames: seq})
	for {
		if _, err := tap.Next(); err != nil {
			break
		}
	}
	u := tap.Usage()
	if u.InputTokens != 10 {
		t.Errorf("input tokens lost: %+v", u)
	}
	if u.OutputTokens != 5 {
		t.Errorf("output tokens lost: %+v", u)
	}
	if u.CacheReadTokens != 4 {
		t.Errorf("cached tokens lost: %+v", u)
	}
	if !tap.SawFinish() {
		t.Error("finish frame not observed")
	}
	if tap.Empty() {
		t.Error("stream carried content")
	}
}

// TestUsageTapDetectsEmptyStream flags a well-formed but empty response so the
// caller can retry it instead of returning an empty answer.
func TestUsageTapDetectsEmptyStream(t *testing.T) {
	stop := ir.StopEndTurn
	seq := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "m"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 3}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}
	tap := NewUsageTap(&sliceStream{frames: seq})
	for {
		if _, err := tap.Next(); err != nil {
			break
		}
	}
	if !tap.Empty() {
		t.Error("a stream with no content must be reported as empty")
	}
}

// TestUsageTapDetectsStreamError surfaces an in-band error frame.
func TestUsageTapDetectsStreamError(t *testing.T) {
	seq := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "m"},
		{Kind: ir.FrameError, Error: &ir.Error{Type: ir.ErrServer, Message: "boom"}},
	}
	tap := NewUsageTap(&sliceStream{frames: seq})
	for {
		if _, err := tap.Next(); err != nil {
			break
		}
	}
	if tap.Err() == nil {
		t.Fatal("an error frame must be observable")
	}
	if tap.Err().Message != "boom" {
		t.Fatalf("error message: %q", tap.Err().Message)
	}
}

// TestUsageTapMissingFinishDetectsTruncation distinguishes a complete stream
// from one that simply stopped.
func TestUsageTapMissingFinishDetectsTruncation(t *testing.T) {
	seq := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "m"},
		{Kind: ir.FramePartStart, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, Text: "partial"},
	}
	tap := NewUsageTap(&sliceStream{frames: seq})
	for {
		if _, err := tap.Next(); err != nil {
			break
		}
	}
	if tap.SawFinish() {
		t.Error("no finish frame was sent")
	}
}

// TestAccumulateReducesStream checks the aggregation helper.
func TestAccumulateReducesStream(t *testing.T) {
	stop := ir.StopEndTurn
	seq := []ir.StreamFrame{
		{Kind: ir.FrameStart, ID: "m", Model: "x"},
		{Kind: ir.FramePartStart, PartIndex: 0, PartKind: ir.PartText},
		{Kind: ir.FramePartDelta, PartIndex: 0, Text: "hello"},
		{Kind: ir.FrameUsage, Usage: &ir.Usage{InputTokens: 2, OutputTokens: 1}},
		{Kind: ir.FrameFinish, Finish: &stop},
	}
	resp, tap, err := Accumulate(&sliceStream{frames: seq})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Parts[0].Text != "hello" {
		t.Fatalf("content: %+v", resp.Choices)
	}
	if tap.Usage().InputTokens != 2 {
		t.Fatalf("usage: %+v", tap.Usage())
	}
}

// ---- pipeline dispatch ----

// fakeTransport records requests and replays scripted responses.
type fakeTransport struct {
	calls     []fakeCall
	responder func(call fakeCall) (*http.Response, error)
}

type fakeCall struct {
	Provider Provider
	Format   ir.APIFormat
	Path     string
	Body     []byte
	Headers  http.Header
}

func (f *fakeTransport) Do(_ context.Context, p Provider, format ir.APIFormat, path string, body []byte, headers http.Header) (*http.Response, error) {
	call := fakeCall{Provider: p, Format: format, Path: path, Body: body, Headers: headers}
	f.calls = append(f.calls, call)
	if f.responder != nil {
		return f.responder(call)
	}
	return jsonResponse(200, `{"ok":true}`), nil
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func sseResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// TestDispatchMixedProtocol is the end-to-end proof of the mixed path: an
// Anthropic client request reaches an OpenAI upstream.
func TestDispatchMixedProtocol(t *testing.T) {
	reg := testRegistry()

	req := &ir.Request{
		Model:  "gpt-4o",
		System: []ir.Part{{Kind: ir.PartText, Text: "be brief"}},
		Messages: []ir.Message{{
			Role:  ir.RoleUser,
			Parts: []ir.Part{{Kind: ir.PartText, Text: "hello"}},
		}},
	}

	ft := &fakeTransport{responder: func(call fakeCall) (*http.Response, error) {
		// The upstream speaks OpenAI, so the body must be OpenAI-shaped.
		var m map[string]any
		if err := json.Unmarshal(call.Body, &m); err != nil {
			t.Errorf("body is not JSON: %v", err)
		}
		if _, ok := m["messages"]; !ok {
			t.Errorf("openai body must have messages: %s", call.Body)
		}
		if _, ok := m["system"]; ok {
			t.Errorf("openai body must not have an anthropic system field: %s", call.Body)
		}
		return jsonResponse(200, `{"id":"c1","object":"chat.completion","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`), nil
	}}

	p, err := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID:        "p1",
				Name:      "openai-upstream",
				BaseURL:   "https://api.openai.com",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat:    ir.FormatAnthropicMessages,
		RequestType: ir.RequestChat,
		IR:          req,
		Envelope:    ir.NewEnvelope(ir.FormatAnthropicMessages, req),
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if resp.Format != ir.FormatOpenAIChat {
		t.Fatalf("format: %s", resp.Format)
	}
	if resp.Passthrough {
		t.Error("cross-protocol dispatch must not use passthrough")
	}
	if resp.Usage.InputTokens != 5 || resp.Usage.OutputTokens != 2 {
		t.Errorf("usage: %+v", resp.Usage)
	}
	if len(ft.calls) != 1 || ft.calls[0].Path != "/v1/chat/completions" {
		t.Errorf("path: %+v", ft.calls)
	}
}

// TestDispatchPassthroughFastPath verifies the identical-protocol shortcut
// forwards the original body untouched.
func TestDispatchPassthroughFastPath(t *testing.T) {
	reg := testRegistry()
	originalBody := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true}}`)

	req := &ir.Request{Model: "gpt-4o"}
	ft := &fakeTransport{responder: func(call fakeCall) (*http.Response, error) {
		if string(call.Body) != string(originalBody) {
			t.Errorf("passthrough must forward the body verbatim\nwant: %s\ngot:  %s", originalBody, call.Body)
		}
		return jsonResponse(200, `{"id":"c1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p1", Name: "openai", BaseURL: "https://api.openai.com",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
			}}, nil
		},
	})

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat:    ir.FormatOpenAIChat,
		RequestType: ir.RequestChat,
		IR:          req,
		Body:        originalBody,
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if !resp.Passthrough {
		t.Error("identical protocol should use passthrough")
	}
}

// TestDispatchFailsOverOnRetryableError verifies cross-protocol failover.
func TestDispatchFailsOverOnRetryableError(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}

	calls := 0
	ft := &fakeTransport{responder: func(call fakeCall) (*http.Response, error) {
		calls++
		if call.Provider.ID == "bad" {
			return jsonResponse(429, `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota"}}`), nil
		}
		return jsonResponse(200, `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{
				{ID: "bad", Name: "depleted", BaseURL: "https://a", Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)}},
				{ID: "good", Name: "healthy", BaseURL: "https://b", Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)}},
			}, nil
		},
	})

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatOpenAIChat, RequestType: ir.RequestChat, IR: req,
	})
	if err != nil {
		t.Fatalf("dispatch should have failed over: %v", err)
	}
	if resp.Provider.ID != "good" {
		t.Fatalf("should have failed over to the healthy provider, got %s", resp.Provider.ID)
	}
	if resp.Attempts != 2 {
		t.Errorf("attempts: %d", resp.Attempts)
	}
	if len(resp.Chain) < 2 {
		t.Errorf("chain should record both attempts: %+v", resp.Chain)
	}
}

// TestDispatchSkipsDepletedProvider avoids touching providers known to be out
// of credit.
func TestDispatchSkipsDepletedProvider(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}
	ft := &fakeTransport{}
	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{
				{ID: "depleted", Name: "out-of-credit", Depleted: true, Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)}},
				{ID: "ok", Name: "healthy", BaseURL: "https://b", Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)}},
			}, nil
		},
	})

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatOpenAIChat, RequestType: ir.RequestChat, IR: req,
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	for _, c := range ft.calls {
		if c.Provider.ID == "depleted" {
			t.Fatal("a depleted provider must not be called")
		}
	}
	if resp.Provider.ID != "ok" {
		t.Fatalf("provider: %s", resp.Provider.ID)
	}
}

// TestDispatchStopsAfterAttemptBudget bounds fan-out so one request cannot
// touch every configured provider.
func TestDispatchStopsAfterAttemptBudget(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}
	ft := &fakeTransport{responder: func(fakeCall) (*http.Response, error) {
		return jsonResponse(500, `{"error":{"message":"server broke"}}`), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     RetryPolicy{MaxAttempts: 2, BaseDelay: 0},
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			var ps []Provider
			for _, id := range []string{"a", "b", "c", "d", "e"} {
				ps = append(ps, Provider{
					ID: id, Name: id, BaseURL: "https://" + id,
					Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
				})
			}
			return ps, nil
		},
	})

	if _, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatOpenAIChat, RequestType: ir.RequestChat, IR: req,
	}); err == nil {
		t.Fatal("expected dispatch to fail")
	}
	if len(ft.calls) > 2 {
		t.Fatalf("attempt budget must bound the fan-out, made %d calls", len(ft.calls))
	}
}

// TestDispatchStreamingTap covers the streaming path and the usage tap.
func TestDispatchStreamingTap(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "m",
		Stream:   true,
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}

	stream := strings.Join([]string{
		`data: {"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}`,
		``,
		`data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		``,
		`data: {"id":"c","choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	ft := &fakeTransport{responder: func(fakeCall) (*http.Response, error) {
		return sseResponse(stream), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p", Name: "p", BaseURL: "https://p",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
			}}, nil
		},
	})

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatOpenAIChat, RequestType: ir.RequestChat, IR: req,
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if resp.Stream == nil {
		t.Fatal("expected a stream")
	}

	// Consume the stream through the tap, as the handler would.
	for {
		if _, err := resp.Stream.Next(); err != nil {
			break
		}
	}
	u := resp.StreamTap.Usage()
	if u.InputTokens != 9 {
		t.Errorf("streaming input tokens lost: %+v", u)
	}
	if u.OutputTokens != 4 {
		t.Errorf("streaming output tokens lost: %+v", u)
	}
	if !resp.StreamTap.SawFinish() {
		t.Error("finish frame not observed")
	}
}

// TestDispatchStripsEncodingAndCredentialHeaders guards the gzip and
// credential regressions: forwarding Accept-Encoding breaks conversion, and
// forwarding the client's credentials leaks them upstream.
func TestDispatchStripsEncodingAndCredentialHeaders(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "m",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}

	ft := &fakeTransport{}
	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p", Name: "p", BaseURL: "https://p",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
			}}, nil
		},
	})

	clientHeaders := http.Header{}
	clientHeaders.Set("Accept-Encoding", "gzip, deflate")
	clientHeaders.Set("Authorization", "Bearer client-secret")
	clientHeaders.Set("X-Api-Key", "client-key")
	clientHeaders.Set("X-Request-ID", "req-123")
	clientHeaders.Set("User-Agent", "test-client")

	if _, err := p.Dispatch(context.Background(), &Request{
		InFormat:    ir.FormatOpenAIChat,
		RequestType: ir.RequestChat,
		IR:          req,
		Headers:     clientHeaders,
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}

	if len(ft.calls) == 0 {
		t.Fatal("no upstream call recorded")
	}
	h := ft.calls[0].Headers
	if h.Get("Accept-Encoding") != "" {
		t.Error("Accept-Encoding must not be forwarded: the response would arrive compressed and break conversion")
	}
	if h.Get("Authorization") != "" {
		t.Error("the client's Authorization header must not be forwarded upstream")
	}
	if h.Get("X-Api-Key") != "" {
		t.Error("the client's API key must not be forwarded upstream")
	}
	// Non-encoding, non-credential headers should still pass through.
	if h.Get("X-Request-ID") != "req-123" {
		t.Errorf("trace headers should be forwarded, got %q", h.Get("X-Request-ID"))
	}
	if h.Get("User-Agent") != "test-client" {
		t.Errorf("User-Agent should be forwarded, got %q", h.Get("User-Agent"))
	}
}

// TestDispatchAnthropicHeadersApplied verifies protocol-level headers reach the
// upstream, which is how anthropic-beta features are honored.
func TestDispatchAnthropicHeadersApplied(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:        "claude-3-7",
		BetaFeatures: []string{"context-1m-2025-08-07"},
		Messages:     []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}

	ft := &fakeTransport{responder: func(fakeCall) (*http.Response, error) {
		return jsonResponse(200, `{"id":"m","type":"message","role":"assistant","model":"claude-3-7","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p", Name: "anthropic", BaseURL: "https://api.anthropic.com",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatAnthropicMessages)},
			}}, nil
		},
	})

	if _, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatAnthropicMessages, RequestType: ir.RequestChat, IR: req,
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	h := ft.calls[0].Headers
	if h.Get("anthropic-version") == "" {
		t.Error("anthropic-version header missing")
	}
	if h.Get("anthropic-beta") != "context-1m-2025-08-07" {
		t.Errorf("anthropic-beta not forwarded: %q", h.Get("anthropic-beta"))
	}
}

// TestDispatchGeminiPath verifies the path builder is used, since Gemini
// encodes the model in the URL.
func TestDispatchGeminiPath(t *testing.T) {
	reg := testRegistry()
	req := &ir.Request{
		Model:    "gemini-2.5-pro",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}

	ft := &fakeTransport{responder: func(fakeCall) (*http.Response, error) {
		return jsonResponse(200, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`), nil
	}}

	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p", Name: "gemini", BaseURL: "https://generativelanguage.googleapis.com",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatGeminiContents)},
			}}, nil
		},
	})

	if _, err := p.Dispatch(context.Background(), &Request{
		InFormat: ir.FormatOpenAIChat, RequestType: ir.RequestChat, IR: req,
	}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if ft.calls[0].Path != "/models/gemini-2.5-pro:generateContent" {
		t.Errorf("gemini path: %q", ft.calls[0].Path)
	}
}

// TestDispatchCollectsLosses verifies conversion costs are recorded for the
// decision log.
func TestDispatchCollectsLosses(t *testing.T) {
	reg := testRegistry()
	topK := 40
	seed := int64(7)
	req := &ir.Request{
		Model:    "gpt-4o",
		Messages: []ir.Message{{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}}}},
	}
	req.Generation.TopK = &topK
	req.Generation.Seed = &seed

	ft := &fakeTransport{responder: func(fakeCall) (*http.Response, error) {
		return jsonResponse(200, `{"id":"c","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`), nil
	}}

	env := ir.NewEnvelope(ir.FormatAnthropicMessages, req)
	p, _ := New(Config{
		Codecs:    reg,
		Transport: ft,
		Retry:     DefaultRetryPolicy(),
		Resolve: func(context.Context, *Request) ([]Provider, error) {
			return []Provider{{
				ID: "p", Name: "openai", BaseURL: "https://p",
				Endpoints: []ir.Endpoint{ir.EndpointFor(ir.FormatOpenAIChat)},
			}}, nil
		},
	})

	resp, err := p.Dispatch(context.Background(), &Request{
		InFormat:    ir.FormatAnthropicMessages,
		RequestType: ir.RequestChat,
		IR:          req,
		Envelope:    env,
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if resp.Losses == nil || resp.Losses.Empty() {
		t.Fatal("conversion losses must be recorded")
	}
	if !resp.Losses.Has(ir.LossDropped, "generation.top_k") {
		t.Errorf("top_k loss not recorded: %s", resp.Losses.Summary())
	}
	if env.Losses == nil || env.Losses.Empty() {
		t.Error("losses should also accumulate in the envelope for the decision log")
	}
	t.Logf("losses: %s", resp.Losses.Summary())
}

// TestNewValidatesConfig catches wiring mistakes early.
func TestNewValidatesConfig(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("missing registry should be an error")
	}
	if _, err := New(Config{Codecs: testRegistry()}); err == nil {
		t.Error("missing resolve should be an error")
	}
	if _, err := New(Config{Codecs: testRegistry(), Resolve: func(context.Context, *Request) ([]Provider, error) { return nil, nil }}); err == nil {
		t.Error("missing transport should be an error")
	}
}

// sliceStream replays a fixed frame slice as a FrameStream.
type sliceStream struct {
	frames []ir.StreamFrame
	i      int
}

func (s *sliceStream) Next() (ir.StreamFrame, error) {
	if s.i >= len(s.frames) {
		return ir.StreamFrame{}, io.EOF
	}
	f := s.frames[s.i]
	s.i++
	return f, nil
}

func (s *sliceStream) Close() error { return nil }
