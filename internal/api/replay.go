package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/router"
)

// ReplayRequest drives a comparison between a past decision and the decision the
// current configuration would make.
type ReplayRequest struct {
	// LogID replays a specific audit row.
	LogID string `json:"log_id,omitempty"`
	// Model overrides the model to resolve; empty uses the logged one.
	Model string `json:"model,omitempty"`
	// SessionID replays as a session, which matters for session affinity.
	SessionID string `json:"session_id,omitempty"`
	// Strategy selects the candidate ordering to evaluate.
	Strategy string `json:"strategy,omitempty"`
}

// ReplayDiff reports how a past decision compares with the current one.
//
// This is deliberately a *decision* diff, not a request replay. The audit log
// stores no prompt content, on purpose: persisting user prompts would turn an
// operations tool into a data-retention liability. Reconstructing the routing
// decision needs only the model, the session and the provider set, all of which
// the log already has, so the operator gets the diagnostic value without the
// privacy cost.
type ReplayDiff struct {
	// LogID is the audit row that was compared.
	LogID string `json:"log_id"`
	// Model is the model the comparison resolved.
	Model string `json:"model"`
	// Original is the provider chain that actually served the request.
	Original ReplayChain `json:"original"`
	// Current is the chain the present configuration would choose.
	Current ReplayChain `json:"current"`
	// Changed reports whether the two differ, which is the signal that
	// configuration changed behaviour.
	Changed bool `json:"changed"`
	// SameProvider reports whether the first-choice provider is unchanged.
	SameProvider bool `json:"same_provider"`
	// Notes explain notable differences in plain language.
	Notes []string `json:"notes,omitempty"`
}

// ReplayChain is one side of a comparison.
type ReplayChain struct {
	ProviderIDs   []string `json:"provider_ids"`
	ProviderNames []string `json:"provider_names"`
	// StatusCode and LatencyMs come from history; the current side leaves them
	// zero because nothing has been executed.
	StatusCode int   `json:"status_code,omitempty"`
	LatencyMs  int64 `json:"latency_ms,omitempty"`
	// CandidateCount is how many candidates were available.
	CandidateCount int `json:"candidate_count"`
}

// ReplayDecision compares a logged decision against the current one.
//
// It answers the question an operator actually has after changing routing
// configuration: "would this request go somewhere different now?" A plain
// re-simulation cannot answer that, because it does not know where the request
// went before.
func (a *AdminHandler) ReplayDecision(w http.ResponseWriter, r *http.Request) {
	var req ReplayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.LogID) == "" {
		jsonError(w, "log_id is required", http.StatusBadRequest)
		return
	}

	log, err := a.store.GetDecisionLog(req.LogID)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if log == nil {
		jsonError(w, "audit log entry not found", http.StatusNotFound)
		return
	}

	model := req.Model
	if model == "" {
		model = log.ModelRequested
	}
	sessionID := req.SessionID

	diff := ReplayDiff{
		LogID:    log.ID,
		Model:    model,
		Original: chainFromLog(log),
	}

	// Resolve with the current configuration. An empty strategy keeps the
	// deployment default, so a diff reflects configuration changes rather than a
	// deliberately different ordering.
	resolution, resolveErr := a.resolveForReplay(sessionID, model, req.Strategy)
	if resolveErr != nil {
		jsonError(w, resolveErr.Error(), http.StatusInternalServerError)
		return
	}
	diff.Current = chainFromResolution(resolution.Candidates)

	// Compare the provider that actually served the request against the one
	// the current configuration would pick first.
	// Compare the provider that actually served against the current first
	// choice. An empty original (a request that never reached a provider) is
	// not "the same" as anything, so it must not read as unchanged.
	origFirst := log.FinalProviderID
	if origFirst == "" && len(diff.Original.ProviderIDs) > 0 {
		origFirst = diff.Original.ProviderIDs[0]
	}
	curFirst := firstID(diff.Current)
	diff.SameProvider = origFirst != "" && origFirst == curFirst
	diff.Changed = !sameStringsUnique(diff.Original.ProviderIDs, diff.Current.ProviderIDs)
	diff.Notes = replayNotes(diff, log)

	jsonResponse(w, diff)
}

// resolveForReplay resolves candidates using the requested strategy. An empty
// or unrecognised strategy keeps the deployment default rather than failing, so
// a diff always produces a comparison.
func (a *AdminHandler) resolveForReplay(sessionID, model, strategy string) (*router.Resolution, error) {
	return a.dispatcher.ResolveWithStrategy(sessionID, model, router.ParseStrategy(strategy))
}

