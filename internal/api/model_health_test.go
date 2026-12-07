package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/server"
)

func TestModelAvailabilityInferenceProbe(t *testing.T) {
	var seenUpstreamModel string
	okUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenUpstreamModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-probe","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hi"}}]}`))
	}))
	defer okUpstream.Close()

	missingModelUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`))
	}))
	defer missingModelUpstream.Close()

	srv, err := server.NewServer(server.Config{
		Port:          0,
		DBPath:        filepath.Join(t.TempDir(), "probe.db"),
		AdminToken:    "tok",
		ProbeInterval: -1,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown(t.Context())
	mux := srv.Handler()

	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("X-Admin-Token", "tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Create 2 providers: p1 redirects claude-sonnet-4 -> anthropic/claude-3.7-sonnet, p2 fails 404.
	p1Rec := doJSON(http.MethodPost, "/api/v1/providers", model.Provider{
		Name:            "OK Relay",
		BaseURL:         okUpstream.URL,
		APIKey:          "sk-ok",
		Protocol:        model.ProtoOpenAI,
		ModelsSupported: "claude-sonnet-4",
		Priority:        1,
		Weight:          1,
		Status:          "active",
		Meta: &model.ProviderMeta{
			ModelRedirects: map[string]string{
				"claude-sonnet-4": "anthropic/claude-3.7-sonnet",
			},
		},
	})
	if p1Rec.Code != http.StatusOK {
		t.Fatalf("save p1: %d %s", p1Rec.Code, p1Rec.Body.String())
	}

	p2Rec := doJSON(http.MethodPost, "/api/v1/providers", model.Provider{
		Name:            "Missing Model Relay",
		BaseURL:         missingModelUpstream.URL,
		APIKey:          "sk-miss",
		Protocol:        model.ProtoOpenAI,
		ModelsSupported: "claude-sonnet-4",
		Priority:        2,
		Weight:          1,
		Status:          "active",
	})
	if p2Rec.Code != http.StatusOK {
		t.Fatalf("save p2: %d %s", p2Rec.Code, p2Rec.Body.String())
	}

	// Probe model across all matching active providers
	probeRec := doJSON(http.MethodPost, "/api/v1/health/probe-models", map[string]any{
		"model": "claude-sonnet-4",
	})
	if probeRec.Code != http.StatusOK {
		t.Fatalf("probe-models: %d %s", probeRec.Code, probeRec.Body.String())
	}
	var probeResp struct {
		Items []struct {
			ProviderName string `json:"provider_name"`
			Model        string `json:"model"`
			TargetModel  string `json:"target_model"`
			State        string `json:"state"`
			StatusCode   int    `json:"status_code"`
		} `json:"items"`
		Summary struct {
			Total     int `json:"total"`
			Available int `json:"available"`
			Failed    int `json:"failed"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(probeRec.Body.Bytes(), &probeResp)
	if probeResp.Summary.Total != 2 || probeResp.Summary.Available != 1 || probeResp.Summary.Failed != 1 {
		t.Fatalf("unexpected probe summary: %s", probeRec.Body.String())
	}
	if seenUpstreamModel != "anthropic/claude-3.7-sonnet" {
		t.Fatalf("expected redirected upstream model, got %q", seenUpstreamModel)
	}

	// Verify GET /api/v1/health/models returns both records
	getRec := doJSON(http.MethodGet, "/api/v1/health/models", nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get health/models: %d %s", getRec.Code, getRec.Body.String())
	}
	if !bytes.Contains(getRec.Body.Bytes(), []byte(`"model_not_found"`)) || !bytes.Contains(getRec.Body.Bytes(), []byte(`"available"`)) {
		t.Fatalf("expected both available and model_not_found in health/models: %s", getRec.Body.String())
	}
}
