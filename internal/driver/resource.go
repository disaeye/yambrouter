package driver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yambrouter/yambrouter/internal/model"
)

// ResourceSpec 声明一个上游管理资源及其归一化映射。
type ResourceSpec struct {
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Type     string           `json:"type"`
	Fetch    ResourceFetch    `json:"fetch"`
	Mapping  ResourceMapping  `json:"mapping,omitempty"`
	Actions  []ResourceAction `json:"actions,omitempty"`
	Interval int              `json:"interval,omitempty"`
}

// ResourceFetch 描述管理资源的读取方式。
type ResourceFetch struct {
	Path              string `json:"path"`
	Method            string `json:"method,omitempty"`
	StripV1           bool   `json:"strip_v1,omitempty"`
	BaseVersionPrefix string `json:"base_version_prefix,omitempty"`
	Auth              *Auth  `json:"auth,omitempty"`
	ItemsPath         string `json:"items_path,omitempty"`
}

// ResourceMapping 把上游字段映射到管理面规范实体。
type ResourceMapping struct {
	ID                   string   `json:"id,omitempty"`
	Name                 string   `json:"name,omitempty"`
	Provider             string   `json:"provider,omitempty"`
	State                StateMap `json:"state,omitempty"`
	Message              string   `json:"message,omitempty"`
	CooldownUntil        string   `json:"cooldown_until,omitempty"`
	NextAvailableAt      string   `json:"next_available_at,omitempty"`
	NextAvailableSeconds string   `json:"next_available_seconds,omitempty"`
	Success              string   `json:"success,omitempty"`
	Failed               string   `json:"failed,omitempty"`
	Plan                 string   `json:"plan,omitempty"`
	Email                string   `json:"email,omitempty"`
	Title                string   `json:"title,omitempty"`
	Level                string   `json:"level,omitempty"`
	StartsAt             string   `json:"starts_at,omitempty"`
	EndsAt               string   `json:"ends_at,omitempty"`
	Content              string   `json:"content,omitempty"`
	Start                string   `json:"start,omitempty"`
	End                  string   `json:"end,omitempty"`

	// Quota 字段用于 type="quota" 的资源。
	//
	// 余额与账号池是两类实体：账号池回答“哪个凭据能用”，余额回答“这个渠道
	// 还有多少额度”。两者都归一到规范模型，但字段不同。
	QuotaKind      string  `json:"quota_kind,omitempty"`
	QuotaCurrency  string  `json:"quota_currency,omitempty"`
	QuotaTotal     string  `json:"quota_total,omitempty"`
	QuotaRemaining string  `json:"quota_remaining,omitempty"`
	QuotaUsed      string  `json:"quota_used,omitempty"`
	QuotaResetAt   string  `json:"quota_reset_at,omitempty"`
	QuotaExpiresAt string  `json:"quota_expires_at,omitempty"`
	QuotaUnlimited string  `json:"quota_unlimited,omitempty"`
	QuotaScale     float64 `json:"quota_scale,omitempty"`
	// ResetPolicyKind 描述额度的重置方式：fixed_window / rolling_window /
	// exponential_backoff / manual。
	ResetPolicyKind          string `json:"reset_policy_kind,omitempty"`
	ResetPolicyPeriodSeconds int64  `json:"reset_policy_period_seconds,omitempty"`
	ResetPolicyBackoffLevel  int    `json:"reset_policy_backoff_level,omitempty"`
}

// StateMap 把上游状态词映射为规范状态枚举。
type StateMap struct {
	Path   string              `json:"path,omitempty"`
	States map[string][]string `json:"states,omitempty"`
	Bool   map[string]string   `json:"bool,omitempty"`
}

// ResourceAction 声明一个针对规范实体的管理动作。
type ResourceAction struct {
	ID      string          `json:"id"`
	Label   string          `json:"label"`
	Method  string          `json:"method,omitempty"`
	Path    string          `json:"path"`
	Body    json.RawMessage `json:"body,omitempty"`
	Confirm bool            `json:"confirm,omitempty"`
	Tone    string          `json:"tone,omitempty"`
}