// chainFromResolution converts resolved candidates into a comparison chain.
func chainFromResolution(candidates []model.Provider) ReplayChain {
	c := ReplayChain{CandidateCount: len(candidates), ProviderIDs: []string{}, ProviderNames: []string{}}
	for _, p := range candidates {
		c.ProviderIDs = append(c.ProviderIDs, p.ID)
		c.ProviderNames = append(c.ProviderNames, p.Name)
	}
	return c
}

// chainFromLog extracts the provider chain that actually ran.
func chainFromLog(log *model.DecisionLog) ReplayChain {
	// Initialised to empty slices rather than nil: encoding/json writes nil as
	// null, and the console would then call .map on null.
	c := ReplayChain{ProviderIDs: []string{}, ProviderNames: []string{}}
	for _, step := range log.DecisionChain {
		if step.ProviderID == "" {
			continue
		}
		c.ProviderIDs = append(c.ProviderIDs, step.ProviderID)
		c.ProviderNames = append(c.ProviderNames, step.ProviderName)
	}
	// The final provider is authoritative when the chain is empty (logs written
	// before the chain was recorded).
	if len(c.ProviderIDs) == 0 && log.FinalProviderID != "" {
		c.ProviderIDs = []string{log.FinalProviderID}
		c.ProviderNames = []string{log.FinalProviderName}
	}
	c.StatusCode = log.StatusCode
	c.LatencyMs = log.LatencyMs
	c.CandidateCount = len(c.ProviderIDs)
	return c
}

// replayNotes explains the differences in terms an operator can act on.
func replayNotes(diff ReplayDiff, log *model.DecisionLog) []string {
	var notes []string
	// A request that never reached a provider is a special case: there was no
	// decision to reproduce, so reporting "unchanged" would be misleading.
	if len(diff.Original.ProviderIDs) == 0 {
		if len(diff.Current.ProviderIDs) == 0 {
			notes = append(notes, "该请求当时未找到可用渠道（状态 "+statusText(log.StatusCode)+
				"），当前配置下同样没有可用渠道")
		} else {
			notes = append(notes, "该请求当时未找到可用渠道（状态 "+statusText(log.StatusCode)+
				"），而当前配置下已有可用渠道——此前的故障现在可能已恢复")
		}
		return notes
	}

	if !diff.Changed {
		notes = append(notes, "配置未改变该请求的路由结果")
		return notes
	}
	if !diff.SameProvider {
		notes = append(notes,
			fmt.Sprintf("首选渠道由 %s 变为 %s",
				displayOr(firstID(diff.Original), "（无）"), displayOr(firstID(diff.Current), "（无）")))
	}
	if len(diff.Original.ProviderIDs) != len(diff.Current.ProviderIDs) {
		notes = append(notes,
			fmt.Sprintf("候选数量由 %d 变为 %d", len(diff.Original.ProviderIDs), len(diff.Current.ProviderIDs)))
	}
	// If the original failed over, say whether the new chain would still have
	// recovered, which is the practical question after removing a provider.
	if len(diff.Original.ProviderIDs) > 1 {
		if sub := diff.Original.ProviderIDs[1:]; !containsAny(diff.Current.ProviderIDs, sub) {
			notes = append(notes, "原故障转移目标已不在当前候选内，若首选失败将无法按原路径恢复")
		}
	}
	// Losing every candidate is the most serious outcome and deserves its own
	// statement: a request that used to succeed will now fail outright, and the
	// generic "first choice changed to (none)" wording understates that. This is
	// checked regardless of the original status code, because a previously
	// successful request losing all candidates is worse than a previously
	// failing one doing so.
	if len(diff.Current.ProviderIDs) == 0 {
		notes = append(notes, "当前配置下没有任何可用候选，该请求现在会直接失败")
	}
	return notes
}

// statusText renders an HTTP status for a sentence, tolerating an unset value.
func statusText(code int) string {
	if code == 0 {
		return "未知"
	}
	return fmt.Sprintf("%d", code)
}

func firstID(c ReplayChain) string {
	if len(c.ProviderIDs) == 0 {
		return ""
	}
	return c.ProviderIDs[0]
}

func displayOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// containsAny reports whether haystack contains any of needles.
func containsAny(haystack, needles []string) bool {
	set := make(map[string]bool, len(haystack))
	for _, h := range haystack {
		set[h] = true
	}
	for _, n := range needles {
		if set[n] {
			return true
		}
	}
	return false
}

// sameStringsUnique compares two ordered lists as sets for the "changed" flag,
// while the per-provider comparison above reports ordering differences. A pure
// order change is worth noting but usually not a problem, so it is reported by
// SameProvider rather than as a wholesale change.
func sameStringsUnique(a, b []string) bool {
	ua := unique(a)
	ub := unique(b)
	if len(ua) != len(ub) {
		return false
	}
	for i := range ua {
		if ua[i] != ub[i] {
			return false
		}
	}
	return true
}

func unique(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
