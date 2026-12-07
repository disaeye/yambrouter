package prompt

import (
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func req(system string, msgs ...ir.Message) *ir.Request {
	r := &ir.Request{Model: "gpt-4o", Messages: msgs}
	if system != "" {
		r.System = []ir.Part{{Kind: ir.PartText, Text: system}}
	}
	return r
}

func userMsg(text string) ir.Message {
	return ir.Message{Role: ir.RoleUser, Parts: []ir.Part{{Kind: ir.PartText, Text: text}}}
}

func mustEngine(t *testing.T, rules ...Rule) *Engine {
	t.Helper()
	e, errs := New(rules)
	if len(errs) > 0 {
		t.Fatalf("rule validation: %v", errs)
	}
	return e
}

func systemText(r *ir.Request) string {
	var b strings.Builder
	for _, p := range r.System {
		b.WriteString(p.Text)
	}
	return b.String()
}

func TestAppendPreservesClientSystem(t *testing.T) {
	e := mustEngine(t, Rule{Name: "policy", Text: "Be concise.", Position: PositionSystemAppend})
	r := req("You are a helpful assistant.", userMsg("hi"))
	env := &ir.Envelope{}

	res := e.Apply(r, env, "gpt-4o")
	if !res.Changed || len(res.Applied) != 1 {
		t.Fatalf("expected the rule to apply: %+v", res)
	}
	got := systemText(r)
	// The client's own instructions must come first and stay intact.
	if !strings.HasPrefix(got, "You are a helpful assistant.") {
		t.Errorf("client system prompt must be preserved first, got %q", got)
	}
	if !strings.Contains(got, "Be concise.") {
		t.Errorf("injected text missing: %q", got)
	}
}

func TestPrependGivesPolicyPrecedence(t *testing.T) {
	e := mustEngine(t, Rule{Name: "policy", Text: "GATEWAY.", Position: PositionSystemPrepend})
	r := req("CLIENT.", userMsg("hi"))
	e.Apply(r, &ir.Envelope{}, "m")
	if !strings.HasPrefix(systemText(r), "GATEWAY.") {
		t.Errorf("prepend should put policy first, got %q", systemText(r))
	}
}

// TestPrependMovesCacheBreakpoint: inserting text before a cached prefix would
// leave the breakpoint marking the wrong boundary, silently invalidating the
// prompt cache the client paid to establish.
func TestPrependMovesCacheBreakpoint(t *testing.T) {
	e := mustEngine(t, Rule{Name: "policy", Text: "GATEWAY.", Position: PositionSystemPrepend})
	r := req("CLIENT.", userMsg("hi"))
	hint := &ir.CacheHint{Type: "ephemeral"}
	r.System[0].CacheControl = hint

	e.Apply(r, &ir.Envelope{}, "m")

	if r.System[0].Text != "GATEWAY." {
		t.Fatalf("prepend failed: %+v", r.System)
	}
	if r.System[0].CacheControl != hint {
		t.Error("the cache breakpoint must move with the cached prefix, not be stranded")
	}
	if r.System[1].CacheControl != nil {
		t.Error("the displaced part must not keep a stale breakpoint")
	}
}

func TestReplaceDiscardsClientSystem(t *testing.T) {
	e := mustEngine(t, Rule{Name: "only", Text: "ONLY THIS.", Position: PositionSystemReplace})
	r := req("Client instructions.", userMsg("hi"))
	e.Apply(r, &ir.Envelope{}, "m")
	got := systemText(r)
	if strings.Contains(got, "Client instructions.") {
		t.Errorf("replace should discard the client prompt, got %q", got)
	}
	if !strings.Contains(got, "ONLY THIS.") {
		t.Errorf("replacement missing: %q", got)
	}
}

func TestUserPrefix(t *testing.T) {
	e := mustEngine(t, Rule{Name: "ctx", Text: "Context:", Position: PositionUserPrefix})
	r := req("", userMsg("original question"))
	e.Apply(r, &ir.Envelope{}, "m")

	if len(r.Messages[0].Parts) != 2 {
		t.Fatalf("expected a prepended part, got %+v", r.Messages[0].Parts)
	}
	if r.Messages[0].Parts[0].Text != "Context:" {
		t.Errorf("prefix not added: %+v", r.Messages[0].Parts)
	}
	if r.Messages[0].Parts[1].Text != "original question" {
		t.Error("the original user text must be preserved")
	}
}

// TestUserPrefixWithoutUserMessageIsSkipped: silently doing nothing would hide a
// misconfigured rule, so it must be reported as skipped.
func TestUserPrefixWithoutUserMessageIsSkipped(t *testing.T) {
	e := mustEngine(t, Rule{Name: "ctx", Text: "X", Position: PositionUserPrefix})
	r := req("only system", ir.Message{Role: ir.RoleAssistant, Parts: []ir.Part{{Kind: ir.PartText, Text: "a"}}})
	res := e.Apply(r, &ir.Envelope{}, "m")
	if res.Changed {
		t.Error("nothing should have changed")
	}
	if res.Skipped["ctx"] == "" {
		t.Errorf("the skip must be reported: %+v", res)
	}
}

// TestIdempotentAcrossRetries: a retry re-runs the pipeline on the same IR. A
// second injection would duplicate the instruction in the upstream prompt.
func TestIdempotentAcrossRetries(t *testing.T) {
	e := mustEngine(t, Rule{Name: "policy", Text: "Be concise.", Position: PositionSystemAppend})
	r := req("Base.", userMsg("hi"))
	env := &ir.Envelope{}

	e.Apply(r, env, "m")
	first := systemText(r)
	e.Apply(r, env, "m")
	second := systemText(r)

	if first != second {
		t.Errorf("applying twice must be idempotent:\n first=%q\nsecond=%q", first, second)
	}
	if strings.Count(second, "Be concise.") != 1 {
		t.Errorf("instruction was duplicated: %q", second)
	}
}

func TestModelPatternFilters(t *testing.T) {
	e := mustEngine(t, Rule{Name: "claude-only", Text: "X", Model: "claude-*"})

	r1 := req("", userMsg("hi"))
	if res := e.Apply(r1, &ir.Envelope{}, "claude-3-7-sonnet"); !res.Changed {
		t.Error("claude-* should match")
	}
	r2 := req("", userMsg("hi"))
	if res := e.Apply(r2, &ir.Envelope{}, "gpt-4o"); res.Changed {
		t.Error("claude-* must not match gpt-4o")
	}
}

// TestEmptyPatternMeansEveryModel documents the intentional difference from
// model-protocol overrides: an unscoped prompt rule is a legitimate global
// policy, so empty means "all models" rather than "none".
func TestEmptyPatternMeansEveryModel(t *testing.T) {
	e := mustEngine(t, Rule{Name: "global", Text: "X", Model: ""})
	r := req("", userMsg("hi"))
	if res := e.Apply(r, &ir.Envelope{}, "anything"); !res.Changed {
		t.Error("an unscoped rule should apply to every model")
	}
}

func TestOnlyWhenSystemAbsent(t *testing.T) {
	e := mustEngine(t, Rule{Name: "default", Text: "DEFAULT.", OnlyWhenSystemAbsent: true})

	r1 := req("Client said something.", userMsg("hi"))
	res1 := e.Apply(r1, &ir.Envelope{}, "m")
	if res1.Changed {
		t.Error("must not apply when a system prompt already exists")
	}
	if res1.Skipped["default"] == "" {
		t.Errorf("the skip should say why: %+v", res1)
	}

	r2 := req("", userMsg("hi"))
	if res := e.Apply(r2, &ir.Envelope{}, "m"); !res.Changed {
		t.Error("must apply when there is no system prompt")
	}
}

func TestDisabledRuleIsInert(t *testing.T) {
	off := false
	e := mustEngine(t, Rule{Name: "off", Text: "X", Enabled: &off})
	r := req("", userMsg("hi"))
	if res := e.Apply(r, &ir.Envelope{}, "m"); res.Changed {
		t.Error("a disabled rule must not apply")
	}
}

func TestSubstitution(t *testing.T) {
	e := mustEngine(t, Rule{
		Name: "ctx", Text: "Model={{model}} User={{user}} Env={{env}}",
		Vars: map[string]string{"env": "prod"},
	})
	r := req("", userMsg("hi"))
	r.User = "alice"
	e.Apply(r, &ir.Envelope{}, "gpt-4o")

	got := systemText(r)
	if !strings.Contains(got, "Model=gpt-4o") {
		t.Errorf("{{model}} not substituted: %q", got)
	}
	if !strings.Contains(got, "User=alice") {
		t.Errorf("{{user}} not substituted: %q", got)
	}
	if !strings.Contains(got, "Env=prod") {
		t.Errorf("rule var not substituted: %q", got)
	}
}

// TestUnknownPlaceholderIsLeftVisible: erasing an operator's typo would produce
// a prompt that looks intentional but is missing the value they meant to insert.
func TestUnknownPlaceholderIsLeftVisible(t *testing.T) {
	e := mustEngine(t, Rule{Name: "ctx", Text: "Value={{typo}}"})
	r := req("", userMsg("hi"))
	e.Apply(r, &ir.Envelope{}, "m")
	if !strings.Contains(systemText(r), "{{typo}}") {
		t.Errorf("an unknown placeholder must remain visible, got %q", systemText(r))
	}
}

func TestRulesOverrideBuiltins(t *testing.T) {
	e := mustEngine(t, Rule{
		Name: "ctx", Text: "M={{model}}",
		Vars: map[string]string{"model": "overridden"},
	})
	r := req("", userMsg("hi"))
	e.Apply(r, &ir.Envelope{}, "real-model")
	if !strings.Contains(systemText(r), "M=overridden") {
		t.Errorf("rule vars should override builtins, got %q", systemText(r))
	}
}

// TestInvalidRulesAreReported: a typo in configuration must surface at startup
// rather than quietly changing nothing.
func TestInvalidRulesAreReported(t *testing.T) {
	_, errs := New([]Rule{
		{Name: "empty", Text: ""},
		{Name: "badpos", Text: "x", Position: Position("nonsense")},
	})
	if len(errs) != 2 {
		t.Fatalf("expected 2 validation errors, got %d: %v", len(errs), errs)
	}
}

func TestNilSafety(t *testing.T) {
	var e *Engine
	r := req("", userMsg("hi"))
	if res := e.Apply(r, &ir.Envelope{}, "m"); res.Changed {
		t.Error("a nil engine must be inert")
	}
	if e.Rules() != nil {
		t.Error("nil engine has no rules")
	}
	// A nil request must not panic.
	e2 := mustEngine(t, Rule{Name: "x", Text: "y"})
	e2.Apply(nil, &ir.Envelope{}, "m")
	e2.Apply(r, nil, "m")
}

// TestEnvelopeRecordsWhatWasApplied keeps injection auditable: the audit trail
// must explain why an upstream saw different text than the client sent.
func TestEnvelopeRecordsWhatWasApplied(t *testing.T) {
	e := mustEngine(t,
		Rule{Name: "a", Text: "A"},
		Rule{Name: "b", Text: "B"},
	)
	r := req("", userMsg("hi"))
	env := &ir.Envelope{}
	e.Apply(r, env, "m")

	v, ok := env.MetaGet(AppliedMarker)
	if !ok {
		t.Fatal("the applied marker must be recorded")
	}
	names, _ := v.([]string)
	if len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Errorf("applied rules not recorded in order: %+v", names)
	}
}

