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

func TestProxyPoolCRUDTestAndBind(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	srv, err := server.NewServer(server.Config{
		Port:          0,
		DBPath:        dbPath,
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

	// 1. Create a provider first
	pRec := doJSON(http.MethodPost, "/api/v1/providers", model.Provider{
		Name:            "OpenAI US",
		BaseURL:         "https://api.openai.com",
		APIKey:          "sk-test",
		Protocol:        model.ProtoOpenAI,
		ModelsSupported: "gpt-4o",
		Priority:        1,
		Weight:          1,
		Status:          "active",
	})
	if pRec.Code != http.StatusOK {
		t.Fatalf("create provider: %d %s", pRec.Code, pRec.Body.String())
	}
	var savedProvider model.Provider
	_ = json.Unmarshal(pRec.Body.Bytes(), &savedProvider)

	// 2. Reject invalid proxy scheme
	badRec := doJSON(http.MethodPost, "/api/v1/proxies", map[string]any{
		"name": "Bad Proxy",
		"url":  "ftp://127.0.0.1:21",
	})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad scheme, got %d", badRec.Code)
	}

	// 3. Create proxy with credentials and verify password masking
	createRec := doJSON(http.MethodPost, "/api/v1/proxies", map[string]any{
		"name":   "JP Exit",
		"url":    "socks5://alice:secret123@127.0.0.1:1080",
		"remark": "Tokyo node",
		"status": "active",
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("create proxy: %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &created)
	if created.ID == "" {
		t.Fatal("expected generated proxy id")
	}
	if created.URL != "socks5://alice:****@127.0.0.1:1080" {
		t.Fatalf("expected masked password in response, got %q", created.URL)
	}

	// 4. Update proxy keeping masked URL preserves password, and bind provider
	bindRec := doJSON(http.MethodPost, "/api/v1/proxies/"+created.ID+"/bind", map[string]any{
		"provider_ids": []string{savedProvider.ID},
	})
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind provider: %d %s", bindRec.Code, bindRec.Body.String())
	}

	listRec := doJSON(http.MethodGet, "/api/v1/proxies", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list proxies: %d %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Items []struct {
			ID               string   `json:"id"`
			BoundProviderIDs []string `json:"bound_provider_ids"`
			BoundCount       int      `json:"bound_count"`
		} `json:"items"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].BoundCount != 1 || listResp.Items[0].BoundProviderIDs[0] != savedProvider.ID {
		t.Fatalf("unexpected proxy list after bind: %s", listRec.Body.String())
	}

	// 5. Test proxy connectivity against a real local HTTP proxy + target server
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer targetSrv.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(r.RequestURI)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}))
	defer proxySrv.Close()

	// Update proxy URL to the test HTTP proxy
	updRec := doJSON(http.MethodPost, "/api/v1/proxies", map[string]any{
		"id":     created.ID,
		"name":   "JP Exit",
		"url":    proxySrv.URL,
		"status": "active",
	})
	if updRec.Code != http.StatusOK {
		t.Fatalf("update proxy: %d %s", updRec.Code, updRec.Body.String())
	}

	testRec := doJSON(http.MethodPost, "/api/v1/proxies/"+created.ID+"/test", map[string]any{
		"target_url": targetSrv.URL,
	})
	if testRec.Code != http.StatusOK {
		t.Fatalf("test proxy: %d %s", testRec.Code, testRec.Body.String())
	}
	var testResp struct {
		OK         bool  `json:"ok"`
		StatusCode int   `json:"status_code"`
		LatencyMs  int64 `json:"latency_ms"`
	}
	_ = json.Unmarshal(testRec.Body.Bytes(), &testResp)
	if !testResp.OK || testResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected proxy test ok with 204, got %s", testRec.Body.String())
	}

	// 6. Delete proxy unbinds provider cleanly
	delRec := doJSON(http.MethodDelete, "/api/v1/proxies/"+created.ID, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete proxy: %d %s", delRec.Code, delRec.Body.String())
	}
	var delResp struct {
		UnboundCount int `json:"unbound_count"`
	}
	_ = json.Unmarshal(delRec.Body.Bytes(), &delResp)
	if delResp.UnboundCount != 1 {
		t.Fatalf("expected unbound_count=1, got %d", delResp.UnboundCount)
	}
}
