package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
	"github.com/yambrouter/yambrouter/internal/session"
)

func TestExportDecisionLogsCSVAndJSON(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()

	// Seed one decision log
	entry := &model.DecisionLog{
		ID:                "log-export-1",
		APIKeyID:          "key-1",
		SessionID:         "sess-1",
		ClientIP:          "127.0.0.1",
		ModelRequested:    "claude-3-7-sonnet",
		ModelResolved:     "claude-3-7-sonnet",
		FinalProviderID:   "p-1",
		FinalProviderName: "Anthropic Main",
		DecisionChain:     []model.DecisionStep{{Step: 1, ProviderID: "p-1", Action: "dispatch"}},
		PromptTokens:      100,
		CompletionTokens:  50,
		CachedTokens:      20,
		LatencyMs:         150,
		StatusCode:        200,
		CreatedAt:         time.Now(),
	}
	if err := store.SaveDecisionLog(entry); err != nil {
		t.Fatalf("save log: %v", err)
	}

	sessions := session.NewStore(time.Minute)
	cb := resilience.NewCircuitBreaker(3, time.Second)
	dispatcher := router.NewDispatcher(store, sessions, cb)
	adminHandler := NewAdminHandler(store, sessions, cb, dispatcher)

	// Test CSV export
	reqCSV := httptest.NewRequest(http.MethodGet, "/api/v1/logs/export?format=csv", nil)
	recCSV := httptest.NewRecorder()
	adminHandler.ExportDecisionLogs(recCSV, reqCSV)

	if recCSV.Code != http.StatusOK {
		t.Fatalf("csv export status = %d", recCSV.Code)
	}
	if ct := recCSV.Header().Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("csv content-type = %s", ct)
	}
	csvBody := recCSV.Body.String()
	if !strings.Contains(csvBody, "log-export-1") || !strings.Contains(csvBody, "Anthropic Main") {
		t.Fatalf("csv body missing log details: %s", csvBody)
	}

	// Test JSON export
	reqJSON := httptest.NewRequest(http.MethodGet, "/api/v1/logs/export?format=json", nil)
	recJSON := httptest.NewRecorder()
	adminHandler.ExportDecisionLogs(recJSON, reqJSON)

	if recJSON.Code != http.StatusOK {
		t.Fatalf("json export status = %d", recJSON.Code)
	}
	var logs []model.DecisionLog
	if err := json.Unmarshal(recJSON.Body.Bytes(), &logs); err != nil {
		t.Fatalf("unmarshal json export: %v", err)
	}
	if len(logs) != 1 || logs[0].ID != "log-export-1" {
		t.Fatalf("unexpected logs exported: %+v", logs)
	}
}
