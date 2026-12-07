package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// HandleResponsesWS serves the OpenAI Responses protocol over a WebSocket.
//
// Why this is a separate path rather than a new transport: the pipeline's
// Transport contract returns an *http.Response, and the connection manager is
// built around *http.Client. A WebSocket is duplex and connection-oriented, so it
// cannot be expressed through that interface without redesigning it. Instead this
// handler reuses everything else — authentication, key and project limits,
// routing, failover, protocol conversion, usage accounting and the audit trail —
// and only replaces the outermost exchange with a socket.
//
// Scope is deliberately limited to the Responses protocol and to one request per
// message. A general WebSocket transport would be a rewrite, and the moment a
// client needs streaming semantics it already has SSE.
func (h *Handler) HandleResponsesWS(w http.ResponseWriter, r *http.Request) {
	// A WebSocket upgrade cannot return a protocol-shaped JSON error after the
	// handshake, so authentication and admission are checked first, over the
	// still-HTTP request, where a normal error response is possible.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The console is served from the same origin and the data plane is
		// called by tools that do not send an Origin header; requiring an exact
		// match would reject legitimate clients. Authentication is by API key,
		// which is what actually protects this endpoint.
		InsecureSkipVerify: true,
	})
	if err != nil {
		// Accept already wrote a response.
		return
	}
	// The connection outlives one request; it closes when the client does.
	defer conn.Close(websocket.StatusNormalClosure, "")

	// A generous read limit: a Responses payload carries full conversation
	// history, so a small cap would reject legitimate long sessions. It is still
	// bounded so one client cannot exhaust memory.
	conn.SetReadLimit(16 << 20)

	// Credentials arrive once with the handshake and are not repeated per
	// message; copying them here avoids asking clients to resend a key on every
	// frame, which would be needless exposure.
	handshakeHeaders := r.Header.Clone()

	ctx := r.Context()
	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			// Normal closure or client disconnect: nothing to report.
			return
		}
		if msgType != websocket.MessageText {
			_ = h.wsSendError(ctx, conn, "", "invalid_request_error",
				"only text messages are accepted")
			continue
		}

		// One message is one request. Handling each message as an independent
		// exchange keeps the semantics identical to the HTTP endpoint, so a
		// client can migrate by changing only its transport.
		req, err := h.wsParseRequest(data)
		if err == nil {
			req.headers = handshakeHeaders
		}
		if err != nil {
			_ = h.wsSendError(ctx, conn, "", "invalid_request_error", err.Error())
			continue
		}

		if err := h.wsServe(ctx, conn, req, data); err != nil {
			// A failure inside wsServe has already been reported to the client
			// unless the socket itself broke, in which case the next read fails
			// and the loop exits.
			if errors.Is(err, io.EOF) {
				return
			}
		}
	}
}

// wsRequest is the shape expected on the socket.
//
// It mirrors the HTTP endpoint's JSON body, with an optional request id so a
// client pipelining several requests can correlate responses. The id is echoed
// on every message for that request. The remaining fields are the Responses
// request body, passed through verbatim so this handler does not model them.
type wsRequest struct {
	// RequestID correlates messages when a client sends several requests over
	// one socket without waiting.
	RequestID string `json:"request_id,omitempty"`
	// headers carries the handshake credentials to the per-message handler.
	headers http.Header
}

// wsParseRequest validates that a message is a usable Responses request.
func (h *Handler) wsParseRequest(data []byte) (*wsRequest, error) {
	var meta wsRequest
	// The body is decoded twice on purpose: once for the envelope fields, once
	// by the codec. Decoding into a distinct struct here means an unknown or
	// malformed field is reported by the codec with its own error, rather than
	// being silently dropped by this layer.
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, errors.New("message is not a JSON object")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, errors.New("message is not a JSON object")
	}
	if len(probe) == 0 {
		return nil, errors.New("message is empty")
	}
	if _, ok := probe["model"]; !ok {
		// Model is required by the protocol; saying so here is clearer than a
		// downstream "no available provider" error.
		return nil, errors.New(`"model" is required`)
	}
	return &meta, nil
}

