// Package prompt applies gateway-side prompt policy: injecting a system prompt,
// substituting variables, and prepending text to a request before it is sent
// upstream.
//
// The reason this is a gateway concern rather than a client one is consistency:
// an operator wants every client of a given model to carry the same operating
// instructions (a safety preamble, a house style, a tool-usage policy) without
// asking each caller to be updated.
//
// Three interactions make naive text injection unsafe, and this package is
// built around them:
//
//  1. Loss accounting. The gateway's central correctness property is that a
//     conversion never silently drops a field. Injection happens AFTER the
//     inbound decode and BEFORE the outbound encode, so the injected content is
//     part of the IR that gets converted and its losses are recorded normally.
//     Injecting at the wire level would bypass that.
//
//  2. Prompt caching. Anthropic cache breakpoints make the prefix of a request
//     reusable. Prepending text invalidates every cached prefix after it, so an
//     injected block is placed where it does not sit between a client's own
//     cache breakpoint and the content it protects.
//
//  3. Idempotence. A retry re-runs the pipeline on the same IR; injecting twice
//     would duplicate the instruction. Each rule records a marker so a request
//     is only ever shaped once.
package prompt

import (
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/router"
)

// Position selects where injected text goes.
type Position string

const (
	// PositionSystemAppend adds to the existing system prompt, preserving what
	// the client sent. This is the safest default: the client's instructions
	// stay first and keep their authority.
	PositionSystemAppend Position = "system_append"
	// PositionSystemPrepend puts the injected text before the client's system
	// prompt, giving gateway policy precedence.
	PositionSystemPrepend Position = "system_prepend"
	// PositionSystemReplace discards the client's system prompt. Destructive,
	// so it must be requested explicitly.
	PositionSystemReplace Position = "system_replace"
	// PositionUserPrefix prepends a text part to the last user message, which
	// is useful for models that weight the latest turn most strongly.
	PositionUserPrefix Position = "user_prefix"
)

// ValidPositions is the set accepted from configuration.
var ValidPositions = []Position{
	PositionSystemAppend, PositionSystemPrepend, PositionSystemReplace, PositionUserPrefix,
}

// Rule is one prompt-shaping instruction.
type Rule struct {
	// Name identifies the rule in logs and in the applied-marker.
	Name string `json:"name"`
	// Model matches which requests the rule applies to, using the same pattern
	// language as routing (exact, glob, regex, or a bare "*").
	//
	// Empty means "every model", which is the useful reading for a global
	// house-style rule; "*" spells the same thing explicitly. Note the
	// deliberate difference from ModelProtocol overrides, where an empty model
	// matches nothing: there, empty means a half-filled form row, whereas here
	// it means an operator intentionally writing an unscoped rule.
	Model string `json:"model,omitempty"`
	// Text is the content to inject. Variables are substituted (see Vars).
	Text string `json:"text"`
	// Position selects where the text goes.
	Position Position `json:"position,omitempty"`
	// Enabled allows keeping a rule in configuration while inactive.
	Enabled *bool `json:"enabled,omitempty"`
	// Vars supplies template variable values for this rule.
	Vars map[string]string `json:"vars,omitempty"`
	// OnlyWhenSystemAbsent applies the rule only if the request has no system
	// prompt, which is how an operator supplies a default without overriding a
	// client that already sets one.
	OnlyWhenSystemAbsent bool `json:"only_when_system_absent,omitempty"`
}

// IsEnabled reports whether the rule is active. Absent means enabled.
func (r Rule) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// Validate normalizes defaults and reports whether the rule is usable.
func (r *Rule) Validate() error {
	if strings.TrimSpace(r.Text) == "" {
		return fmt.Errorf("prompt rule %q has no text", r.Name)
	}
	if r.Position == "" {
		r.Position = PositionSystemAppend
	}
	if !IsValidPosition(r.Position) {
		return fmt.Errorf("prompt rule %q: unknown position %q", r.Name, r.Position)
	}
	return nil
}

