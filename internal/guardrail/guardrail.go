// Package guardrail filters request and response content at the gateway.
//
// The gateway is the only place that sees every request regardless of client, so
// it is where an operator can enforce a content policy uniformly. Two design
// choices keep this from being a liability:
//
//  1. The default is permissive. A gateway that blocks traffic out of the box
//     breaks working deployments, and a false positive on legitimate content is
//     worse than a missed match: the operator sees failures they did not cause
//     and cannot explain. Nothing is filtered unless a rule is configured.
//
//  2. The engine is pluggable. Pattern matching is provided because it needs no
//     dependencies and covers the common "do not send this keyword upstream"
//     case, but an operator with real moderation requirements should attach an
//     external classifier. Hook exists for that, so this package does not
//     pretend a word list is content moderation.
//
// Honest limitation: pattern matching cannot detect intent. It catches
// accidental disclosure (a pasted key, an internal hostname) and explicitly
// banned strings, not paraphrased abuse. Where that distinction matters, use a
// Hook.
package guardrail

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Action is what to do when content matches.
type Action string

const (
	// ActionBlock rejects the request with an error.
	ActionBlock Action = "block"
	// ActionRedact replaces the match with a placeholder and lets the request
	// proceed. This is the right choice for secrets: the caller's intent is
	// legitimate, only the value must not travel.
	ActionRedact Action = "redact"
	// ActionFlag records the match but changes nothing, for a dry run before
	// enforcing.
	ActionFlag Action = "flag"
)

// ValidActions is the set accepted from configuration.
var ValidActions = []Action{ActionBlock, ActionRedact, ActionFlag}

// Direction selects which traffic a rule inspects.
type Direction string

const (
	// DirectionRequest inspects content sent upstream.
	DirectionRequest Direction = "request"
	// DirectionResponse inspects content returned to the client.
	DirectionResponse Direction = "response"
	// DirectionBoth inspects both.
	DirectionBoth Direction = "both"
)

// ValidDirections is the set accepted from configuration.
var ValidDirections = []Direction{DirectionRequest, DirectionResponse, DirectionBoth}

// Rule is one content policy.
type Rule struct {
	// Name identifies the rule in logs and in the rejection message.
	Name string `json:"name"`
	// Pattern is a regular expression matched against message text.
	Pattern string `json:"pattern"`
	// Action selects the response to a match.
	Action Action `json:"action,omitempty"`
	// Direction selects which side of the exchange is inspected.
	Direction Direction `json:"direction,omitempty"`
	// Replacement is used by ActionRedact; defaults to a fixed placeholder.
	Replacement string `json:"replacement,omitempty"`
	// Model restricts the rule using routing's pattern language. Empty means
	// every model.
	Model string `json:"model,omitempty"`
	// Enabled allows keeping a rule configured but inactive.
	Enabled *bool `json:"enabled,omitempty"`
	// IgnoreCase makes matching case-insensitive.
	IgnoreCase bool `json:"ignore_case,omitempty"`
}

// IsEnabled reports whether the rule is active. Absent means enabled.
func (r Rule) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// compiledRule is a validated rule with its regex ready.
type compiledRule struct {
	rule Rule
	re   *regexp.Regexp
}

// Engine evaluates rules.
type Engine struct {
	mu    sync.RWMutex
	rules []compiledRule
	// hook, when set, augments pattern matching with an external decision.
	hook Hook
}

// Hook lets an operator attach a real classifier (a moderation API, a local
// model, a DLP service) without this package depending on one.
//
// It receives the text and returns whether it is acceptable plus a reason. A
// nil Hook means "pattern matching only".
type Hook interface {
	Check(ctx context.Context, text string, dir Direction) (allowed bool, reason string)
}

// New builds an engine. Invalid rules are returned as errors so a bad regex
// surfaces at startup rather than silently never matching.
func New(rules []Rule) (*Engine, []error) {
	e := &Engine{}
	var errs []error
	for _, r := range rules {
		if !r.IsEnabled() {
			continue
		}
		if strings.TrimSpace(r.Name) == "" {
			errs = append(errs, fmt.Errorf("guardrail rule has no name"))
			continue
		}
		pattern := r.Pattern
		if pattern == "" {
			errs = append(errs, fmt.Errorf("guardrail rule %q has no pattern", r.Name))
			continue
		}
		if r.IgnoreCase {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			errs = append(errs, fmt.Errorf("guardrail rule %q: invalid pattern: %w", r.Name, err))
			continue
		}
		if r.Action == "" {
			r.Action = ActionBlock
		}
		if !IsValidAction(r.Action) {
			errs = append(errs, fmt.Errorf("guardrail rule %q: unknown action %q", r.Name, r.Action))
			continue
		}
		if r.Direction == "" {
			r.Direction = DirectionBoth
		}
		if !IsValidDirection(r.Direction) {
			errs = append(errs, fmt.Errorf("guardrail rule %q: unknown direction %q", r.Name, r.Direction))
			continue
		}
		e.rules = append(e.rules, compiledRule{rule: r, re: re})
	}
	return e, errs
}

// SetHook attaches an external classifier.
func (e *Engine) SetHook(h Hook) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hook = h
}

// Rules returns the active rules, for display.
func (e *Engine) Rules() []Rule {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Rule, len(e.rules))
	for i, c := range e.rules {
		out[i] = c.rule
	}
	return out
}

// Active reports whether any rule or hook is configured.
func (e *Engine) Active() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.rules) > 0 || e.hook != nil
}

// Verdict is the outcome of inspecting one piece of content.
type Verdict struct {
	// Allowed is false when the content must be rejected.
	Allowed bool `json:"allowed"`
	// Rule names the rule that rejected it.
	Rule string `json:"rule,omitempty"`
	// Reason explains the rejection to the caller.
	Reason string `json:"reason,omitempty"`
	// Redacted is true when text was modified rather than rejected.
	Redacted bool `json:"redacted,omitempty"`
	// Matched counts matches, recorded even for ActionFlag so a dry run is
	// informative.
	Matched int `json:"matched,omitempty"`
}

// IsValidAction reports whether an action name is known.
func IsValidAction(a Action) bool {
	for _, v := range ValidActions {
		if v == a {
			return true
		}
	}
	return false
}

// IsValidDirection reports whether a direction name is known.
func IsValidDirection(d Direction) bool {
	for _, v := range ValidDirections {
		if v == d {
			return true
		}
	}
	return false
}
