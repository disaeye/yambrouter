package importer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yambrouter/yambrouter/internal/model"
)

// ImportResult reports imported entities and unrecognized schema gaps.
type ImportResult struct {
	SourceFormat   string           `json:"source_format"` // "cc_switch", "new_api", "litellm", "cch", "generic"
	ImportedCount  int              `json:"imported_count"`
	Providers      []model.Provider `json:"providers"`
	DetectedGaps   []SchemaGap      `json:"detected_gaps"` // Fields found in source but missing in yambrouter
	RawJSONPreview string           `json:"raw_json_preview,omitempty"`
}

// SchemaGap describes a feature/field available in other routers but missing in YambRouter.
type SchemaGap struct {
	Field       string `json:"field"`
	Source      string `json:"source"`
	ValueSample string `json:"value_sample"`
	Description string `json:"description"`
}

// LiveFetchRequest defines the credentials to connect and fetch providers from remote instances.
type LiveFetchRequest struct {
	SourceType string `json:"source_type"` // "cch", "new_api", "one_api", "litellm", "generic"
	Endpoint   string `json:"endpoint"`    // e.g. "http://192.168.1.100:13500" or "https://api.example.com"
	SourceURL  string `json:"source_url"`  // alias for Endpoint
	Token      string `json:"token"`       // Admin API Key / Session Token
	APIKey     string `json:"api_key"`     // alias for Token
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
}

// LiveFetchResponse returns the discovered providers ready for interactive user selection.
type LiveFetchResponse struct {
	SourceType      string           `json:"source_type"`
	DiscoveredCount int              `json:"discovered_count"`
	Providers       []model.Provider `json:"providers"`
	DetectedGaps    []SchemaGap      `json:"detected_gaps"`
}