// IsValidPosition reports whether a position name is known.
func IsValidPosition(p Position) bool {
	for _, v := range ValidPositions {
		if v == p {
			return true
		}
	}
	return false
}

// AppliedMarker is the request metadata key recording which rules ran.
//
// It makes injection auditable and idempotent: the audit log shows exactly which
// policy shaped a request, and a second pass over the same IR can skip work
// already done. Without it, a retried request would accumulate duplicate
// instructions and the operator would have no way to see what was injected.
const AppliedMarker = "prompt.applied"

// Engine applies a set of rules.
type Engine struct {
	rules []Rule
}

// New builds an engine. Rules that fail validation are returned as errors
// rather than silently dropped, so a typo in configuration surfaces at startup
// instead of quietly changing nothing.
func New(rules []Rule) (*Engine, []error) {
	e := &Engine{}
	var errs []error
	for i := range rules {
		r := rules[i]
		if err := r.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		e.rules = append(e.rules, r)
	}
	return e, errs
}

// Rules returns the active rules, for display.
func (e *Engine) Rules() []Rule {
	if e == nil {
		return nil
	}
	return e.rules
}

// Result describes what a request application did.
type Result struct {
	// Applied names the rules that ran, in order.
	Applied []string `json:"applied,omitempty"`
	// Skipped names rules that matched but were not applied, with the reason.
	Skipped map[string]string `json:"skipped,omitempty"`
	// Changed reports whether the request was modified.
	Changed bool `json:"changed"`
}

// Apply shapes a request in place and reports what it did.
//
// The envelope's metadata records the applied rules, so the audit trail explains
// why an upstream saw different text than the client sent.
func (e *Engine) Apply(req *ir.Request, env *ir.Envelope, model string) Result {
	res := Result{}
	if e == nil || req == nil || len(e.rules) == 0 {
		return res
	}
	if model == "" {
		model = req.Model
	}

	applied, _ := appliedSet(env)

	for _, rule := range e.rules {
		if !rule.IsEnabled() {
			continue
		}
		if rule.Model != "" && !router.MatchPattern(rule.Model, model) {
			continue
		}
		// A retry re-runs the pipeline on the same IR; applying twice would
		// duplicate the instruction.
		if applied[rule.Name] {
			continue
		}
		if rule.OnlyWhenSystemAbsent && systemPresent(req) {
			if res.Skipped == nil {
				res.Skipped = map[string]string{}
			}
			res.Skipped[rule.Name] = "request already has a system prompt"
			continue
		}

		text := Substitute(rule.Text, rule.Vars, req, model)
		if strings.TrimSpace(text) == "" {
			continue
		}

		switch rule.Position {
		case PositionSystemPrepend:
			prependSystem(req, text)
		case PositionSystemReplace:
			req.System = []ir.Part{{Kind: ir.PartText, Text: text}}
		case PositionUserPrefix:
			if !prefixLastUser(req, text) {
				if res.Skipped == nil {
					res.Skipped = map[string]string{}
				}
				res.Skipped[rule.Name] = "request has no user message"
				continue
			}
		default: // PositionSystemAppend
			appendSystem(req, text)
		}

		res.Applied = append(res.Applied, rule.Name)
		res.Changed = true
	}

	if res.Changed {
		markApplied(env, res.Applied)
	}
	return res
}

// systemPresent reports whether the request already carries a system prompt.
func systemPresent(req *ir.Request) bool {
	for _, p := range req.System {
		if p.Kind == ir.PartText && strings.TrimSpace(p.Text) != "" {
			return true
		}
	}
	return false
}

// appendSystem adds a text part at the end of the system prompt.
//
// Appending rather than prepending keeps the client's own instructions first.
// It also avoids displacing an existing cache breakpoint: Anthropic caches the
// prefix up to a breakpoint, and inserting text before that point would
// invalidate the cache for the content it was protecting.
func appendSystem(req *ir.Request, text string) {
	req.System = append(req.System, ir.Part{Kind: ir.PartText, Text: text})
}

