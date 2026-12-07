package metrics

import (
	"strings"
	"testing"
	"time"
)

// TestRenderIsParseableExposition verifies the output is valid Prometheus text,
// which is the only contract the monitoring integration has.
func TestRenderIsParseableExposition(t *testing.T) {
	RecordRequest("/v1/chat/completions", "gpt-4o", 200)
	RecordTokens("gpt-4o", 100, 50, 20)
	RecordLatency(150 * time.Millisecond)
	RecordFallback()
	SetCircuit("p1", 2)

	out := Render()

	// Every non-comment line must be "name{labels} value" or "name value".
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Errorf("malformed metric line: %q", line)
			continue
		}
		if _, err := parseFloat(fields[1]); err != nil {
			t.Errorf("non-numeric value in %q: %v", line, err)
		}
	}

	// Expected families must be present.
	for _, want := range []string{
		"yamb_requests_total",
		"yamb_tokens_total",
		"yamb_request_duration_seconds_bucket",
		"yamb_request_duration_seconds_count",
		"yamb_fallbacks_total",
		"yamb_circuit_state",
		"yamb_active_requests",
		"yamb_go_goroutines",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing metric %s", want)
		}
	}
}

// TestHistogramIsCumulative verifies bucket counts never decrease, which is the
// invariant Prometheus relies on.
func TestHistogramIsCumulative(t *testing.T) {
	for _, d := range []time.Duration{
		10 * time.Millisecond, 100 * time.Millisecond, 300 * time.Millisecond,
		2 * time.Second, 40 * time.Second,
	} {
		RecordLatency(d)
	}

	out := Render()
	var prev int64 = -1
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "yamb_request_duration_seconds_bucket") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		var v int64
		for _, ch := range fields[1] {
			if ch < '0' || ch > '9' {
				break
			}
			v = v*10 + int64(ch-'0')
		}
		if v < prev {
			t.Errorf("histogram bucket counts are not cumulative: %d after %d in %q", v, prev, line)
		}
		prev = v
	}
	if prev < 5 {
		t.Errorf("expected at least 5 observations in the final bucket, got %d", prev)
	}
}

// TestActiveRequestsGauge covers the in-flight counter.
func TestActiveRequestsGauge(t *testing.T) {
	IncActive()
	IncActive()
	out := Render()
	if !strings.Contains(out, "yamb_active_requests 2") {
		t.Errorf("active requests not reported:\n%s", grepLine(out, "yamb_active_requests"))
	}
	DecActive()
	DecActive()
	out = Render()
	if !strings.Contains(out, "yamb_active_requests 0") {
		t.Errorf("active requests did not return to zero")
	}
}

// TestDroppedLogsCounted covers the audit-queue overflow counter.
func TestDroppedLogsCounted(t *testing.T) {
	before := DroppedLogs()
	IncDroppedLogs()
	if DroppedLogs() != before+1 {
		t.Fatalf("dropped logs not counted: %d -> %d", before, DroppedLogs())
	}
	if !strings.Contains(Render(), "yamb_logs_dropped_total") {
		t.Error("dropped logs metric missing")
	}
}

// TestBackupRestoreCounters covers the new counters.
func TestBackupRestoreCounters(t *testing.T) {
	RecordBackup(true)
	RecordRestore(true)
	RecordRestore(false)

	out := Render()
	if !strings.Contains(out, "yamb_backups_total") {
		t.Error("backup counter missing")
	}
	if !strings.Contains(out, `yamb_restores_total{result="failure"}`) {
		t.Error("restore failure counter missing")
	}
}

// TestCircuitStateReflectsOpen covers the circuit gauge.
func TestCircuitStateReflectsOpen(t *testing.T) {
	SetCircuit("problem", 2)
	out := Render()
	if !strings.Contains(out, `yamb_circuit_state{provider="problem"} 2`) {
		t.Errorf("open circuit not reported:\n%s", grepLine(out, "yamb_circuit_state"))
	}
	SetCircuit("problem", 0)
	if !strings.Contains(Render(), `yamb_circuit_state{provider="problem"} 0`) {
		t.Error("closed circuit not reported")
	}
}

func parseFloat(s string) (float64, error) {
	var f float64
	var err error
	_, err = fmtSscan(s, &f)
	return f, err
}

func fmtSscan(s string, f *float64) (int, error) {
	// Minimal parser avoiding a strconv import in the test's hot path.
	var (
		intPart  float64
		frac     float64
		fracDiv  float64 = 1
		seenDot  bool
		consumed int
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			if seenDot {
				fracDiv *= 10
				frac += float64(c-'0') / fracDiv
			} else {
				intPart = intPart*10 + float64(c-'0')
			}
			consumed++
		case c == '.':
			seenDot = true
			consumed++
		default:
			i = len(s)
		}
	}
	*f = intPart + frac
	return consumed, nil
}

func grepLine(out, prefix string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return "(none)"
}
