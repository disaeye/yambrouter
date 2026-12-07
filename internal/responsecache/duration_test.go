package responsecache

import (
	"encoding/json"
	"testing"
	"time"
)

// TestDurationAcceptsHumanStrings is a usability guard: the stdlib encoding of
// time.Duration is nanoseconds, so an operator writing the obvious "10m" would
// otherwise get a parse error and a gateway that refuses to start.
func TestDurationAcceptsHumanStrings(t *testing.T) {
	cases := map[string]time.Duration{
		`"10m"`:     10 * time.Minute,
		`"30s"`:     30 * time.Second,
		`"1h30m"`:   90 * time.Minute,
		`"300ms"`:   300 * time.Millisecond,
		`"0s"`:      0,
		`null`:      0,
		`600000000`: 600 * time.Millisecond, // bare nanoseconds still work
	}
	for in, want := range cases {
		var d Duration
		if err := json.Unmarshal([]byte(in), &d); err != nil {
			t.Errorf("unmarshal %s: %v", in, err)
			continue
		}
		if d.Std() != want {
			t.Errorf("%s: got %v want %v", in, d.Std(), want)
		}
	}
}

func TestDurationRejectsGarbage(t *testing.T) {
	for _, in := range []string{`"ten minutes"`, `"10 minutes"`, `{}`, `"abc"`} {
		var d Duration
		if err := json.Unmarshal([]byte(in), &d); err == nil {
			t.Errorf("%s should be rejected with a helpful message", in)
		}
	}
}

func TestDurationMarshalsHumanReadable(t *testing.T) {
	d := D(10 * time.Minute)
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `"10m0s"` && string(b) != `"10m"` {
		t.Errorf("a duration should round-trip readably, got %s", b)
	}
	// And round-trip.
	var back Duration
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Std() != 10*time.Minute {
		t.Errorf("round trip changed the value: %v", back.Std())
	}
}

// TestConfigParsesRealisticJSON is the end-to-end check: the config an operator
// would actually write must load.
func TestConfigParsesRealisticJSON(t *testing.T) {
	raw := `{"enabled": true, "ttl": "15m", "max_entries": 200, "model_scope": true}`
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("a realistic config must parse: %v", err)
	}
	if !cfg.Enabled || cfg.TTL.Std() != 15*time.Minute || cfg.MaxEntries != 200 || !cfg.ModelScope {
		t.Errorf("config parsed incorrectly: %+v", cfg)
	}
	// And it works when used.
	c := New(cfg)
	if !c.Enabled() {
		t.Error("the parsed config should enable the cache")
	}
}