// FetchRemoteProviders connects to remote instance API and parses available providers.
func FetchRemoteProviders(req LiveFetchRequest) (*LiveFetchResponse, error) {
	rawURL := req.Endpoint
	if rawURL == "" {
		rawURL = req.SourceURL
	}
	endpoint := strings.TrimRight(rawURL, "/")
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "http://" + endpoint
	}
	token := req.Token
	if token == "" {
		token = req.APIKey
	}

	client := &http.Client{Timeout: 10 * time.Second}

	var targetURL string
	var reqHeaders = make(map[string]string)

	switch strings.ToLower(req.SourceType) {
	case "new_api", "newapi", "one_api", "oneapi":
		targetURL = fmt.Sprintf("%s/api/channel/?p=0&page_size=200", endpoint)
		if token != "" {
			reqHeaders["Authorization"] = token
		}
	case "litellm":
		targetURL = fmt.Sprintf("%s/model/info", endpoint)
		if token != "" {
			reqHeaders["Authorization"] = "Bearer " + token
		}
	case "cch", "claude_code_hub":
		// Try OpenAPI Hono v1 route first, fallback to resources/providers or root
		targetURL = fmt.Sprintf("%s/api/v1/resources/providers", endpoint)
		if token != "" {
			reqHeaders["Authorization"] = "Bearer " + token
			reqHeaders["Cookie"] = "cch_session=" + token + "; session=" + token
		}
	default:
		targetURL = fmt.Sprintf("%s/api/v1/providers", endpoint)
		if token != "" {
			reqHeaders["Authorization"] = "Bearer " + token
		}
	}
	httpReq, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	for k, v := range reqHeaders {
		httpReq.Header.Set(k, v)
	}

	resp, err := client.Do(httpReq)
	if err != nil || (resp != nil && resp.StatusCode == 404 && strings.Contains(targetURL, "resources/providers")) {
		// Fallback for older CCH versions
		fallbackURL := fmt.Sprintf("%s/api/v1/providers", endpoint)
		fallbackReq, fErr := http.NewRequest(http.MethodGet, fallbackURL, nil)
		if fErr == nil {
			for k, v := range reqHeaders {
				fallbackReq.Header.Set(k, v)
			}
			if fResp, fDoErr := client.Do(fallbackReq); fDoErr == nil && fResp.StatusCode < 400 {
				if resp != nil && resp.Body != nil {
					_ = resp.Body.Close()
				}
				resp = fResp
				targetURL = fallbackURL
			}
		}
	}
	if err != nil && resp == nil {
		return nil, fmt.Errorf("connection to %s failed: %w", targetURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("remote API (%s) returned status %d: %s", targetURL, resp.StatusCode, string(body))
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	importRes, err := ParseAndImport(bodyBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse remote provider data: %w", err)
	}

	return &LiveFetchResponse{
		SourceType:      req.SourceType,
		DiscoveredCount: len(importRes.Providers),
		Providers:       importRes.Providers,
		DetectedGaps:    importRes.DetectedGaps,
	}, nil
}

// ParseAndImport auto-detects payload format and converts to YambRouter providers while logging schema gaps.
func ParseAndImport(data []byte) (*ImportResult, error) {
	var raw interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid json payload: %w", err)
	}

	result := &ImportResult{
		Providers:    make([]model.Provider, 0),
		DetectedGaps: make([]SchemaGap, 0),
	}

	switch val := raw.(type) {
	case []interface{}:
		// List of items (e.g. New-API channels, CC-Switch items, or generic array)
		for _, item := range val {
			if m, ok := item.(map[string]interface{}); ok {
				p, gaps := parseSingleProviderMap(m)
				if p != nil {
					result.Providers = append(result.Providers, *p)
					result.DetectedGaps = append(result.DetectedGaps, gaps...)
				}
			}
		}
	case map[string]interface{}:
		// Could be LiteLLM { "model_list": [...] } or CCH exported backup { "providers": [...], ... }
		if modelList, ok := val["model_list"].([]interface{}); ok {
			result.SourceFormat = "LiteLLM"
			for _, item := range modelList {
				if m, ok := item.(map[string]interface{}); ok {
					p, gaps := parseLiteLLMItem(m)
					if p != nil {
						result.Providers = append(result.Providers, *p)
						result.DetectedGaps = append(result.DetectedGaps, gaps...)
					}
				}
			}
		} else if items, ok := val["items"].([]interface{}); ok {
			// CCH OpenAPI returns { "items": [ ProviderSummarySchema, ... ] }
			result.SourceFormat = "Claude-Code-Hub (OpenAPI Resources API)"
			for _, item := range items {
				if m, ok := item.(map[string]interface{}); ok {
					p, gaps := parseSingleProviderMap(m)
					if p != nil {
						result.Providers = append(result.Providers, *p)
						result.DetectedGaps = append(result.DetectedGaps, gaps...)
					}
				}
			}
		} else if provs, ok := val["providers"].([]interface{}); ok {
			result.SourceFormat = "Claude-Code-Hub / YambRouter Backup"
			for _, item := range provs {
				if m, ok := item.(map[string]interface{}); ok {
					p, gaps := parseSingleProviderMap(m)
					if p != nil {
						result.Providers = append(result.Providers, *p)
						result.DetectedGaps = append(result.DetectedGaps, gaps...)
					}
				}
			}
		} else if channels, ok := val["data"].([]interface{}); ok {
			result.SourceFormat = "New-API / One-API Export"
			for _, item := range channels {
				if m, ok := item.(map[string]interface{}); ok {
					p, gaps := parseSingleProviderMap(m)
					if p != nil {
						result.Providers = append(result.Providers, *p)
						result.DetectedGaps = append(result.DetectedGaps, gaps...)
					}
				}
			}
		} else {
			// Single provider map
			p, gaps := parseSingleProviderMap(val)
			if p != nil {
				result.Providers = append(result.Providers, *p)
				result.DetectedGaps = append(result.DetectedGaps, gaps...)
			}
		}
	}

	result.ImportedCount = len(result.Providers)
	result.DetectedGaps = deduplicateGaps(result.DetectedGaps)
	if result.SourceFormat == "" {
		result.SourceFormat = "Auto-Detected (CC-Switch / New-API / Generic)"
	}

	return result, nil
}

