package guardrail

import (
	"context"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/router"
)

// DefaultRedaction is what a redacted match is replaced with. It is deliberately
// explicit rather than an empty string: content silently vanishing is harder to
// debug than a visible placeholder, and the model on the other side benefits
// from knowing something was removed.
const DefaultRedaction = "[REDACTED]"

// InspectText evaluates text against the rules for one direction.
//
// It returns the (possibly redacted) text and a verdict. A blocked verdict has
// Allowed=false and the caller must reject; otherwise the returned text is what
// should be used, which differs from the input only when a rule redacted.
func (e *Engine) InspectText(ctx context.Context, text string, dir Direction, model string) (string, Verdict) {
	v := Verdict{Allowed: true}
	if e == nil || text == "" {
		return text, v
	}
	e.mu.RLock()
	rules := append([]compiledRule(nil), e.rules...)
	hook := e.hook
	e.mu.RUnlock()

	out := text
	for _, c := range rules {
		if !directionApplies(c.rule.Direction, dir) {
			continue
		}
		if c.rule.Model != "" && !router.MatchPattern(c.rule.Model, model) {
			continue
		}
		if !c.re.MatchString(out) {
			continue
		}
		v.Matched++
		switch c.rule.Action {
		case ActionBlock:
			v.Allowed = false
			v.Rule = c.rule.Name
			v.Reason = fmt.Sprintf("content rejected by policy %q", c.rule.Name)
			return out, v
		case ActionRedact:
			repl := c.rule.Replacement
			if repl == "" {
				repl = DefaultRedaction
			}
			out = c.re.ReplaceAllString(out, repl)
			v.Redacted = true
			if v.Rule == "" {
				v.Rule = c.rule.Name
			}
		case ActionFlag:
			// Recorded but unchanged, so an operator can dry-run a rule.
			if v.Rule == "" {
				v.Rule = c.rule.Name
			}
		}
	}

	if hook != nil {
		if allowed, reason := hook.Check(ctx, out, dir); !allowed {
			v.Allowed = false
			if v.Rule == "" {
				v.Rule = "external"
			}
			v.Reason = reason
			if v.Reason == "" {
				v.Reason = "content rejected by external policy"
			}
			return out, v
		}
	}
	return out, v
}

// directionApplies reports whether a rule configured for `ruleDir` should run
// while inspecting `dir`.
func directionApplies(ruleDir, dir Direction) bool {
	if ruleDir == DirectionBoth || ruleDir == "" {
		return true
	}
	return ruleDir == dir
}

// InspectRequest filters a decoded request in place and reports the verdict.
//
// It walks system prompt and message text. Tool arguments are inspected too:
// they are model-visible content and a common place for a pasted secret, and a
// policy that ignored them would have an obvious hole.
func (e *Engine) InspectRequest(ctx context.Context, req *ir.Request, model string) Verdict {
	v := Verdict{Allowed: true}
	if e == nil || req == nil || !e.Active() {
		return v
	}
	if model == "" {
		model = req.Model
	}

	for i := range req.System {
		text, sub := e.InspectText(ctx, req.System[i].Text, DirectionRequest, model)
		mergeVerdict(&v, sub)
		if !sub.Allowed {
			return v
		}
		req.System[i].Text = text
	}

	for i := range req.Messages {
		for j := range req.Messages[i].Parts {
			p := &req.Messages[i].Parts[j]
			// Only text and tool-argument content carries inspectable strings;
			// image bytes are not text and scanning them here would be
			// meaningless (and expensive).
			if p.Kind != ir.PartText && p.Kind != ir.PartToolResult {
				continue
			}
			text, sub := e.InspectText(ctx, p.Text, DirectionRequest, model)
			mergeVerdict(&v, sub)
			if !sub.Allowed {
				return v
			}
			p.Text = text
		}
	}
	return v
}

// InspectResponse filters a decoded response in place and reports the verdict.
//
// Every choice is inspected: a policy that only looked at the first one would
// miss content when the client asked for multiple candidates.
func (e *Engine) InspectResponse(ctx context.Context, resp *ir.Response, model string) Verdict {
	v := Verdict{Allowed: true}
	if e == nil || resp == nil || !e.Active() {
		return v
	}
	for ci := range resp.Choices {
		for pi := range resp.Choices[ci].Parts {
			p := &resp.Choices[ci].Parts[pi]
			if p.Kind != ir.PartText {
				continue
			}
			text, sub := e.InspectText(ctx, p.Text, DirectionResponse, model)
			mergeVerdict(&v, sub)
			if !sub.Allowed {
				return v
			}
			p.Text = text
		}
	}
	return v
}

// mergeVerdict folds a per-piece verdict into the aggregate.
func mergeVerdict(agg *Verdict, sub Verdict) {
	agg.Matched += sub.Matched
	if sub.Redacted {
		agg.Redacted = true
	}
	if !sub.Allowed {
		agg.Allowed = false
		if agg.Rule == "" {
			agg.Rule = sub.Rule
			agg.Reason = sub.Reason
		}
		return
	}
	// Preserve the first rule name even for a flag-only match, so the audit
	// trail can name what fired.
	if agg.Rule == "" && sub.Rule != "" {
		agg.Rule = sub.Rule
	}
}

// Summarize renders a verdict for logs and the decision chain.
//
// It returns an empty string only when nothing at all happened, so a caller can
// log it unconditionally without emitting noise for every clean request.
func (v Verdict) Summarize() string {
	if v.Allowed && v.Matched == 0 && !v.Redacted && v.Rule == "" {
		return ""
	}
	parts := make([]string, 0, 3)
	if !v.Allowed {
		parts = append(parts, "blocked by "+v.Rule)
	} else if v.Redacted {
		parts = append(parts, "redacted by "+v.Rule)
	} else if v.Matched > 0 {
		parts = append(parts, "flagged by "+v.Rule)
	}
	if v.Matched > 1 {
		parts = append(parts, fmt.Sprintf("%d matches", v.Matched))
	}
	return strings.Join(parts, ", ")
}
