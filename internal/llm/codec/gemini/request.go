package gemini

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yambrouter/yambrouter/internal/llm/codec"
	"github.com/yambrouter/yambrouter/internal/llm/ir"
)

// requestKnownFields lists the request fields the codec models.
var requestKnownFields = []string{
	"contents", "systemInstruction", "generationConfig", "tools",
	"toolConfig", "safetySettings", "cachedContent",
}

var contentKnownFields = []string{"role", "parts"}

var partKnownFields = []string{
	"text", "inlineData", "fileData", "functionCall", "functionResponse",
	"executableCode", "codeExecutionResult", "thought", "thoughtSignature",
	"videoMetadata",
}

var generationConfigKnownFields = []string{
	"temperature", "topP", "topK", "maxOutputTokens", "stopSequences",
	"candidateCount", "seed", "responseMimeType", "responseSchema",
	"presencePenalty", "frequencyPenalty", "responseLogprobs", "logprobs",
	"thinkingConfig",
}

var toolGroupKnownFields = []string{
	"functionDeclarations", "googleSearch", "googleSearchRetrieval",
	"codeExecution", "urlContext",
}

// ---- decode: Gemini request -> IR ----

func decodeRequest(body []byte) (*ir.Request, error) {
	fields, err := rawObjectFields(body)
	if err != nil {
		return nil, fmt.Errorf("gemini: parse request: %w", err)
	}

	var w generateContentRequest
	if err := json.Unmarshal(body, &w); err != nil {
		return nil, fmt.Errorf("gemini: parse request: %w", err)
	}

	out := &ir.Request{Stream: false}

	// systemInstruction becomes the IR system block.
	if w.SystemInstruction != nil {
		parts, err := decodeParts(w.SystemInstruction.Parts)
		if err != nil {
			return nil, fmt.Errorf("gemini: systemInstruction: %w", err)
		}
		out.System = parts
	}

	// generationConfig -> generation + reasoning + response format
	if gc := w.GenerationConfig; gc != nil {
		out.Generation.Temperature = gc.Temperature
		out.Generation.TopP = gc.TopP
		out.Generation.TopK = gc.TopK
		out.Generation.MaxOutputTokens = gc.MaxOutputTokens
		out.Generation.Stop = gc.StopSequences
		out.Generation.N = gc.CandidateCount
		out.Generation.Seed = gc.Seed
		out.Generation.PresencePenalty = gc.PresencePenalty
		out.Generation.FrequencyPenalty = gc.FrequencyPenalty
		out.Generation.Logprobs = gc.ResponseLogprobs
		out.Generation.TopLogprobs = gc.Logprobs
		out.Generation.Extra = gc.Extra

		switch gc.ResponseMimeType {
		case "application/json":
			out.ResponseFormat = &ir.ResponseFormat{
				Kind:   "json",
				Schema: gc.ResponseSchema,
			}
			if len(gc.ResponseSchema) > 0 {
				out.ResponseFormat.Kind = "json_schema"
			}
		}

		if gc.ThinkingConfig != nil {
			r := &ir.Reasoning{}
			if gc.ThinkingConfig.IncludeThoughts != nil {
				r.Enabled = *gc.ThinkingConfig.IncludeThoughts
			}
			if gc.ThinkingConfig.ThinkingBudget != nil {
				r.Budget = gc.ThinkingConfig.ThinkingBudget
				r.Enabled = true
			}
			if r.Enabled || r.Budget != nil {
				out.Reasoning = r
			}
		}
	}

	// contents -> messages
	for i, c := range w.Contents {
		parts, err := decodeParts(c.Parts)
		if err != nil {
			return nil, fmt.Errorf("gemini: contents[%d]: %w", i, err)
		}
		out.Messages = append(out.Messages, ir.Message{
			Role:  decodeRole(c.Role),
			Parts: parts,
		})
	}

	// tools -> IR tools (function declarations and server tools)
	for _, g := range w.Tools {
		for _, fd := range g.FunctionDeclarations {
			out.Tools = append(out.Tools, ir.Tool{
				Type:        "function",
				Name:        fd.Name,
				Description: fd.Description,
				Parameters:  fd.Parameters,
			})
		}
		for _, st := range []struct {
			name string
			raw  json.RawMessage
		}{
			{"google_search", g.GoogleSearch},
			{"google_search_retrieval", g.GoogleSearchRetrieval},
			{"code_execution", g.CodeExecution},
			{"url_context", g.URLContext},
		} {
			if len(st.raw) > 0 {
				out.Tools = append(out.Tools, ir.Tool{
					Type: st.name,
					Raw:  mustRaw(toolGroup{}.withOnly(st.name, st.raw)),
				})
			}
		}
	}

	// toolConfig -> tool choice
	if w.ToolConfig != nil && w.ToolConfig.FunctionCallingConfig != nil {
		fc := w.ToolConfig.FunctionCallingConfig
		tc := &ir.ToolChoice{}
		switch fc.Mode {
		case "AUTO":
			tc.Mode = "auto"
		case "NONE":
			tc.Mode = "none"
		case "ANY":
			if len(fc.AllowedFunctionNames) == 1 {
				tc.Mode = "specific"
				tc.Name = fc.AllowedFunctionNames[0]
			} else {
				tc.Mode = "required"
			}
		default:
			tc.Mode = "auto"
		}
		out.ToolChoice = tc
	}

	if len(w.SafetySettings) > 0 {
		out.SafetySettings = w.SafetySettings
	}

	out.Extra = takeFields(fields, requestKnownFields...)
	return out, nil
}