func parseSingleProviderMap(m map[string]interface{}) (*model.Provider, []SchemaGap) {
	var gaps []SchemaGap

	p := &model.Provider{
		ID:        uuid.NewString(),
		Status:    "active",
		Protocol:  "anthropic",
		Priority:  1,
		Weight:    10,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	// Capability surface. Importing our own backup must preserve it, otherwise a
	// migrated installation silently loses multi-protocol routing and falls back
	// to the single legacy protocol field.
	if raw, ok := m["endpoints"]; ok {
		if eps := parseEndpoints(raw); len(eps) > 0 {
			p.Endpoints = eps
		}
	}
	if raw, ok := m["model_protocols"]; ok {
		if mps := parseModelProtocols(raw); len(mps) > 0 {
			p.ModelProtocols = mps
		}
	}

	// 1. Name
	if name, ok := m["name"].(string); ok && name != "" {
		p.Name = name
	} else if title, ok := m["title"].(string); ok && title != "" {
		p.Name = title
	} else if idStr, ok := m["id"].(string); ok && idStr != "" {
		p.Name = idStr
	} else {
		p.Name = "Imported Provider"
	}

	// 2. BaseURL (Supports url from CCH / New-API)
	if urlStr, ok := m["url"].(string); ok && urlStr != "" {
		p.BaseURL = urlStr
	} else if baseURL, ok := m["base_url"].(string); ok && baseURL != "" {
		p.BaseURL = baseURL
	} else if apiBase, ok := m["api_base"].(string); ok && apiBase != "" {
		p.BaseURL = apiBase
	} else if host, ok := m["host"].(string); ok && host != "" {
		p.BaseURL = host
	} else if endpoint, ok := m["endpoint"].(string); ok && endpoint != "" {
		p.BaseURL = endpoint
	} else {
		p.BaseURL = "https://api.anthropic.com"
	}

	// 3. APIKey / Key / Token / maskedKey
	if apiKey, ok := m["api_key"].(string); ok && apiKey != "" {
		p.APIKey = apiKey
	} else if key, ok := m["key"].(string); ok && key != "" {
		p.APIKey = key
	} else if token, ok := m["token"].(string); ok && token != "" {
		p.APIKey = token
	} else if maskedKey, ok := m["maskedKey"].(string); ok && maskedKey != "" {
		p.APIKey = maskedKey
	}

	// 4. Models Supported / Mapping / Redirects
	// Priority: models -> models_supported -> model_redirects keys -> empty (NO fabricated defaults)
	if models, ok := m["models"].(string); ok && strings.TrimSpace(models) != "" {
		p.ModelsSupported = strings.TrimSpace(models)
	} else if modelsList, ok := m["models"].([]interface{}); ok && len(modelsList) > 0 {
		var list []string
		for _, v := range modelsList {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				list = append(list, s)
			}
		}
		p.ModelsSupported = strings.Join(list, ",")
	} else if mSupported, ok := m["models_supported"].(string); ok && strings.TrimSpace(mSupported) != "" {
		p.ModelsSupported = strings.TrimSpace(mSupported)
	} else if modelRedirects, ok := m["modelRedirects"].(map[string]interface{}); ok && len(modelRedirects) > 0 {
		// In CCH: modelRedirects contains mapping like {"claude-3-7-sonnet": "claude-3-7-sonnet-20250219"}
		var list []string
		for k := range modelRedirects {
			list = append(list, k)
		}
		p.ModelsSupported = strings.Join(list, ",")
	} else if modelRedirectsStr, ok := m["model_redirects"].(string); ok && modelRedirectsStr != "" {
		var mr map[string]interface{}
		if err := json.Unmarshal([]byte(modelRedirectsStr), &mr); err == nil && len(mr) > 0 {
			var list []string
			for k := range mr {
				list = append(list, k)
			}
			p.ModelsSupported = strings.Join(list, ",")
		}
	} else {
		// Strict Data Fidelity: If source didn't configure specific models, keep it empty or verbatim
		p.ModelsSupported = ""
	}
	// 5. Priority / Weight
	if priority, ok := m["priority"].(float64); ok {
		p.Priority = int(priority)
	}
	if weight, ok := m["weight"].(float64); ok {
		p.Weight = int(weight)
	}

	// 6. Protocol / ProviderType Mapping (Strict CCH / New-API mapping)
	// CCH Enum: 'claude', 'claude-auth', 'codex', 'gemini', 'gemini-cli', 'openai-compatible'
	if pt, ok := m["providerType"].(string); ok && pt != "" {
		p.Protocol = normalizeProviderType(pt)
	} else if pt2, ok := m["provider_type"].(string); ok && pt2 != "" {
		p.Protocol = normalizeProviderType(pt2)
	} else if proto, ok := m["protocol"].(string); ok && proto != "" {
		p.Protocol = normalizeProviderType(proto)
	} else if channelType, ok := m["type"].(float64); ok {
		// New-API / One-API: Type 14 is Anthropic, 1 is OpenAI, 3 is Azure, 24 is Gemini, 8 is Custom
		if int(channelType) == 14 {
			p.Protocol = "anthropic"
		} else if int(channelType) == 24 {
			p.Protocol = "gemini"
		} else {
			p.Protocol = "openai"
		}
	} else if typeStr, ok := m["type"].(string); ok && typeStr != "" {
		p.Protocol = normalizeProviderType(typeStr)
	}
	// --- 7. STRUCTURED METADATA EXTRACTION & FEATURE RETENTION ---
	meta := &model.ProviderMeta{
		CustomHeaders:  make(map[string]string),
		ModelRedirects: make(map[string]string),
		Tags:           make([]string, 0),
	}
	hasMeta := false

	if gt, ok := m["groupTag"].(string); ok && gt != "" {
		meta.GroupTag = gt
		hasMeta = true
	} else if gt, ok := m["group_tag"].(string); ok && gt != "" {
		meta.GroupTag = gt
		hasMeta = true
	}

	if pu, ok := m["proxy_url"].(string); ok && pu != "" {
		meta.ProxyURL = pu
		hasMeta = true
	} else if pu, ok := m["proxyUrl"].(string); ok && pu != "" {
		meta.ProxyURL = pu
		hasMeta = true
	}

	if tm, ok := m["test_model"].(string); ok && tm != "" {
		meta.TestModel = tm
		hasMeta = true
	}

	if ch, ok := m["custom_headers"].(map[string]interface{}); ok && len(ch) > 0 {
		for k, v := range ch {
			meta.CustomHeaders[k] = fmt.Sprint(v)
		}
		hasMeta = true
	}

	if mr, ok := m["modelRedirects"].(map[string]interface{}); ok && len(mr) > 0 {
		for k, v := range mr {
			meta.ModelRedirects[k] = fmt.Sprint(v)
		}
		hasMeta = true
	} else if mr, ok := m["model_redirects"].(map[string]interface{}); ok && len(mr) > 0 {
		for k, v := range mr {
			meta.ModelRedirects[k] = fmt.Sprint(v)
		}
		hasMeta = true
	}

	if tags, ok := m["tags"].([]interface{}); ok && len(tags) > 0 {
		for _, t := range tags {
			meta.Tags = append(meta.Tags, fmt.Sprint(t))
		}
		hasMeta = true
	}

	if cm, ok := m["costMultiplier"].(float64); ok {
		meta.CostMultiplier = cm
		hasMeta = true
	} else if cm, ok := m["cost_multiplier"].(float64); ok {
		meta.CostMultiplier = cm
		hasMeta = true
	}

	if rpm, ok := m["rate_limit_rpm"].(float64); ok {
		meta.RateLimitRPM = int(rpm)
		hasMeta = true
	}

	if hasMeta {
		p.Meta = meta
	}

	// --- 8. REMAINING SCHEMA GAPS AUDIT (UNSUPPORTED ADVANCED FIELDS) ---
	checkGap(m, "disableSessionReuse", "CCH", "独立禁用会话复用开关 (Disable Session Sticky for specific provider)", &gaps)
	checkGap(m, "disable_session_reuse", "CCH", "独立禁用会话复用开关 (Disable Session Sticky for specific provider)", &gaps)
	checkGap(m, "preserveClientIp", "CCH", "客户端真实 IP 透传开关 (Preserve Client IP Header)", &gaps)
	checkGap(m, "preserve_client_ip", "CCH", "客户端真实 IP 透传开关 (Preserve Client IP Header)", &gaps)
	checkGap(m, "groupPriorities", "CCH", "多租户分组独立优先级 (Group Specific Priority Overrides)", &gaps)
	checkGap(m, "group_priorities", "CCH", "多租户分组独立优先级 (Group Specific Priority Overrides)", &gaps)
	checkGap(m, "budget_limit_usd", "CCH / Portkey", "渠道独立消费上限金库 (Provider Spend Cap)", &gaps)
	return p, gaps
}

