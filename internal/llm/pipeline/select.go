// Package pipeline wires codecs, routing and resilience into the request path.
//
// The pipeline's central job is mixed-protocol dispatch: a request arrives in
// one wire protocol, is decoded once into the IR, and is then encoded for
// whichever protocol the chosen upstream speaks. Selecting that protocol is
// not a matter of "can it convert" but "how much does the conversion cost", and
// the cost is measured with the IR's LossSet rather than guessed.
package pipeline

import (
	"errors"
	"fmt"
	"sort"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// ErrNoCapableFormat reports that no endpoint of the chosen provider can serve
// the request's semantics.
var ErrNoCapableFormat = errors.New("pipeline: no endpoint can serve this request type")

// FormatChoice is the outcome of outbound-format selection.
type FormatChoice struct {
	// Format is the selected wire protocol.
	Format ir.APIFormat
	// Passthrough reports whether the request body can be forwarded verbatim
	// without an IR round trip.
	Passthrough bool
	// Score is the selection score, exposed for logging and tests.
	Score int
	// Reason explains the choice in human-readable form.
	Reason string
	// PredictedLosses estimates how much the conversion will cost. It is
	// computed from the request's features, not by running the encoder.
	PredictedLosses []string
}

// SelectionInput describes one selection decision.
type SelectionInput struct {
	// InFormat is the protocol the client spoke.
	InFormat ir.APIFormat
	// Request is the decoded IR request.
	Request *ir.Request
	// RequestType is the semantic kind of the request.
	RequestType ir.RequestType
	// Endpoints is the provider's capability surface.
	Endpoints []ir.Endpoint
	// Preferred, when non-empty, forces a priority order (a per-model
	// protocol override from configuration).
	Preferred []ir.APIFormat
	// Capabilities resolves a format's capability declaration.
	Capabilities func(ir.APIFormat) (ir.Capability, bool)
}

// Scoring weights. A same-format match dominates because it enables
// passthrough, which is both faster and lossless.
const (
	scoreSameFormat  = 1000
	scorePreferred   = 100
	scorePerFeature  = 10
	scoreLossPenalty = -15
)

// SelectFormat chooses the outbound protocol for a request.
//
// The algorithm is deliberately explicit rather than a fixed priority list:
//
//  1. Restrict to formats the provider advertises and that can serve the
//     request type at all.
//  2. Score each candidate: a same-format match wins outright (it enables
//     passthrough), then configured preference, then fewer predicted losses.
//  3. Tie-break deterministically by format name so behavior is reproducible.
//
// The "fewer losses" term is what distinguishes this from conventional
// gateways: when a provider offers several protocols, the one that can express
// more of *this* request is chosen, rather than a static preference.
func SelectFormat(in SelectionInput) (FormatChoice, error) {
	if len(in.Endpoints) == 0 {
		return FormatChoice{}, fmt.Errorf("%w: provider advertises no endpoints", ErrNoCapableFormat)
	}

	capable := ir.CapableFormats(in.RequestType)
	if capable == nil {
		// No capability set for this request type: fall back to the first
		// advertised endpoint rather than failing outright.
		return FormatChoice{
			Format: in.Endpoints[0].Format,
			Reason: "no capability table for request type; using the first endpoint",
		}, nil
	}

	// A per-model protocol override is a deliberate operator decision ("this
	// model must go out this way"), so it narrows the candidate set outright
	// rather than merely biasing the score. Same-format passthrough must not
	// outvote it.
	advertised := ir.FormatsOf(in.Endpoints)
	preferredRank := map[ir.APIFormat]int{}
	order := 0
	for _, f := range in.Preferred {
		if _, seen := preferredRank[f]; seen {
			continue
		}
		if !ir.SupportsFormat(in.Endpoints, f) {
			continue
		}
		preferredRank[f] = order
		order++
	}
	// Only narrow when the override actually matches a configured endpoint;
	// otherwise the configuration has drifted and the full surface is used so
	// the request can still be served.
	if len(preferredRank) > 0 {
		advertised = advertised[:0:0]
		for _, f := range ir.FormatsOf(in.Endpoints) {
			if _, ok := preferredRank[f]; ok {
				advertised = append(advertised, f)
			}
		}
	}

	type candidate struct {
		format  ir.APIFormat
		score   int
		losses  []string
		reasons []string
	}
	var candidates []candidate

	for _, format := range advertised {
		if _, ok := capable[format]; !ok {
			// The protocol cannot carry this request type at all.
			continue
		}
		capability, known := lookupCapability(in.Capabilities, format)

		var (
			score   int
			losses  []string
			reasons []string
		)

		if rank, ok := preferredRank[format]; ok {
			score += scorePreferred - rank
			reasons = append(reasons, "selected by the per-model protocol override")
		}
		if format == in.InFormat {
			score += scoreSameFormat
			reasons = append(reasons, "same as inbound protocol (passthrough possible)")
		}

		if known {
			losses = capability.MissingFeatures(in.Request)
			if n := len(losses); n > 0 {
				score += scoreLossPenalty * n
				reasons = append(reasons,
					fmt.Sprintf("%d field(s) cannot be expressed", n))
			}
		}

		// Prefer formats with more native capability when the request is
		// otherwise neutral, so a capable protocol wins over a lossy one.
		if known {
			score += capabilityScore(capability)
		}

		candidates = append(candidates, candidate{
			format: format, score: score, losses: losses, reasons: reasons,
		})
	}

	if len(candidates) == 0 {
		return FormatChoice{}, fmt.Errorf("%w: endpoints %v cannot serve request type %s",
			ErrNoCapableFormat, ir.FormatsOf(in.Endpoints), in.RequestType)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].format < candidates[j].format
	})

	best := candidates[0]
	return FormatChoice{
		Format:          best.format,
		Passthrough:     CanPassthrough(in.InFormat, best.format, in.Request),
		Score:           best.score,
		Reason:          joinReasons(best.reasons),
		PredictedLosses: best.losses,
	}, nil
}

func lookupCapability(fn func(ir.APIFormat) (ir.Capability, bool), f ir.APIFormat) (ir.Capability, bool) {
	if fn == nil {
		return ir.Capability{}, false
	}
	return fn(f)
}

// capabilityScore counts the native capabilities a format offers. It is a
// small tie-breaker, never enough to outweigh a same-format match or a
// configured preference.
func capabilityScore(c ir.Capability) int {
	n := 0
	for _, ok := range []bool{
		c.Stream, c.Tools, c.ParallelTools, c.Vision, c.Reasoning,
		c.ReasoningBudget, c.PromptCache, c.JSONMode, c.JSONSchema,
		c.TopK, c.Seed, c.MultiCandidate, c.Logprobs, c.StopSequences,
		c.UsageInStream, c.ServerTools,
	} {
		if ok {
			n++
		}
	}
	return n
}

func joinReasons(reasons []string) string {
	switch len(reasons) {
	case 0:
		return ""
	case 1:
		return reasons[0]
	default:
		out := reasons[0]
		for _, r := range reasons[1:] {
			out += "; " + r
		}
		return out
	}
}

// CanPassthrough reports whether the request body may be forwarded verbatim.
//
// Passthrough is only safe when the inbound and outbound protocols are
// identical and the caller has determined no rewriting is needed. It is the
// fast path: no decode, no encode, no loss.
func CanPassthrough(in, out ir.APIFormat, req *ir.Request) bool {
	if in == "" || out == "" || in != out {
		return false
	}
	if req == nil {
		return false
	}
	return true
}