func TestMultipleRulesAccumulate(t *testing.T) {
	e := mustEngine(t,
		Rule{Name: "safety", Text: "SAFETY.", Position: PositionSystemPrepend},
		Rule{Name: "style", Text: "STYLE.", Position: PositionSystemAppend},
	)
	r := req("BASE.", userMsg("hi"))
	e.Apply(r, &ir.Envelope{}, "m")
	got := systemText(r)
	if !strings.HasPrefix(got, "SAFETY.") {
		t.Errorf("prepend rule should be first: %q", got)
	}
	if !strings.HasSuffix(got, "STYLE.") {
		t.Errorf("append rule should be last: %q", got)
	}
	if !strings.Contains(got, "BASE.") {
		t.Errorf("client prompt must survive both: %q", got)
	}
}

func TestExpandHandlesEdgeCases(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no placeholders", "no placeholders"},
		{"{{a}}", "X"},
		{"start {{a}} end", "start X end"},
		{"{{a}}{{a}}", "XX"},
		{"{{ missing }}", "X"},         // whitespace inside braces is tolerated
		{"{{unknown}}", "{{unknown}}"}, // left intact
		{"{{unclosed", "{{unclosed"},   // malformed input passes through
		{"", ""},
	}
	for _, c := range cases {
		got := Expand(c.in, map[string]string{"a": "X", "missing": "X"}, nil)
		if got != c.want {
			t.Errorf("Expand(%q)=%q want %q", c.in, got, c.want)
		}
	}
}
