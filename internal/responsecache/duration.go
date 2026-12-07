package responsecache

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Duration is a time.Duration that reads and writes human-friendly strings.
//
// The stdlib JSON encoding of time.Duration is an integer count of nanoseconds,
// so an operator writing the obvious `"ttl": "10m"` gets a parse error and a
// gateway that refuses to start. Encoding it as "10m" is what a configuration
// file should accept, while still tolerating a bare number for programmatic
// callers.
type Duration time.Duration

// D returns a Duration from a time.Duration.
func D(d time.Duration) Duration { return Duration(d) }

// Std returns the value as a time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// UnmarshalJSON accepts "10m", 600000000000 (nanoseconds), or null.
func (d *Duration) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*d = 0
		return nil
	}
	// A JSON string is parsed by time.ParseDuration, which supports "300ms",
	// "1.5h", "2h45m" and similar.
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			*d = 0
			return nil
		}
		v, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w (use forms like \"30s\", \"10m\", \"1h30m\")", s, err)
		}
		*d = Duration(v)
		return nil
	}
	// A bare number is nanoseconds, which is what encoding/json produces for a
	// time.Duration and therefore what a round-tripped config contains.
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return fmt.Errorf("duration must be a string like \"10m\" or an integer of nanoseconds")
	}
	*d = Duration(n)
	return nil
}

// MarshalJSON writes the human-readable form.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// String implements fmt.Stringer.
func (d Duration) String() string { return time.Duration(d).String() }