func parseLiteLLMItem(m map[string]interface{}) (*model.Provider, []SchemaGap) {
	var gaps []SchemaGap
	modelName, _ := m["model_name"].(string)
	params, _ := m["litellm_params"].(map[string]interface{})

	p := &model.Provider{
		ID:              uuid.NewString(),
		Name:            modelName,
		Status:          "active",
		Protocol:        "anthropic",
		Priority:        1,
		Weight:          10,
		ModelsSupported: modelName,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	}

	if params != nil {
		if apiBase, ok := params["api_base"].(string); ok {
			p.BaseURL = apiBase
		} else {
			p.BaseURL = "https://api.anthropic.com"
		}
		if apiKey, ok := params["api_key"].(string); ok {
			p.APIKey = apiKey
		}
		if rawModel, ok := params["model"].(string); ok {
			if strings.HasPrefix(rawModel, "openai/") {
				p.Protocol = "openai"
			}
		}

		checkGap(params, "tpm", "LiteLLM", "每分钟 Token 限流 (TPM Limit)", &gaps)
		checkGap(params, "rpm", "LiteLLM", "每分钟请求限流 (RPM Limit)", &gaps)
		checkGap(params, "timeout", "LiteLLM", "上游单独超时时间设置 (Custom Timeout)", &gaps)
	}

	return p, gaps
}