// withOnly builds a toolGroup holding exactly one server tool.
func (toolGroup) withOnly(name string, raw json.RawMessage) map[string]json.RawMessage {
	return map[string]json.RawMessage{nameToWire(name): raw}
}

// nameToWire maps an IR server-tool name onto the Gemini wire key.
func nameToWire(name string) string {
	switch name {
	case "google_search":
		return "googleSearch"
	case "google_search_retrieval":
		return "googleSearchRetrieval"
	case "code_execution":
		return "codeExecution"
	case "url_context":
		return "urlContext"
	default:
		return name
	}
}

// wireToName maps a Gemini wire key onto the IR server-tool name.
func wireToName(key string) string {
	switch key {
	case "googleSearch":
		return "google_search"
	case "googleSearchRetrieval":
		return "google_search_retrieval"
	case "codeExecution":
		return "code_execution"
	case "urlContext":
		return "url_context"
	default:
		return key
	}
}

// decodeRole maps Gemini roles onto IR roles.
func decodeRole(r string) ir.Role {
	switch r {
	case "model":
		return ir.RoleAssistant
	case "user", "":
		return ir.RoleUser
	default:
		return ir.Role(r)
	}
}

// encodeRole maps IR roles onto Gemini roles.
func encodeRole(r ir.Role) string {
	switch r {
	case ir.RoleAssistant, ir.RoleModel:
		return "model"
	default:
		return "user"
	}
}

// decodeParts converts Gemini parts into IR parts.
func decodeParts(parts []part) ([]ir.Part, error) {
	out := make([]ir.Part, 0, len(parts))
	for _, p := range parts {
		converted, err := decodePart(p)
		if err != nil {
			return nil, err
		}
		out = append(out, converted...)
	}
	return out, nil
}

