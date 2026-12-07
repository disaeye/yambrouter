package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
	"github.com/yambrouter/yambrouter/internal/model"
	"github.com/yambrouter/yambrouter/internal/resilience"
	"github.com/yambrouter/yambrouter/internal/router"
)

// ProbeModel performs a real minimal inference request against (p, requestedModel)
// using the provider's configured protocol, model redirects, credentials, and
// outbound proxy, recording the observed availability and latency.
func (h *Handler) ProbeModel(ctx context.Context, p model.Provider, requestedModel string) resilience.ModelHealthRecord {
	now := time.Now()
	upstreamModel := router.ResolveProviderModel(p, requestedModel)
	rec := resilience.ModelHealthRecord{
		ProviderID:   p.ID,
		ProviderName: p.Name,
		Model:        requestedModel,
		TargetModel:  upstreamModel,
		State:        resilience.ModelUnavailable,
		ProbedAt:     now,
		Mode:         "inference",
	}

	// Pick the preferred wire protocol for this (provider, model) pair.
	endpoints := endpointsForProvider(p)
	format := ir.FormatOpenAIChat
	var customPath string
	if preferred := preferredFormatsFor(p, requestedModel); len(preferred) > 0 {
		format = preferred[0]
	} else if preferred := preferredFormatsFor(p, upstreamModel); len(preferred) > 0 {
		format = preferred[0]
	} else if len(endpoints) > 0 {
		format = endpoints[0].Format
		customPath = endpoints[0].Path
	}
	for _, ep := range endpoints {
		if ep.Format == format && ep.Path != "" {
			customPath = ep.Path
			break
		}
	}
	rec.APIFormat = string(format)

	outCodec, ok := h.codecs.For(format)
	if !ok {
		rec.Error = "unsupported protocol: " + string(format)
		h.recordModelHealth(rec)
		return rec
	}

	maxTok := 16
	irReq := &ir.Request{
		Model: upstreamModel,
		Messages: []ir.Message{{
			Role:  ir.RoleUser,
			Parts: []ir.Part{{Kind: ir.PartText, Text: "hi"}},
		}},
		Generation: ir.Generation{
			MaxOutputTokens: &maxTok,
		},
		Stream: false,
	}

	var losses ir.LossSet
	body, err := outCodec.EncodeRequest(irReq, codec.EncodeOptions{Losses: &losses})
	if err != nil {
		rec.Error = "encode probe request: " + err.Error()
		h.recordModelHealth(rec)
		return rec
	}

	path := customPath
	if path == "" {
		if pb, ok := outCodec.(codec.PathBuilder); ok {
			if built, bErr := pb.BuildPath(irReq, codec.OpGenerate); bErr == nil {
				path = built
			}
		}
	}
	if path == "" {
		switch format {
		case ir.FormatAnthropicMessages:
			path = "/v1/messages"
		case ir.FormatOpenAIResponses:
			path = "/v1/responses"
		default:
			path = "/v1/chat/completions"
		}
	}

	targetURL, err := buildUpstreamURL(&p, path, format)
	if err != nil {
		rec.Error = err.Error()
		h.recordModelHealth(rec)
		return rec
	}

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		rec.Error = err.Error()
		h.recordModelHealth(rec)
		return rec
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	driver.Get(p.Driver).ApplyHeaders(&p, &req.Header)
	if p.Meta != nil {
		for k, v := range p.Meta.CustomHeaders {
			req.Header.Set(k, v)
		}
	}

	start := time.Now()
	resp, err := h.transports.ProbeClient(&p).Do(req)
	rec.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		rec.Error = err.Error()
		h.recordModelHealth(rec)
		return rec
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	rec.StatusCode = resp.StatusCode

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		rec.State = resilience.ModelAvailable
		rec.Error = ""
		h.recordModelHealth(rec)
		return rec
	}

	snippet := strings.TrimSpace(string(respBody))
	if len(snippet) > 220 {
		snippet = snippet[:220] + "..."
	}
	rec.Error = snippet
	rec.State = classifyModelProbeError(resp.StatusCode, string(respBody))
	h.recordModelHealth(rec)
	return rec
}

func (h *Handler) recordModelHealth(rec resilience.ModelHealthRecord) {
	if h.modelHealth != nil {
		h.modelHealth.Record(rec)
	}
}

func classifyModelProbeError(status int, body string) resilience.ModelAvailabilityState {
	typ, _ := codec.ClassifyByStatus(status, body)
	switch typ {
	case "rate_limit":
		return resilience.ModelRateLimited
	case "quota":
		return resilience.ModelQuotaExhausted
	case "auth":
		return resilience.ModelAuthError
	case "model_not_found":
		return resilience.ModelNotFound
	default:
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return resilience.ModelAuthError
		}
		if status == http.StatusNotFound || codec.IsModelNotFoundMessage(body) {
			return resilience.ModelNotFound
		}
		if status == http.StatusTooManyRequests {
			return resilience.ModelRateLimited
		}
		return resilience.ModelUnavailable
	}
}
