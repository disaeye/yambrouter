package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yambrouter/yambrouter/internal/model"
)

// responsesUpstream returns a minimal completed Responses object.
func responsesUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","created_at":1,"model":"gpt-4o",
			"status":"completed",
			"output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed",
				"content":[{"type":"output_text","text":"ws answer","annotations":[]}]}],
			"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}`)
	}))
}

// TestResponsesWebSocketRoundTrip is the contract of the WS endpoint: a request
// sent as one message is answered over the same socket.
func TestResponsesWebSocketRoundTrip(t *testing.T) {
	upstream := responsesUpstream(t)
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	body := `{"model":"gpt-4o","input":"hello"}`
	if err := conn.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "ws answer") {
		t.Fatalf("the upstream answer should come back over the socket, got %s", got)
	}
	// The payload must stay protocol-shaped so a Responses client can parse it.
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("the response must be valid JSON: %v (%s)", err, got)
	}
	if parsed["status"] != "completed" {
		t.Errorf("status should be completed, got %v", parsed["status"])
	}
}

// TestResponsesWebSocketRejectsMissingModel: the protocol requires a model, and
// saying so directly is clearer than a downstream "no available provider".
func TestResponsesWebSocketRejectsMissingModel(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"input":"no model"}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "model") || !strings.Contains(got, "required") {
		t.Errorf("a missing model should be reported clearly, got %s", got)
	}
}

// TestResponsesWebSocketRejectsNonJSON keeps a malformed frame from reaching the
// pipeline, where the failure would be far less clear.
func TestResponsesWebSocketRejectsNonJSON(t *testing.T) {
	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	if err := conn.Write(ctx, websocket.MessageText, []byte(`not json`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "error") {
		t.Errorf("a malformed frame should produce an error message, got %s", data)
	}
}

// TestResponsesWebSocketEnforcesAuthOnceKeysExist proves the socket is not an
// authentication bypass: as soon as a key exists, an invalid one must be
// rejected exactly as it is over HTTP.
func TestResponsesWebSocketEnforcesAuthOnceKeysExist(t *testing.T) {
	upstream := responsesUpstream(t)
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")
	if err := store.CreateApiKey(&model.ApiKey{
		ID: "k1", Name: "k", Key: "sk-yamb-good", Role: "standard", Status: "active", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// An invalid key must be refused.
	badHdr := http.Header{}
	badHdr.Set("Authorization", "Bearer sk-not-a-key")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: badHdr})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"model":"gpt-4o","input":"hi"}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "Invalid API key") {
		t.Errorf("an invalid key must be rejected over the socket, got %s", data)
	}
	conn.Close(websocket.StatusNormalClosure, "")

	// A valid key must work, with the credential taken from the handshake.
	goodHdr := http.Header{}
	goodHdr.Set("x-api-key", "sk-yamb-good")
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	conn2, _, err := websocket.Dial(ctx2, wsURL, &websocket.DialOptions{HTTPHeader: goodHdr})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn2.Close(websocket.StatusNormalClosure, "")
	if err := conn2.Write(ctx2, websocket.MessageText, []byte(`{"model":"gpt-4o","input":"hi"}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, data2, err := conn2.Read(ctx2)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data2), "ws answer") {
		t.Errorf("a valid handshake key must be accepted, got %s", data2)
	}
}

// TestResponsesWebSocketHandlesMultipleMessages: one socket serves many
// requests, which is the reason to use it instead of one HTTP call per turn.
func TestResponsesWebSocketHandlesMultipleMessages(t *testing.T) {
	upstream := responsesUpstream(t)
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	for i := 0; i < 3; i++ {
		if err := conn.Write(ctx, websocket.MessageText, []byte(`{"model":"gpt-4o","input":"hi"}`)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if !strings.Contains(string(data), "ws answer") {
			t.Fatalf("message %d: unexpected payload %s", i, data)
		}
	}
}

// TestResponsesWebSocketCorrelatesRequestID: a client pipelining requests needs
// to know which reply belongs to which request.
func TestResponsesWebSocketCorrelatesRequestID(t *testing.T) {
	upstream := responsesUpstream(t)
	defer upstream.Close()

	h, store := newTestHandler(t)
	defer h.Close(context.Background())
	defer store.Close()
	seedProvider(t, store, upstream, "openai")

	srv := httptest.NewServer(http.HandlerFunc(h.HandleResponsesWS))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	if err := conn.Write(ctx, websocket.MessageText,
		[]byte(`{"request_id":"abc-123","model":"gpt-4o","input":"hi"}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "abc-123") {
		t.Errorf("the request id must be echoed for correlation, got %s", data)
	}
}
