package trace

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRecordAndRetrieve(t *testing.T) {
	r := New(10)
	tr := NewTracer(r, "trace-1")

	s := tr.StartRequest("chat", "gpt-4o")
	time.Sleep(time.Millisecond)
	s.End()

	got := r.Recent(10)
	if len(got) != 1 {
		t.Fatalf("expected 1 span, got %d", len(got))
	}
	if got[0].TraceID != "trace-1" || got[0].Kind != KindRequest {
		t.Errorf("unexpected span: %+v", got[0])
	}
	if got[0].Model != "gpt-4o" {
		t.Errorf("model not recorded: %+v", got[0])
	}
}

// TestFailoverChainIsVisible is the operational point of attempt spans: a
// request that failed over must show every provider it tried, in order.
func TestFailoverChainIsVisible(t *testing.T) {
	r := New(20)
	tr := NewTracer(r, "trace-failover")

	tr.StartRequest("chat", "m").End()
	a1 := tr.StartAttempt("provider-a", "m", 1)
	time.Sleep(time.Millisecond)
	a1.EndWithError(errors.New("connection refused"))
	a2 := tr.StartAttempt("provider-b", "m", 2)
	time.Sleep(time.Millisecond)
	a2.EndWithStatus(200)

	spans := r.ByTrace("trace-failover")
	if len(spans) != 3 {
		t.Fatalf("expected request + 2 attempts, got %d", len(spans))
	}
	// Oldest first, so a waterfall renders in order.
	if spans[0].Kind != KindRequest {
		t.Errorf("root span should come first, got %s", spans[0].Kind)
	}
	if spans[1].Provider != "provider-a" || spans[1].Attempt != 1 {
		t.Errorf("first attempt wrong: %+v", spans[1])
	}
	if !spans[1].Failed() {
		t.Error("an errored attempt must report Failed")
	}
	if spans[2].Provider != "provider-b" || spans[2].Attempt != 2 {
		t.Errorf("second attempt wrong: %+v", spans[2])
	}
	if spans[2].Failed() {
		t.Error("a 200 attempt must not report Failed")
	}
}

func TestConversionLossesRecorded(t *testing.T) {
	r := New(10)
	tr := NewTracer(r, "t")
	tr.StartConvert("anthropic.messages", "openai.chat").WithLosses(2).End()

	got := r.Recent(1)[0]
	if got.Kind != KindConvert || got.Losses != 2 {
		t.Errorf("conversion span wrong: %+v", got)
	}
	if got.Name != "anthropic.messages->openai.chat" {
		t.Errorf("name wrong: %q", got.Name)
	}
}

// TestRingIsBounded: tracing must never be the reason the gateway grows without
// limit.
func TestRingIsBounded(t *testing.T) {
	r := New(5)
	for i := 0; i < 50; i++ {
		r.Record(Span{Kind: KindRequest, TraceID: "t", DurationMs: int64(i)})
	}
	st := r.Stats()
	if st.Retained != 5 || st.Capacity != 5 {
		t.Fatalf("ring should stay at 5, got retained=%d capacity=%d", st.Retained, st.Capacity)
	}
	if st.Total != 50 {
		t.Errorf("total should count every span, got %d", st.Total)
	}
	// Newest must survive the wrap.
	recent := r.Recent(1)
	if len(recent) != 1 || recent[0].DurationMs != 49 {
		t.Errorf("Recent should return the newest span, got %+v", recent)
	}
}

// TestDisabledRecorderIsInert: switching tracing off must not require touching
// call sites, and a nil recorder must not panic.
func TestDisabledRecorderIsInert(t *testing.T) {
	r := New(10)
	r.SetEnabled(false)
	tr := NewTracer(r, "t")
	tr.StartRequest("chat", "m").End()
	tr.StartAttempt("p", "m", 1).EndWithStatus(500)
	if len(r.Recent(10)) != 0 {
		t.Error("a disabled recorder must record nothing")
	}

	var nilTracer *Tracer
	nilTracer.StartRequest("chat", "m").End() // must not panic
	if nilTracer.Enabled() {
		t.Error("a nil tracer is never enabled")
	}
	var nilRec *Recorder
	nilRec.Record(Span{})
	if nilRec.Enabled() || nilRec.Recent(1) != nil {
		t.Error("a nil recorder must be inert")
	}
}

func TestEndIsIdempotent(t *testing.T) {
	r := New(10)
	tr := NewTracer(r, "t")
	b := tr.StartRequest("chat", "m")
	b.End()
	b.End()
	b.EndWithStatus(500)
	if got := len(r.Recent(10)); got != 1 {
		t.Errorf("double End must record once, got %d", got)
	}
}

func TestSummarize(t *testing.T) {
	r := New(100)
	tr := NewTracer(r, "t")
	// 98 fast successes and 2 slow failures.
	for i := 0; i < 98; i++ {
		r.Record(Span{Kind: KindRequest, TraceID: "t", DurationMs: 10})
	}
	r.Record(Span{Kind: KindRequest, TraceID: "t", DurationMs: 5000, StatusCode: 500})
	r.Record(Span{Kind: KindRequest, TraceID: "t", DurationMs: 4000, Error: "boom"})
	_ = tr

	s := r.Summarize(1000)
	if s.Requests != 100 {
		t.Fatalf("requests: %d", s.Requests)
	}
	if s.Failures != 2 {
		t.Errorf("failures: %d", s.Failures)
	}
	if s.P95Ms < 10 {
		t.Errorf("p95 should be at least 10, got %d", s.P95Ms)
	}
	if s.SlowestMs != 5000 {
		t.Errorf("slowest: %d", s.SlowestMs)
	}
	if s.AvgMs <= 0 {
		t.Errorf("avg: %v", s.AvgMs)
	}
}

func TestSummarizeEmptyIsZero(t *testing.T) {
	r := New(10)
	s := r.Summarize(100)
	if s.Requests != 0 || s.P95Ms != 0 {
		t.Errorf("an empty recorder should summarize to zero, got %+v", s)
	}
}

func TestByTraceUnknownIsEmpty(t *testing.T) {
	r := New(10)
	r.Record(Span{Kind: KindRequest, TraceID: "a"})
	if got := r.ByTrace("nope"); len(got) != 0 {
		t.Errorf("unknown trace should be empty, got %d", len(got))
	}
	if got := r.ByTrace(""); got != nil {
		t.Errorf("an empty trace id should return nil, got %v", got)
	}
}

func TestConcurrentRecording(t *testing.T) {
	r := New(500)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			tr := NewTracer(r, NewTraceID())
			for j := 0; j < 50; j++ {
				tr.StartAttempt("p", "m", j+1).EndWithStatus(200)
			}
		}(i)
	}
	wg.Wait()
	if st := r.Stats(); st.Attempts == 0 || st.Retained > 500 {
		t.Errorf("unexpected stats after concurrent recording: %+v", st)
	}
}

func TestNewTraceIDIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := NewTraceID()
		if id == "" || seen[id] {
			t.Fatalf("trace id not unique: %q", id)
		}
		seen[id] = true
	}
}