// prependSystem puts text before the client's system prompt.
//
// Any cache breakpoint already on the first system part is moved to the new
// part, so the breakpoint still marks the end of the cached prefix rather than
// being stranded in the middle of it.
func prependSystem(req *ir.Request, text string) {
	part := ir.Part{Kind: ir.PartText, Text: text}
	if len(req.System) > 0 && req.System[0].CacheControl != nil {
		part.CacheControl = req.System[0].CacheControl
		req.System[0].CacheControl = nil
	}
	req.System = append([]ir.Part{part}, req.System...)
}

// prefixLastUser prepends text to the most recent user message.
//
// It returns false when there is no user message to modify, so the caller can
// report the rule as skipped rather than silently doing nothing.
func prefixLastUser(req *ir.Request, text string) bool {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := &req.Messages[i]
		if m.Role != ir.RoleUser {
			continue
		}
		if len(m.Parts) == 0 {
			m.Parts = []ir.Part{{Kind: ir.PartText, Text: text}}
			return true
		}
		// Preserve any cache breakpoint on the part being displaced.
		first := m.Parts[0]
		part := ir.Part{Kind: ir.PartText, Text: text}
		if first.CacheControl != nil && first.Kind == ir.PartText {
			part.CacheControl = first.CacheControl
			m.Parts[0].CacheControl = nil
		}
		m.Parts = append([]ir.Part{part}, m.Parts...)
		return true
	}
	return false
}

// appliedSet reads which rules have already run.
func appliedSet(env *ir.Envelope) (map[string]bool, bool) {
	out := map[string]bool{}
	if env == nil {
		return out, false
	}
	v, ok := env.MetaGet(AppliedMarker)
	if !ok {
		return out, false
	}
	switch t := v.(type) {
	case []string:
		for _, n := range t {
			out[n] = true
		}
	case map[string]bool:
		for n := range t {
			out[n] = true
		}
	}
	return out, len(out) > 0
}

// markApplied records the applied rules on the envelope.
func markApplied(env *ir.Envelope, names []string) {
	if env == nil {
		return
	}
	env.MetaSet(AppliedMarker, append([]string(nil), names...))
}

// Substitute replaces {{name}} placeholders.
//
// Built-in variables are supplied from the request ({{model}}, {{session_id}},
// {{user}}), and rule Vars override them. An unknown placeholder is left as
// literal text rather than replaced with an empty string: silently erasing an
// operator's typo would produce a prompt that looks intentional but is missing
// the value they meant to insert.
func Substitute(text string, vars map[string]string, req *ir.Request, model string) string {
	if !strings.Contains(text, "{{") {
		return text
	}
	builtins := map[string]string{
		"model": model,
	}
	if req != nil {
		if builtins["model"] == "" {
			builtins["model"] = req.Model
		}
		builtins["user"] = req.User
		if req.Metadata != nil {
			builtins["session_id"] = req.Metadata["session_id"]
		}
	}
	return Expand(text, builtins, vars)
}

// Expand replaces placeholders using builtins overridden by vars.
func Expand(text string, builtins, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(text))
	for {
		i := strings.Index(text, "{{")
		if i < 0 {
			b.WriteString(text)
			break
		}
		j := strings.Index(text[i+2:], "}}")
		if j < 0 {
			b.WriteString(text)
			break
		}
		name := strings.TrimSpace(text[i+2 : i+2+j])
		b.WriteString(text[:i])
		if v, ok := lookupVar(name, builtins, vars); ok {
			b.WriteString(v)
		} else {
			// Leave the placeholder intact so the mistake is visible.
			b.WriteString(text[i : i+2+j+2])
		}
		text = text[i+2+j+2:]
	}
	return b.String()
}

func lookupVar(name string, builtins, vars map[string]string) (string, bool) {
	if vars != nil {
		if v, ok := vars[name]; ok {
			return v, true
		}
	}
	if builtins != nil {
		if v, ok := builtins[name]; ok {
			return v, true
		}
	}
	return "", false
}