// decodePart converts one Gemini part. A single wire part can yield several IR
// parts (a thought part carrying a function call, for instance).
func decodePart(p part) ([]ir.Part, error) {
	switch {
	case p.InlineData != nil:
		return []ir.Part{{
			Kind: ir.PartImage,
			Image: &ir.Image{
				Source:    "base64",
				MediaType: p.InlineData.MimeType,
				Data:      []byte(p.InlineData.Data),
			},
		}}, nil

	case p.FileData != nil:
		return []ir.Part{{
			Kind: ir.PartImage,
			Image: &ir.Image{
				Source:    "url",
				MediaType: p.FileData.MimeType,
				URL:       p.FileData.FileURI,
			},
		}}, nil

	case p.FunctionCall != nil:
		args := p.FunctionCall.Args
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		return []ir.Part{{
			Kind: ir.PartToolUse,
			ToolUse: &ir.ToolUse{
				ID:        p.FunctionCall.ID,
				Name:      p.FunctionCall.Name,
				Arguments: args,
			},
		}}, nil

	case p.FunctionResponse != nil:
		res := &ir.ToolResult{
			ToolUseID: p.FunctionResponse.ID,
			IsError:   false,
		}
		// The response object carries the tool output; extract text when the
		// shape is the conventional {"output": "..."} or {"content": "..."}.
		if text := extractResponseText(p.FunctionResponse.Response); text != "" {
			res.Parts = []ir.Part{{Kind: ir.PartText, Text: text}}
		} else if len(p.FunctionResponse.Response) > 0 {
			res.Parts = []ir.Part{{Kind: ir.PartText, Text: string(p.FunctionResponse.Response)}}
		}
		for _, inner := range p.FunctionResponse.Parts {
			conv, err := decodePart(inner)
			if err == nil {
				res.Parts = append(res.Parts, conv...)
			}
		}
		return []ir.Part{{
			Kind:       ir.PartToolResult,
			ToolResult: res,
			// Preserve the tool name; the IR has no dedicated slot, so it
			// rides in Extra for the return trip.
			Extra: map[string]json.RawMessage{"function_name": mustRaw(p.FunctionResponse.Name)},
		}}, nil

	case p.ExecutableCode != nil:
		return []ir.Part{{
			Kind: ir.PartUnknown,
			Raw:  mustRaw(p),
		}}, nil

	case p.CodeExecutionResult != nil:
		return []ir.Part{{
			Kind: ir.PartUnknown,
			Raw:  mustRaw(p),
		}}, nil

	default:
		// Text (possibly a thought).
		if p.Thought {
			return []ir.Part{{
				Kind: ir.PartThinking,
				Thinking: &ir.Thinking{
					Text:      p.Text,
					Signature: p.ThoughtSignature,
				},
			}}, nil
		}
		return []ir.Part{{Kind: ir.PartText, Text: p.Text}}, nil
	}
}

// extractResponseText pulls a text payload out of a function response object.
func extractResponseText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, key := range []string{"output", "content", "text", "result"} {
		if v, ok := m[key]; ok {
			var s string
			if json.Unmarshal(v, &s) == nil {
				return s
			}
		}
	}
	return ""
}

// ---- encode: IR -> Gemini request ----

