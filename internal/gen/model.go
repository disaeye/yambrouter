package gen

import "time"

// TaskState is the lifecycle state of a generation task.
type TaskState string

// Generation kinds.
const (
	// KindImage is a text-to-image or image-to-image generation.
	KindImage = "image"
	// KindVideo is a text-to-video or image-to-video generation.
	KindVideo = "video"
)

const (
	TaskSubmitted TaskState = "submitted"
	TaskRunning   TaskState = "running"
	TaskSucceeded TaskState = "succeeded"
	TaskFailed    TaskState = "failed"
	TaskExpired   TaskState = "expired"
	TaskCancelled TaskState = "cancelled"
)

// Terminal reports whether the state is final.
func (s TaskState) Terminal() bool {
	switch s {
	case TaskSucceeded, TaskFailed, TaskExpired, TaskCancelled:
		return true
	}
	return false
}

// UpstreamBinding pins a task to the upstream that accepted it.
//
// Once the upstream task id exists the provider must not change: polling,
// cancellation and artifact retrieval all address that one upstream job.
type UpstreamBinding struct {
	ProviderID string `json:"provider_id"`
	TaskID     string `json:"task_id"`
	PollPath   string `json:"poll_path"`
	CancelPath string `json:"cancel_path,omitempty"`
}

// ConsumedAmount 是上游回报的本次消耗。
type ConsumedAmount struct {
	// Amount 是消耗数额。
	Amount float64 `json:"amount"`
	// Unit 是消耗单位：points / credits / tokens / currency。
	Unit string `json:"unit,omitempty"`
	// Currency 是金额单位，仅当 unit 为 currency 时有意义。
	Currency string `json:"currency,omitempty"`
}

// Artifact is one produced file.
type Artifact struct {
	Type      string  `json:"type"` // image / video
	URL       string  `json:"url"`
	LocalPath string  `json:"local_path"`
	MIME      string  `json:"mime"`
	Duration  float64 `json:"duration,omitempty"`
	Bytes     int64   `json:"bytes,omitempty"`
	SHA256    string  `json:"sha256,omitempty"`
}

// TaskEvent records one state transition.
type TaskEvent struct {
	TaskID    string    `json:"task_id"`
	From      TaskState `json:"from"`
	To        TaskState `json:"to"`
	Progress  float64   `json:"progress"`
	Message   string    `json:"message,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// GenerationTask is a generation request tracked by the gateway.
//
// Synchronous and asynchronous generations are the same entity with two
// modes, so the console renders them uniformly and the storage has one table.
type GenerationTask struct {
	ID           string          `json:"id"`
	RequestID    string          `json:"request_id"`
	Kind         string          `json:"kind"`
	Mode         string          `json:"mode"`
	Model        string          `json:"model"`
	Prompt       string          `json:"prompt"`
	State        TaskState       `json:"state"`
	Progress     float64         `json:"progress"`
	Artifacts    []Artifact      `json:"artifacts"`
	Error        string          `json:"error"`
	Upstream     UpstreamBinding `json:"upstream"`
	ProviderID   string          `json:"provider_id"`
	ProviderName string          `json:"provider_name"`
	APIKeyID     string          `json:"api_key_id"`
	CostUSD      float64         `json:"cost_usd"`
	CostKnown    bool            `json:"cost_known"`
	// Consumed 是上游回报的本次消耗，与网关自己的计价分开记录。
	Consumed       *ConsumedAmount `json:"consumed,omitempty"`
	LatencyMs      int64           `json:"latency_ms"`
	PollCount      int             `json:"poll_count"`
	NextPollAt     *time.Time      `json:"next_poll_at"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Extra          map[string]any  `json:"extra,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

// TaskFilter narrows a task query.
type TaskFilter struct {
	Kind       string
	State      string
	Model      string
	ProviderID string
	APIKeyID   string
	Since      *time.Time
	Until      *time.Time
	Limit      int
	Offset     int
}
