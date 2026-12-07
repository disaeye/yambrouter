package guardrail

import (
	"context"
	"strings"
	"testing"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

func mustEngine(t *testing.T, rules ...Rule) *Engine {
	t.Helper()
	e, errs := New(rules)
	if len(errs) > 0 {
		t.Fatalf("rule validation: %v", errs)
	}
	return e
}

func textReq(texts ...string) *ir.Request {
	r := &ir.Request{Model: "gpt-4o"}
	for _, s := range texts {
		r.Messages = append(r.Messages, ir.Message{
			Role:  ir.RoleUser,
			Parts: []ir.Part{{Kind: ir.PartText, Text: s}},
		})
	}
	return r
}

// TestDefaultIsPermissive: an unconfigured gateway must not filter anything. A
// gateway that blocks traffic out of the box breaks working deployments.
func TestDefaultIsPermissive(t *testing.T) {
	e := mustEngine(t)
	if e.Active() {
		t.Error("an engine with no rules must not report itself active")
	}
	r := textReq("anything at all, including things someone might dislike")
	if v := e.InspectRequest(context.Background(), r, "m"); !v.Allowed {
		t.Error("nothing may be blocked without a configured rule")
	}

	var nilEngine *Engine
	if v := nilEngine.InspectRequest(context.Background(), r, "m"); !v.Allowed {
		t.Error("a nil engine must not block")
	}
}

func TestBlock(t *testing.T) {
	e := mustEngine(t, Rule{Name: "no-secrets", Pattern: `sk-[A-Za-z0-9]{8,}`, Action: ActionBlock})
	r := textReq("here is my key sk-abcdefgh1234")
	v := e.InspectRequest(context.Background(), r, "m")
	if v.Allowed {
		t.Fatal("a matching request must be blocked")
	}
	if v.Rule != "no-secrets" {
		t.Errorf("the responsible rule must be named, got %q", v.Rule)
	}
	if v.Reason == "" {
		t.Error("a rejection needs a reason the caller can act on")
	}
}

// TestRedactIsForSecrets: the caller's intent is legitimate, only the value must
// not travel, so the request should proceed with the value replaced.
func TestRedactIsForSecrets(t *testing.T) {
	e := mustEngine(t, Rule{
		Name: "redact-key", Pattern: `sk-[A-Za-z0-9]{8,}`, Action: ActionRedact,
	})
	r := textReq("my key is sk-abcdefgh1234 ok")
	v := e.InspectRequest(context.Background(), r, "m")
	if !v.Allowed {
		t.Fatal("redaction must not reject the request")
	}
	if !v.Redacted {
		t.Error("the verdict should report that content was changed")
	}
	got := r.Messages[0].Parts[0].Text
	if strings.Contains(got, "sk-abcdefgh1234") {
		t.Errorf("the secret survived: %q", got)
	}
	if !strings.Contains(got, DefaultRedaction) {
		t.Errorf("a visible placeholder should replace it, got %q", got)
	}
}

// TestFlagIsADryRun: an operator must be able to observe a rule before enforcing
// it, which is how a too-broad pattern is discovered without breaking traffic.
func TestFlagIsADryRun(t *testing.T) {
	e := mustEngine(t, Rule{Name: "watch", Pattern: "password", Action: ActionFlag})
	r := textReq("the password is hunter2")
	v := e.InspectRequest(context.Background(), r, "m")
	if !v.Allowed {
		t.Fatal("flagging must not block")
	}
	if v.Matched != 1 {
		t.Errorf("the match should still be counted, got %d", v.Matched)
	}
	if !strings.Contains(r.Messages[0].Parts[0].Text, "hunter2") {
		t.Error("flagging must not modify content")
	}
}

func TestDirectionFiltering(t *testing.T) {
	reqOnly := mustEngine(t, Rule{Name: "r", Pattern: "SECRET", Action: ActionBlock, Direction: DirectionRequest})
	respOnly := mustEngine(t, Rule{Name: "s", Pattern: "SECRET", Action: ActionBlock, Direction: DirectionResponse})

	r := textReq("SECRET")
	if v := reqOnly.InspectRequest(context.Background(), r, "m"); v.Allowed {
		t.Error("a request rule must fire on the request")
	}
	// Same engine must not touch a response.
	resp := &ir.Response{Choices: []ir.Choice{{Parts: []ir.Part{{Kind: ir.PartText, Text: "SECRET"}}}}}
	if v := reqOnly.InspectResponse(context.Background(), resp, "m"); !v.Allowed {
		t.Error("a request-only rule must not inspect responses")
	}
	if v := respOnly.InspectResponse(context.Background(), resp, "m"); v.Allowed {
		t.Error("a response rule must fire on the response")
	}
}

func TestModelScoping(t *testing.T) {
	e := mustEngine(t, Rule{Name: "claude", Pattern: "X", Action: ActionBlock, Model: "claude-*"})
	if v := e.InspectRequest(context.Background(), textReq("X"), "claude-3-7"); v.Allowed {
		t.Error("the rule should apply to claude")
	}
	if v := e.InspectRequest(context.Background(), textReq("X"), "gpt-4o"); !v.Allowed {
		t.Error("the rule must not apply to another model")
	}
}

// TestSystemPromptIsInspected: scanning only user messages would leave an
// obvious hole, since a policy can be bypassed by putting content in the system
// prompt.
func TestSystemPromptIsInspected(t *testing.T) {
	e := mustEngine(t, Rule{Name: "b", Pattern: "SECRET", Action: ActionBlock})
	r := textReq("clean")
	r.System = []ir.Part{{Kind: ir.PartText, Text: "SECRET instructions"}}
	if v := e.InspectRequest(context.Background(), r, "m"); v.Allowed {
		t.Error("the system prompt must be inspected")
	}
}

func TestResponseChoicesAllInspected(t *testing.T) {
	e := mustEngine(t, Rule{Name: "b", Pattern: "BAD", Action: ActionBlock})
	resp := &ir.Response{Choices: []ir.Choice{
		{Parts: []ir.Part{{Kind: ir.PartText, Text: "fine"}}},
		{Parts: []ir.Part{{Kind: ir.PartText, Text: "BAD"}}},
	}}
	if v := e.InspectResponse(context.Background(), resp, "m"); v.Allowed {
		t.Error("every choice must be inspected, not just the first")
	}
}

func TestNonTextPartsIgnored(t *testing.T) {
	e := mustEngine(t, Rule{Name: "b", Pattern: ".", Action: ActionBlock})
	r := &ir.Request{Model: "m", Messages: []ir.Message{{
		Role:  ir.RoleUser,
		Parts: []ir.Part{{Kind: ir.PartImage, Text: ""}},
	}}}
	// A dot matches any character but the empty text of an image part must not
	// trip it; image bytes are not text and scanning them is meaningless.
	if v := e.InspectRequest(context.Background(), r, "m"); !v.Allowed {
		t.Error("a non-text part must not be inspected")
	}
}

func TestIgnoreCase(t *testing.T) {
	e := mustEngine(t, Rule{Name: "b", Pattern: "secret", Action: ActionBlock, IgnoreCase: true})
	if v := e.InspectRequest(context.Background(), textReq("SECRET"), "m"); v.Allowed {
		t.Error("case-insensitive matching should fire")
	}
}

func TestDisabledRuleIsInert(t *testing.T) {
	off := false
	e := mustEngine(t, Rule{Name: "b", Pattern: "SECRET", Action: ActionBlock, Enabled: &off})
	if v := e.InspectRequest(context.Background(), textReq("SECRET"), "m"); !v.Allowed {
		t.Error("a disabled rule must not fire")
	}
	if e.Active() {
		t.Error("only disabled rules means nothing is active")
	}
}

// TestInvalidRulesAreReported: a bad regex must surface at startup, not silently
// never match — which would look like the policy works.
func TestInvalidRulesAreReported(t *testing.T) {
	cases := []Rule{
		{Name: "badregex", Pattern: "([unclosed"},
		{Name: "", Pattern: "x"},
		{Name: "nopat", Pattern: ""},
		{Name: "badaction", Pattern: "x", Action: Action("nope")},
		{Name: "baddir", Pattern: "x", Direction: Direction("nope")},
	}
	e, errs := New(cases)
	if len(errs) != len(cases) {
		t.Fatalf("expected %d errors, got %d: %v", len(cases), len(errs), errs)
	}
	if e.Active() {
		t.Error("no rule should have been accepted")
	}
}

// --- Hook tests ---

type denyHook struct{ reason string }

func (h denyHook) Check(_ context.Context, _ string, _ Direction) (bool, string) {
	return false, h.reason
}

type allowHook struct{ seen *[]string }

func (h allowHook) Check(_ context.Context, text string, _ Direction) (bool, string) {
	*h.seen = append(*h.seen, text)
	return true, ""
}

// TestHookCanDeny shows the pluggable path works, since a word list is not
// content moderation.
func TestHookCanDeny(t *testing.T) {
	e := mustEngine(t)
	e.SetHook(denyHook{reason: "classifier said no"})
	r := textReq("innocent looking text")
	v := e.InspectRequest(context.Background(), r, "m")
	if v.Allowed {
		t.Fatal("the hook should have denied")
	}
	if v.Reason != "classifier said no" {
		t.Errorf("the hook's reason must be surfaced, got %q", v.Reason)
	}
	if !e.Active() {
		t.Error("a hook alone makes the engine active")
	}
}

// TestHookSeesRedactedText: the hook must evaluate what will actually be sent,
// not the pre-redaction text, or a redaction could hide content the classifier
// needed to see.
func TestHookSeesRedactedText(t *testing.T) {
	var seen []string
	e := mustEngine(t, Rule{Name: "r", Pattern: `sk-\w+`, Action: ActionRedact})
	e.SetHook(allowHook{seen: &seen})
	e.InspectRequest(context.Background(), textReq("key sk-abc123 here"), "m")
	if len(seen) != 1 {
		t.Fatalf("hook should be called once, got %d", len(seen))
	}
	if strings.Contains(seen[0], "sk-abc123") {
		t.Errorf("the hook should see post-redaction text, got %q", seen[0])
	}
}

func TestSummarize(t *testing.T) {
	cases := []struct {
		v    Verdict
		want string
	}{
		{Verdict{Allowed: true}, ""},
		{Verdict{Allowed: false, Rule: "r"}, "blocked by r"},
		{Verdict{Allowed: true, Redacted: true, Rule: "r"}, "redacted by r"},
		{Verdict{Allowed: true, Matched: 1, Rule: "r"}, "flagged by r"},
		{Verdict{Allowed: true, Matched: 3, Rule: "r"}, "flagged by r, 3 matches"},
	}
	for _, c := range cases {
		if got := c.v.Summarize(); got != c.want {
			t.Errorf("Summarize(%+v)=%q want %q", c.v, got, c.want)
		}
	}
}