func encodeRequest(req *ir.Request, opt codec.EncodeOptions) ([]byte, error) {
	w := generateContentRequest{}

	// systemInstruction: Gemini has a native slot; nothing is lost here.
	if len(req.System) > 0 {
		sysParts, dropped := encodeParts(req.System, opt, ir.FormatGeminiContents)
		for _, d := range dropped {
			opt.Losses.Addf(ir.LossDropped, "system."+d, "request.system",
				"target systemInstruction limited", ir.FormatAnthropicMessages, ir.FormatGeminiContents)
		}
		if len(sysParts) > 0 {
			w.SystemInstruction = &content{Parts: sysParts}
		}
	}

	// contents
	for i, m := range req.Messages {
		parts, dropped := encodeParts(m.Parts, opt, ir.FormatGeminiContents)
		for _, d := range dropped {
			opt.Losses.Addf(ir.LossDropped, "message."+d, fmt.Sprintf("messages[%d]", i),
				"unsupported part", ir.FormatAnthropicMessages, ir.FormatGeminiContents)
		}
		if len(parts) == 0 {
			continue
		}
		w.Contents = append(w.Contents, content{
			Role:  encodeRole(m.Role),
			Parts: parts,
		})
	}

	// generationConfig
	gc := &generationConfig{
		Temperature:      req.Generation.Temperature,
		TopP:             req.Generation.TopP,
		TopK:             req.Generation.TopK,
		MaxOutputTokens:  req.Generation.MaxOutputTokens,
		StopSequences:    req.Generation.Stop,
		CandidateCount:   req.Generation.N,
		Seed:             req.Generation.Seed,
		PresencePenalty:  req.Generation.PresencePenalty,
		FrequencyPenalty: req.Generation.FrequencyPenalty,
		ResponseLogprobs: req.Generation.Logprobs,
		Logprobs:         req.Generation.TopLogprobs,
		Extra:            req.Generation.Extra,
	}
	if req.ResponseFormat != nil {
		switch req.ResponseFormat.Kind {
		case "json", "json_schema":
			gc.ResponseMimeType = "application/json"
			if len(req.ResponseFormat.Schema) > 0 {
				gc.ResponseSchema = req.ResponseFormat.Schema
			}
		}
	}
	if req.Reasoning != nil && req.Reasoning.Enabled {
		tc := &thinkingConfig{}
		include := true
		tc.IncludeThoughts = &include
		if req.Reasoning.Budget != nil {
			tc.ThinkingBudget = req.Reasoning.Budget
		} else if req.Reasoning.Effort != "" {
			// Map a normalized effort level onto an approximate budget.
			b := budgetForEffort(req.Reasoning.Effort)
			tc.ThinkingBudget = &b
			opt.Losses.Addf(ir.LossDowngraded, "reasoning.effort", "request.reasoning.effort",
				"mapped to thinkingBudget", ir.FormatOpenAIChat, ir.FormatGeminiContents)
		}
		gc.ThinkingConfig = tc
	}
	w.GenerationConfig = gc

	// tools
	w.Tools = encodeTools(req.Tools)

	// toolConfig
	if req.ToolChoice != nil {
		fc := &functionCallingConfig{}
		switch req.ToolChoice.Mode {
		case "auto":
			fc.Mode = "AUTO"
		case "none":
			fc.Mode = "NONE"
		case "required":
			fc.Mode = "ANY"
		case "specific":
			fc.Mode = "ANY"
			fc.AllowedFunctionNames = []string{req.ToolChoice.Name}
		default:
			fc.Mode = "AUTO"
		}
		w.ToolConfig = &toolConfig{FunctionCallingConfig: fc}
		if req.ToolChoice.DisableParallel != nil {
			opt.Losses.Addf(ir.LossDropped, "tool_choice.disable_parallel", "request.tool_choice",
				"target has no parallel toggle", ir.FormatAnthropicMessages, ir.FormatGeminiContents)
		}
	}

	if len(req.SafetySettings) > 0 {
		w.SafetySettings = req.SafetySettings
	}
	if req.PromptCacheKey != "" {
		// Gemini caches via an explicit cachedContent resource, not a key.
		opt.Losses.Addf(ir.LossDowngraded, "prompt_cache_key", "request.prompt_cache_key",
			"target uses cachedContent resources", ir.FormatOpenAIChat, ir.FormatGeminiContents)
	}
	if len(req.BetaFeatures) > 0 {
		opt.Losses.Addf(ir.LossDropped, "beta_features", "request.beta_features",
			"target has no beta header", ir.FormatAnthropicMessages, ir.FormatGeminiContents)
	}
	recordUnsupportedGeneration(req, opt)

	return marshalWithExtra(w, req.Extra)
}

// encodeParts converts IR parts into Gemini parts, returning the list of
// unsupported part kinds.
func encodeParts(parts []ir.Part, opt codec.EncodeOptions, to ir.APIFormat) ([]part, []string) {
	out := make([]part, 0, len(parts))
	var dropped []string

	for _, p := range parts {
		switch p.Kind {
		case ir.PartText:
			out = append(out, part{Text: p.Text})

		case ir.PartRefusal:
			// Gemini has no refusal part; text is the closest carrier.
			opt.Losses.Addf(ir.LossDowngraded, "part.refusal", "parts[]",
				"rendered as text", ir.FormatOpenAIChat, ir.FormatGeminiContents)
			out = append(out, part{Text: p.Text})

		case ir.PartThinking:
			if p.Thinking == nil {
				continue
			}
			out = append(out, part{
				Text:             p.Thinking.Text,
				Thought:          true,
				ThoughtSignature: p.Thinking.Signature,
			})

		case ir.PartImage:
			if p.Image == nil {
				continue
			}
			if p.Image.Source == "url" && p.Image.URL != "" {
				out = append(out, part{FileData: &fileData{
					MimeType: p.Image.MediaType,
					FileURI:  p.Image.URL,
				}})
				continue
			}
			out = append(out, part{InlineData: &blob{
				MimeType: defaultMime(p.Image.MediaType),
				Data:     string(p.Image.Data),
			}})

		case ir.PartToolUse:
			if p.ToolUse == nil {
				continue
			}
			args := p.ToolUse.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			fc := &functionCall{Name: p.ToolUse.Name, Args: args}
			if p.ToolUse.ID != "" {
				fc.ID = p.ToolUse.ID
			}
			out = append(out, part{FunctionCall: fc})

		case ir.PartToolResult:
			if p.ToolResult == nil {
				continue
			}
			resp := p.ToolResult
			// Gemini identifies the function by name, not by call id, so the
			// name preserved in Extra is used when available.
			name := ""
			if v, ok := p.Extra["function_name"]; ok {
				_ = json.Unmarshal(v, &name)
			}
			payload := json.RawMessage(`{}`)
			if text := flattenText(resp.Parts); text != "" {
				payload = mustRaw(map[string]any{"output": text})
			}
			fr := &functionResponse{Name: name, Response: payload}
			if resp.ToolUseID != "" {
				fr.ID = resp.ToolUseID
			}
			out = append(out, part{FunctionResponse: fr})
			if name == "" {
				opt.Losses.Addf(ir.LossDowngraded, "tool_result.name", "parts[]",
					"target identifies tool results by function name", ir.FormatOpenAIChat, to)
			}

		case ir.PartUnknown:
			if len(p.Raw) > 0 {
				var pp part
				if err := json.Unmarshal(p.Raw, &pp); err == nil {
					out = append(out, pp)
					continue
				}
			}
			dropped = append(dropped, "unknown")

		default:
			dropped = append(dropped, string(p.Kind))
		}
	}
	return out, dropped
}