// Validate 在加载插件时拒绝无法执行的管理声明。
func (r *ResourceSpec) Validate(driverID string) error {
	if !validID(r.ID) {
		return fmt.Errorf("driver %s: resource id %q must be lowercase alphanumeric with '_' or '-'", driverID, r.ID)
	}
	if strings.TrimSpace(r.Title) == "" {
		return fmt.Errorf("driver %s: resource %s: title is required", driverID, r.ID)
	}
	switch r.Type {
	case "accounts", "usage", "notices", "quota":
	default:
		return fmt.Errorf("driver %s: resource %s: unknown type %q", driverID, r.ID, r.Type)
	}
	if strings.TrimSpace(r.Fetch.Path) == "" {
		return fmt.Errorf("driver %s: resource %s: fetch.path is required", driverID, r.ID)
	}
	if r.Fetch.Auth != nil {
		if err := r.Fetch.Auth.Normalize(); err != nil {
			return fmt.Errorf("driver %s: resource %s: fetch.auth: %w", driverID, r.ID, err)
		}
	}
	if r.Interval < 0 {
		return fmt.Errorf("driver %s: resource %s: interval must not be negative", driverID, r.ID)
	}
	seen := map[string]bool{}
	for i := range r.Actions {
		a := &r.Actions[i]
		if !validID(a.ID) || a.Label == "" || a.Path == "" {
			return fmt.Errorf("driver %s: resource %s: actions[%d] requires valid id, label and path", driverID, r.ID, i)
		}
		if seen[a.ID] {
			return fmt.Errorf("driver %s: resource %s: duplicate action %q", driverID, r.ID, a.ID)
		}
		seen[a.ID] = true
		if len(a.Body) > 0 {
			var object map[string]any
			if err := json.Unmarshal(a.Body, &object); err != nil {
				return fmt.Errorf("driver %s: resource %s: action %s: body must be a JSON object", driverID, r.ID, a.ID)
			}
		}
	}
	return nil
}

func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if !(r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// ResourceBaseURL 解析管理资源的基础地址。
//
// strip_v1 与 base_version_prefix 会先应用，使管理接口路径
// （通常不在 /v1 之下）与推理地址共用同一份基础地址配置。
func ResourceBaseURL(spec ResourceSpec, p *model.Provider) (string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		return "", fmt.Errorf("base_url 为空")
	}
	if prefix := spec.Fetch.BaseVersionPrefix; prefix != "" && !strings.Contains(base, prefix) {
		base = base + strings.TrimRight(prefix, "/")
	}
	if spec.Fetch.StripV1 {
		base = stripVersionSuffix(base)
	}
	return base, nil
}

// ResourceURL 解析管理资源的完整地址。
func ResourceURL(spec ResourceSpec, p *model.Provider) (string, error) {
	base, err := ResourceBaseURL(spec, p)
	if err != nil {
		return "", err
	}
	return joinVersionedPath(base, spec.Fetch.Path), nil
}

// ActionURL 解析管理动作地址，路径同样相对管理基础地址。
func ActionURL(spec ResourceSpec, p *model.Provider, path string) (string, error) {
	base, err := ResourceBaseURL(spec, p)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path, nil
	}
	return joinVersionedPath(base, path), nil
}

// ApplyResourceAuth 为管理请求写入凭据。
//
// 管理接口的凭据通常与推理凭据不同，因此优先使用 management_key；
// 未配置时回退到推理凭据，以支持只有一套密钥的上游。
func ApplyResourceAuth(spec ResourceSpec, p *model.Provider, req *http.Request) {
	auth := spec.Fetch.Auth
	if auth == nil {
		auth = &Auth{Scheme: AuthBearer, Header: "Authorization", Prefix: "Bearer "}
	}
	normalized := *auth
	if err := normalized.Normalize(); err != nil {
		normalized = Auth{Scheme: AuthBearer, Header: "Authorization", Prefix: "Bearer "}
	}
	credential := p.ManagementKey
	if credential == "" {
		credential = p.APIKey
	}
	normalized.Apply(credential, headerSetter{req.Header}, func(k, v string) {
		q := req.URL.Query()
		q.Set(k, v)
		req.URL.RawQuery = q.Encode()
	})
	if p.Meta != nil {
		for k, v := range p.Meta.CustomHeaders {
			req.Header.Set(k, v)
		}
	}
}
