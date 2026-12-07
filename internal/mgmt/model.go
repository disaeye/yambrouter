package mgmt

import "time"

// AccountState 是跨上游统一的账号状态枚举。
type AccountState string

const (
	AccountReady    AccountState = "ready"
	AccountCooldown AccountState = "cooldown"
	AccountDisabled AccountState = "disabled"
	AccountError    AccountState = "error"
	AccountUnknown  AccountState = "unknown"
)

// ResetPolicy 描述冷却与额度重置策略。
type ResetPolicy struct {
	Kind          string `json:"kind"` // fixed_window / rolling_window / exponential_backoff / manual
	PeriodSeconds int64  `json:"period_seconds,omitempty"`
	BackoffLevel  int    `json:"backoff_level,omitempty"`
}

// Availability 是统一的账号可用性描述。
type Availability struct {
	State           AccountState `json:"state"`
	Reason          string       `json:"reason,omitempty"`
	Scope           string       `json:"scope,omitempty"` // account / model / provider
	NextAvailableAt *time.Time   `json:"next_available_at,omitempty"`
	ResetAt         *time.Time   `json:"reset_at,omitempty"`
	Policy          *ResetPolicy `json:"policy,omitempty"`
}

// Account 是一个上游凭据或账号。
type Account struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Provider     string         `json:"provider"`
	Availability Availability   `json:"availability"`
	Message      string         `json:"message,omitempty"`
	Success      int64          `json:"success"`
	Failed       int64          `json:"failed"`
	Plan         string         `json:"plan,omitempty"`
	Email        string         `json:"email,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

// Quota 是渠道级或账号级额度快照。
type Quota struct {
	Kind      string     `json:"kind"` // currency / tokens / points / unlimited
	Total     float64    `json:"total"`
	Remaining float64    `json:"remaining"`
	Used      float64    `json:"used"`
	Currency  string     `json:"currency,omitempty"`
	ResetAt   *time.Time `json:"reset_at,omitempty"`
	// Policy 描述额度何时恢复，与 ResetAt 分开：额度可以按固定窗口重置，
	// 也可以只在人工续费后恢复，两者不是同一个事实。
	Policy *ResetPolicy `json:"policy,omitempty"`
}

// UsageBucket 是一个时间桶的调用计数。
type UsageBucket struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Success int64     `json:"success"`
	Failed  int64     `json:"failed"`
}

// Notice 是一条维护或公告事件。
type Notice struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Level    string     `json:"level"` // info / warning / critical
	StartsAt *time.Time `json:"starts_at,omitempty"`
	EndsAt   *time.Time `json:"ends_at,omitempty"`
	Content  string     `json:"content,omitempty"`
}

// Alert 是工作台需要关注的一个事件。
//
// 它不是日志：只有需要操作者看一眼的事情才成为告警，因此每条都带
// 明确的级别、来源与时间。
// Alert is one event that needs the operator's attention.
type Alert struct {
	// ID is stable for the same object and condition, so the console can
	// deduplicate across refreshes and link to the exact object.
	ID string `json:"id"`
	// Level 是 danger / warn / info。
	Level string `json:"level"`
	// Source 是告警来源（渠道 id 或系统）。
	Source string `json:"source"`
	// SourceName 是来源名称。
	SourceName string `json:"source_name"`
	// Message 是事件短语。
	Message string `json:"message"`
	// At 是事件发生时间。
	At time.Time `json:"at"`
	// ObjectType and ObjectID name the entity the operator should open.
	ObjectType string `json:"object_type,omitempty"`
	ObjectID   string `json:"object_id,omitempty"`
	// Href is the console route that resolves the problem.
	Href string `json:"href,omitempty"`
}

// ResourceSnapshot 保存一个资源集合的最新归一化结果。
type ResourceSnapshot struct {
	ProviderID string `json:"provider_id"`
	ResourceID string `json:"resource_id"`
	// Title 是资源的显示名，来自插件声明。
	Title    string        `json:"title,omitempty"`
	Type     string        `json:"type"`
	Accounts []Account     `json:"accounts,omitempty"`
	Buckets  []UsageBucket `json:"buckets,omitempty"`
	Notices  []Notice      `json:"notices,omitempty"`
	// Quota 是 type="quota" 的资源结果。
	Quota     *Quota    `json:"quota,omitempty"`
	Error     string    `json:"error,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// AccountCounts 是按规范状态聚合的账号数量。
type AccountCounts struct {
	Ready    int `json:"ready"`
	Cooldown int `json:"cooldown"`
	Disabled int `json:"disabled"`
	Error    int `json:"error"`
	Unknown  int `json:"unknown"`
}

// CountAccounts 从规范状态生成工作台摘要。
func CountAccounts(accounts []Account) AccountCounts {
	var out AccountCounts
	for _, account := range accounts {
		switch account.Availability.State {
		case AccountReady:
			out.Ready++
		case AccountCooldown:
			out.Cooldown++
		case AccountDisabled:
			out.Disabled++
		case AccountError:
			out.Error++
		default:
			out.Unknown++
		}
	}
	return out
}

// ManagementAction 记录一次管理动作的结果。
type ManagementAction struct {
	ID         string         `json:"id"`
	Actor      string         `json:"actor"`
	ProviderID string         `json:"provider_id"`
	ResourceID string         `json:"resource_id"`
	ActionID   string         `json:"action_id"`
	EntityID   string         `json:"entity_id"`
	EntityName string         `json:"entity_name,omitempty"`
	StatusCode int            `json:"status_code"`
	Error      string         `json:"error,omitempty"`
	Request    map[string]any `json:"request,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}