// encodeTools renders IR tools in Gemini's grouped shape.
func encodeTools(tools []ir.Tool) []toolGroup {
	var group toolGroup
	var serverGroups []toolGroup

	for _, t := range tools {
		if t.Type == "function" || t.Type == "" {
			params := t.Parameters
			if len(params) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			group.FunctionDeclarations = append(group.FunctionDeclarations, functionDeclaration{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  params,
			})
			continue
		}
		// Server tools: rebuild the raw group from the preserved definition.
		var raw map[string]json.RawMessage
		if len(t.Raw) > 0 {
			_ = json.Unmarshal(t.Raw, &raw)
		}
		wireKey := nameToWire(t.Type)
		if raw == nil {
			if v, ok := raw[wireKey]; ok {
				raw = map[string]json.RawMessage{wireKey: v}
			}
		}
		if raw == nil {
			raw = map[string]json.RawMessage{wireKey: json.RawMessage(`{}`)}
		}
		var g toolGroup
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &g)
		serverGroups = append(serverGroups, g)
	}

	var out []toolGroup
	if len(group.FunctionDeclarations) > 0 {
		out = append(out, group)
	}
	out = append(out, serverGroups...)
	return out
}

// flattenText joins the text of a part list.
func flattenText(parts []ir.Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Kind == ir.PartText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func defaultMime(m string) string {
	if m == "" {
		return "image/png"
	}
	return m
}

// budgetForEffort maps a normalized effort level onto a token budget.
func budgetForEffort(effort string) int {
	switch effort {
	case "minimal":
		return 512
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 24576
	case "xhigh", "max":
		return 32768
	default:
		return 8192
	}
}

// recordUnsupportedGeneration records losses for fields Gemini cannot carry.
func recordUnsupportedGeneration(req *ir.Request, opt codec.EncodeOptions) {
	g := req.Generation
	add := func(field, note string) {
		opt.Losses.Addf(ir.LossDropped, field, "request."+field,
			note, ir.FormatOpenAIChat, ir.FormatGeminiContents)
	}
	if g.LogitBias != nil {
		add("generation.logit_bias", "target has no logit bias")
	}
	if g.ParallelToolCalls != nil {
		add("generation.parallel_tool_calls", "target has no parallel toggle")
	}
	if g.ServiceTier != "" {
		add("generation.service_tier", "target has no service tier")
	}
	if g.Verbosity != "" {
		add("generation.verbosity", "target has no verbosity")
	}
	if req.User != "" {
		add("user", "target has no user field")
	}
	if len(req.Metadata) > 0 {
		add("metadata", "target has no metadata field")
	}
}

func rawObjectFields(body []byte) (map[string]json.RawMessage, error) {
	if len(body) == 0 {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}