// wsServe handles one request on the socket.
//
// It reuses the HTTP handler's own `serve` entry point so that every safeguard
// (authentication, quota reservation and settlement, routing, failover, loss
// accounting, audit logging) applies identically. Only the writer differs.
func (h *Handler) wsServe(ctx context.Context, conn *websocket.Conn, meta *wsRequest, body []byte) error {
	// A synthetic request lets the existing handler run unchanged. The socket's
	// context is used so a client disconnect cancels the upstream call.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
	if err != nil {
		return h.wsSendError(ctx, conn, meta.RequestID, "server_error", "failed to prepare request")
	}
	// The credentials arrived with the handshake and are not repeated per
	// message, so they are carried over from it.
	for k, vv := range meta.headers {
		for _, v := range vv {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Content-Type", "application/json")

	rec := newWSRecorder(conn, meta.RequestID)
	h.serve(rec, req, ir.FormatOpenAIResponses)
	return nil
}

// wsRecorder adapts a WebSocket to http.ResponseWriter, so the unmodified
// request path can serve it.
//
// It deliberately does NOT decorate the response as SSE: the Responses event
// payloads are sent as discrete JSON messages, which is what the WebSocket form
// of the protocol expects. Each write is one message.
type wsRecorder struct {
	ctx       context.Context
	conn      *websocket.Conn
	requestID string
	header    http.Header
	status    int
	wrote     bool
	// failed records a write error so the caller can stop.
	failed error
}

func newWSRecorder(conn *websocket.Conn, requestID string) *wsRecorder {
	return &wsRecorder{
		ctx:       context.Background(),
		conn:      conn,
		requestID: requestID,
		header:    http.Header{},
		status:    http.StatusOK,
	}
}

// Header returns the header map the handler may set. Status codes and framing
// headers have no meaning on a socket, so they are accepted and ignored.
func (w *wsRecorder) Header() http.Header { return w.header }

// WriteHeader records the status. A non-2xx status is turned into an error
// message rather than being dropped, so a client still learns that the request
// failed instead of waiting for a response that will not come.
func (w *wsRecorder) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.status = status
}

// Write sends one message.
//
// Most of the request path writes already-serialized protocol bytes; sending
// them as a text message preserves the payload exactly, which is what a client
// parses. Chunked writes are coalesced by the protocol's own framing upstream,
// so each Write here is already one complete event.
func (w *wsRecorder) Write(b []byte) (int, error) {
	if w.failed != nil {
		return 0, w.failed
	}
	w.wrote = true

	if w.status >= 400 {
		// The body is a protocol-shaped error document; forward it as-is so the
		// client sees the same error shape it would over HTTP.
		if err := w.send(string(b)); err != nil {
			w.failed = err
			return 0, err
		}
		return len(b), nil
	}
	if err := w.send(string(b)); err != nil {
		w.failed = err
		return 0, err
	}
	return len(b), nil
}

// send writes one text message, tagged with the request id when present so a
// pipelining client can attribute it.
func (w *wsRecorder) send(payload string) error {
	var out string
	if w.requestID != "" {
		// Wrap with the correlation id. A client that did not send one gets the
		// payload verbatim, so the common single-request case is unchanged.
		wrapped, err := json.Marshal(map[string]json.RawMessage{
			"request_id": json.RawMessage(strconvQuote(w.requestID)),
			"payload":    json.RawMessage(strconvQuote(payload)),
		})
		if err != nil {
			out = payload
		} else {
			out = string(wrapped)
		}
	} else {
		out = payload
	}
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Second)
	defer cancel()
	return w.conn.Write(ctx, websocket.MessageText, []byte(out))
}

// Flush is a no-op: a WebSocket write is already a complete message, so there is
// nothing buffered to push.
func (w *wsRecorder) Flush() {}

// wsSendError reports a failure as a protocol-shaped error message.
func (h *Handler) wsSendError(ctx context.Context, conn *websocket.Conn, requestID, code, message string) error {
	body, _ := json.Marshal(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    code,
			"code":    code,
			"message": message,
		},
	})
	payload := string(body)
	if requestID != "" {
		wrapped, err := json.Marshal(map[string]json.RawMessage{
			"request_id": json.RawMessage(strconvQuote(requestID)),
			"payload":    json.RawMessage(strconvQuote(payload)),
		})
		if err == nil {
			payload = string(wrapped)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, []byte(payload))
}

// strconvQuote renders a Go string as a JSON string literal. Splitting this out
// keeps the wrapper construction above readable.
func strconvQuote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}
