package mgmt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// Fetcher 拉取上游管理资源并归一化。
type Fetcher struct {
	client *http.Client
}

// NewFetcher 创建拉取器。
func NewFetcher() *Fetcher {
	return &Fetcher{client: &http.Client{Timeout: 10 * time.Second}}
}

// Fetch 读取一个资源集合并返回归一化快照。
func (f *Fetcher) Fetch(ctx context.Context, spec driver.ResourceSpec, p *model.Provider) (ResourceSnapshot, error) {
	target, err := driver.ResourceURL(spec, p)
	if err != nil {
		return ResourceSnapshot{}, err
	}
	method := spec.Fetch.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return ResourceSnapshot{}, err
	}
	req.Header.Set("Accept", "application/json")
	driver.ApplyResourceAuth(spec, p, req)

	resp, err := f.client.Do(req)
	if err != nil {
		return ResourceSnapshot{}, err
	}
	defer resp.Body.Close()

	body, err := readBounded(resp.Body)
	if err != nil {
		return ResourceSnapshot{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return ResourceSnapshot{}, fmt.Errorf("管理资源返回状态 %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return DecodeResponse(body, spec, p.ID, time.Now())
}

// readBounded 有界读取响应，防止上游返回大对象耗尽内存。
func readBounded(r io.Reader) ([]byte, error) {
	const limit = 1 << 20
	buf, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if len(buf) > limit {
		return nil, fmt.Errorf("响应超过 %d 字节", limit)
	}
	return buf, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ActionRequest 是一个待执行的管理动作。
type ActionRequest struct {
	Spec   driver.ResourceSpec
	Action driver.ResourceAction
	Entity map[string]any
}

// ExecuteAction 调用上游管理接口执行动作。
//
// 动作体中的 $字段 引用规范实体字段（如 $id、$name），
// 取不到值时直接报错，避免把空值发给上游造成误操作。
func (f *Fetcher) ExecuteAction(ctx context.Context, spec driver.ResourceSpec, action driver.ResourceAction, p *model.Provider, entity map[string]any) (int, string, error) {
	// 动作路径可以引用实体字段，例如 /accounts/{id}/reset。
	path, err := renderTemplate(action.Path, entity)
	if err != nil {
		return 0, "", err
	}
	target, err := driver.ActionURL(spec, p, path)
	if err != nil {
		return 0, "", err
	}
	method := action.Method
	if method == "" {
		method = http.MethodPost
	}
	var bodyReader *strings.Reader
	if len(action.Body) > 0 {
		rendered, err := renderJSONTemplate(action.Body, entity)
		if err != nil {
			return 0, "", err
		}
		if missing := unresolvedPlaceholders(rendered, entity); len(missing) > 0 {
			return 0, "", fmt.Errorf("动作请求体包含无法解析的占位符 %s", missing[0])
		}
		bodyReader = strings.NewReader(string(rendered))
	} else {
		bodyReader = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Accept", "application/json")
	if len(action.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	driver.ApplyResourceAuth(driver.ResourceSpec{Fetch: spec.Fetch}, p, req)

	resp, err := f.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := readBounded(resp.Body)
	if err != nil {
		return resp.StatusCode, "", err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, truncate(string(body), 500), fmt.Errorf("管理动作返回状态 %d", resp.StatusCode)
	}
	return resp.StatusCode, truncate(string(body), 500), nil
}

// placeholderPattern 匹配未解析的 $字段 占位符。
var placeholderPattern = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)

// renderTemplate 替换路径中的 $字段 与 {字段} 占位符。
func renderTemplate(template string, entity map[string]any) (string, error) {
	out := template
	for key, value := range entity {
		text := fmt.Sprint(value)
		out = strings.ReplaceAll(out, "$"+key, text)
		out = strings.ReplaceAll(out, "{"+key+"}", text)
	}
	if missing := placeholderPattern.FindString(out); missing != "" {
		return "", fmt.Errorf("动作路径包含无法解析的占位符 %s", missing)
	}
	return out, nil
}

// renderJSONTemplate 替换 JSON 请求体中的 $字段 占位符。
func renderJSONTemplate(body json.RawMessage, entity map[string]any) (json.RawMessage, error) {
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, err
	}
	rendered := renderValue(decoded, entity)
	out, err := json.Marshal(rendered)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func renderValue(value any, entity map[string]any) any {
	switch v := value.(type) {
	case string:
		for key, replacement := range entity {
			v = strings.ReplaceAll(v, "$"+key, fmt.Sprint(replacement))
		}
		return v
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = renderValue(item, entity)
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, renderValue(item, entity))
		}
		return out
	default:
		return value
	}
}

// unresolvedPlaceholders 报告请求体中仍然存在的占位符。
func unresolvedPlaceholders(raw json.RawMessage, entity map[string]any) []string {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	var found []string
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case string:
			for key := range entity {
				v = strings.ReplaceAll(v, "$"+key, "")
			}
			for _, match := range placeholderPattern.FindAllString(v, -1) {
				found = append(found, match)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(decoded)
	return found
}
