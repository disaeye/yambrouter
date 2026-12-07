package api

import (
	"encoding/json"

	"github.com/yambrouter/yambrouter/internal/db"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// ListProjects returns every project with its aggregated usage.
func (a *AdminHandler) ListProjects(w http.ResponseWriter, r *http.Request) {
	items, err := a.store.ListProjectsWithUsage()
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Attach key counts without an N+1 query per project.
	projects, err := a.store.ListProjects()
	if err == nil {
		counts := make(map[string]int, len(projects))
		if keys, kerr := a.store.ListApiKeys(); kerr == nil {
			for _, k := range keys {
				if k.ProjectID != "" {
					counts[k.ProjectID]++
				}
			}
		}
		for i := range items {
			items[i].KeyCount = counts[items[i].ProjectID]
		}
	}
	if items == nil {
		items = []model.ProjectUsage{}
	}
	jsonResponse(w, map[string]interface{}{"items": items, "total": len(items)})
}

// GetProject returns one project.
func (a *AdminHandler) GetProject(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/projects/")
	if id == "" {
		jsonError(w, "missing project id", http.StatusBadRequest)
		return
	}
	p, err := a.store.GetProject(id)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if p == nil {
		jsonError(w, "project not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, p)
}

// SaveProject creates or updates a project.
func (a *AdminHandler) SaveProject(w http.ResponseWriter, r *http.Request) {
	var p model.Project
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(p.Name) == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	if p.TokenQuota < 0 || p.CostQuotaUSD < 0 {
		jsonError(w, "quotas must not be negative", http.StatusBadRequest)
		return
	}
	if p.RateLimitRPM < 0 || p.ConcurrencyLimit < 0 {
		jsonError(w, "limits must not be negative", http.StatusBadRequest)
		return
	}
	if p.Status != "" && p.Status != "active" && p.Status != "disabled" {
		jsonError(w, `status must be "active" or "disabled"`, http.StatusBadRequest)
		return
	}
	if p.Status == "" {
		p.Status = "active"
	}

	if p.ID == "" {
		if err := a.store.CreateProject(&p); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		existing, err := a.store.GetProject(p.ID)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if existing == nil {
			jsonError(w, "project not found", http.StatusNotFound)
			return
		}
		if err := a.store.UpdateProject(&p); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	jsonResponse(w, p)
}

// DeleteProject removes a project, detaching its keys.
func (a *AdminHandler) DeleteProject(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/projects/")
	if id == "" {
		jsonError(w, "missing project id", http.StatusBadRequest)
		return
	}
	if err := a.store.DeleteProject(id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]string{"status": "success"})
}

// ProjectBudgetRequest assigns keys to a project.
type ProjectBudgetRequest struct {
	ProjectID string   `json:"project_id"`
	KeyIDs    []string `json:"key_ids"`
}

// AssignProjectKeys moves keys into a project (or out of one when ProjectID is
// empty). Reassignment is allowed so a team's keys can be regrouped without
// recreating credentials, which would invalidate every client's config.
func (a *AdminHandler) AssignProjectKeys(w http.ResponseWriter, r *http.Request) {
	var req ProjectBudgetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.ProjectID != "" {
		p, err := a.store.GetProject(req.ProjectID)
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if p == nil {
			jsonError(w, "project not found", http.StatusNotFound)
			return
		}
	}
	moved := 0
	for _, id := range req.KeyIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		key, err := a.store.GetApiKey(id)
		if err != nil || key == nil {
			continue
		}
		// A key with an unlimited personal quota does not become limited by
		// joining a project; the project cap is an additional constraint, not
		// a replacement. Documented so the behaviour is not a surprise.
		target := req.ProjectID
		if _, err := a.store.UpdateApiKey(id, db.ApiKeyPatch{ProjectID: &target}); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		moved++
	}
	jsonResponse(w, map[string]interface{}{"status": "success", "moved": moved})
}

// ResetProjectUsage clears a project's accumulated usage.
//
// It exists because a quota is often a per-period allowance, and an operator
// must be able to start a new period without deleting the project (which would
// detach its keys).
func (a *AdminHandler) ResetProjectUsage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/projects/"), "/reset-usage")
	id = strings.Trim(id, "/")
	if id == "" {
		jsonError(w, "missing project id", http.StatusBadRequest)
		return
	}
	p, err := a.store.GetProject(id)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if p == nil {
		jsonError(w, "project not found", http.StatusNotFound)
		return
	}
	if err := a.store.ResetProjectUsage(r.Context(), id); err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"status":     "success",
		"project_id": id,
		"reset_at":   time.Now().UTC(),
	})
}

// GetProjectSeries returns the project's request volume over time.
func (a *AdminHandler) GetProjectSeries(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/projects/")
	id := strings.TrimSuffix(rest, "/series")
	if id == "" {
		jsonError(w, "missing project id", http.StatusBadRequest)
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 {
		hours = 24
	}
	if hours > 720 {
		hours = 720
	}
	bucketMinutes := 60
	switch {
	case hours <= 6:
		bucketMinutes = 5
	case hours > 48:
		bucketMinutes = 240
	}
	points, err := a.store.ProjectSeries(id, time.Now().Add(-time.Duration(hours)*time.Hour), bucketMinutes)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{
		"window_hours":   hours,
		"bucket_minutes": bucketMinutes,
		"points":         points,
	})
}