// parseEndpoints reads an endpoints array from imported JSON.
func parseEndpoints(raw interface{}) []model.Endpoint {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	var out []model.Endpoint
	for _, item := range list {
		obj, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		format, _ := obj["api_format"].(string)
		if format == "" {
			// Tolerate the alternate spelling used by some exports.
			format, _ = obj["apiFormat"].(string)
		}
		if format == "" {
			continue
		}
		ep := model.Endpoint{APIFormat: format}
		ep.Path, _ = obj["path"].(string)
		ep.Transport, _ = obj["transport"].(string)
		out = append(out, ep)
	}
	return out
}

// parseModelProtocols reads per-model protocol overrides from imported JSON.
func parseModelProtocols(raw interface{}) []model.ModelProtocol {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	var out []model.ModelProtocol
	for _, item := range list {
		obj, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := obj["model"].(string)
		if name == "" {
			continue
		}
		mp := model.ModelProtocol{Model: name}
		if formats, ok := obj["api_formats"].([]interface{}); ok {
			for _, f := range formats {
				if s, ok := f.(string); ok && s != "" {
					mp.APIFormats = append(mp.APIFormats, s)
				}
			}
		}
		if enabled, ok := obj["enabled"].(bool); ok {
			mp.Enabled = &enabled
		}
		if len(mp.APIFormats) > 0 {
			out = append(out, mp)
		}
	}
	return out
}

func checkGap(m map[string]interface{}, field, source, desc string, gaps *[]SchemaGap) {
	if val, ok := m[field]; ok && val != nil {
		*gaps = append(*gaps, SchemaGap{
			Field:       field,
			Source:      source,
			ValueSample: fmt.Sprint(val),
			Description: desc,
		})
	}
}

func normalizeProviderType(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch lower {
	case "claude", "claude-auth", "anthropic":
		return "anthropic"
	case "openai", "openai-compatible", "openai_compatible", "codex", "azure":
		return "openai"
	case "gemini", "gemini-cli", "gemini_cli", "google":
		return "gemini"
	default:
		if strings.Contains(lower, "claude") || strings.Contains(lower, "anthropic") {
			return "anthropic"
		}
		if strings.Contains(lower, "openai") || strings.Contains(lower, "codex") {
			return "openai"
		}
		if strings.Contains(lower, "gemini") {
			return "gemini"
		}
		return lower
	}
}

func deduplicateGaps(gaps []SchemaGap) []SchemaGap {
	seen := make(map[string]bool)
	var out []SchemaGap
	for _, g := range gaps {
		if !seen[g.Field] {
			seen[g.Field] = true
			out = append(out, g)
		}
	}
	return out
}
