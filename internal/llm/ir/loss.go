package ir

import (
	"fmt"
	"strings"
)

// LossKind identifies how a field's fidelity was affected.
type LossKind string

const (
	// LossDropped means the target cannot express the field at all and it was
	// discarded.
	LossDropped LossKind = "dropped"
	// LossDowngraded means the target expresses the field approximately (e.g.
	// part-level cache_control became request-level prompt_cache_key).
	LossDowngraded LossKind = "downgraded"
	// LossInlined means the field was folded into another field (e.g. system
	// folded into messages).
	LossInlined LossKind = "inlined"
)

// Loss records one field that could not be carried perfectly.
type Loss struct {
	Kind  LossKind  `json:"kind"`
	Path  string    `json:"path"` // location, e.g. "messages[2].parts[0].cache_control"
	Field string    `json:"field"`
	From  APIFormat `json:"from"`
	To    APIFormat `json:"to"`
	Note  string    `json:"note,omitempty"`
}

// LossSet is the collection of losses for one conversion. It travels with the
// Envelope end to end and is written to the decision log.
//
// The discipline is: a codec that drops or approximates a field MUST record
// it here. Silent loss is a bug; this type is the mechanism that makes the
// silence impossible.
type LossSet struct {
	Losses []Loss `json:"losses,omitempty"`
	seen   map[string]struct{}
}

// Add records a loss. Duplicate losses with the same Field are collapsed so a
// long conversation does not flood the log; the first occurrence's Path is
// kept.
func (s *LossSet) Add(l Loss) {
	if s == nil {
		return
	}
	if s.seen == nil {
		s.seen = map[string]struct{}{}
	}
	key := string(l.Kind) + "|" + l.Field
	if _, dup := s.seen[key]; dup {
		return
	}
	s.seen[key] = struct{}{}
	s.Losses = append(s.Losses, l)
}

// Addf is a convenience for constructing and adding a loss in one call.
func (s *LossSet) Addf(kind LossKind, field, path, note string, from, to APIFormat) {
	s.Add(Loss{Kind: kind, Field: field, Path: path, Note: note, From: from, To: to})
}

// Empty reports whether the set has no losses. Round-trip tests assert this
// to guarantee losslessness.
func (s *LossSet) Empty() bool {
	return s == nil || len(s.Losses) == 0
}

// ByField returns losses for a given field name.
func (s *LossSet) ByField(field string) []Loss {
	if s == nil {
		return nil
	}
	var out []Loss
	for _, l := range s.Losses {
		if l.Field == field {
			out = append(out, l)
		}
	}
	return out
}

// Has reports whether a loss for the given field and kind exists.
func (s *LossSet) Has(kind LossKind, field string) bool {
	if s == nil {
		return false
	}
	for _, l := range s.Losses {
		if l.Kind == kind && l.Field == field {
			return true
		}
	}
	return false
}

// Summary renders a compact, human-readable summary for logging.
func (s *LossSet) Summary() string {
	if s == nil || len(s.Losses) == 0 {
		return ""
	}
	var b strings.Builder
	for i, l := range s.Losses {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%s %s", l.Kind, l.Field)
		if l.Note != "" {
			fmt.Fprintf(&b, "(%s)", l.Note)
		}
	}
	return b.String()
}

// Count reports the number of distinct recorded losses.
func (s *LossSet) Count() int {
	if s == nil {
		return 0
	}
	return len(s.Losses)
}
