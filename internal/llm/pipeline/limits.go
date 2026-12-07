package pipeline

import (
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ModelLimit declares a per-model output-token ceiling.
//
// Some OpenAI-compatible gateways expose models whose native output limit is
// lower than what the OpenAI API allows. A request that asks for more than the
// model can produce is rejected by the upstream before generation starts, so
// the value must be clamped on the way out.
//
// This belongs in the pipeline rather than in a protocol codec because it is a
// property of the target model, not of the wire format, and because clamping
// must not disturb any other field. The previous implementation achieved the
// clamp by round-tripping the entire body through a partial struct, which
// silently deleted every field the struct did not model.
type ModelLimit struct {
	// Match is a model-name prefix, compared case-insensitively.
	Match string
	// MaxOutputTokens is the ceiling to apply.
	MaxOutputTokens int
}

// DefaultModelLimits returns the built-in ceilings.
func DefaultModelLimits() []ModelLimit {
	return []ModelLimit{
		// Gemini 3.8 Flash exposes a 64Ki output ceiling through
		// OpenAI-compatible gateways. Quality variants share the family, so the
		// prefix form covers gemini-3.8-flash-high and friends.
		{Match: "gemini-3.8-flash", MaxOutputTokens: 65536},
	}
}

// ApplyModelLimits clamps the request's output budget to the model's ceiling.
// It reports whether a change was made, so the caller can note it.
func ApplyModelLimits(req *ir.Request, limits []ModelLimit) bool {
	if req == nil || req.Generation.MaxOutputTokens == nil || len(limits) == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(req.Model))
	for _, l := range limits {
		if l.Match == "" || l.MaxOutputTokens <= 0 {
			continue
		}
		if !strings.HasPrefix(name, strings.ToLower(l.Match)) {
			continue
		}
		if *req.Generation.MaxOutputTokens <= l.MaxOutputTokens {
			return false
		}
		clamped := l.MaxOutputTokens
		req.Generation.MaxOutputTokens = &clamped
		return true
	}
	return false
}
