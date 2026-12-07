package mgmt

import (
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
)

var accountsResource = driver.ResourceSpec{
	ID:    "accounts",
	Title: "账号池",
	Type:  "accounts",
	Fetch: driver.ResourceFetch{Path: "/v0/management/auth-files", ItemsPath: "files"},
	Mapping: driver.ResourceMapping{
		ID:       "auth_index",
		Name:     "name",
		Provider: "provider",
		State: driver.StateMap{
			Path: "status",
			States: map[string][]string{
				"ready":    {"ready", "active"},
				"cooldown": {"cooldown"},
				"disabled": {"disabled"},
				"error":    {"error", "expired", "invalid"},
			},
		},
		Message:       "status_message",
		CooldownUntil: "quota_cooldown_until",
		Success:       "success",
		Failed:        "failed",
		Plan:          "account_type",
		Email:         "email",
	},
}

const accountsBody = `{"files":[
 {"auth_index":"a1","name":"alice@example.com","provider":"claude","status":"ready","success":1204,"failed":0,"account_type":"anthropic","email":"alice@example.com","label":"主力账号"},
 {"auth_index":"a2","name":"bob@example.com","provider":"codex","status":"cooldown","quota_cooldown_until":"2026-11-09T14:32:00Z","success":842,"failed":17},
 {"auth_index":"a3","name":"carol@example.com","provider":"gemini","status":"expired","success":541,"failed":32}
]}`

// TestNormalizeAccountsProducesCanonicalEntities 验证上游字段被映射为规范实体。
func TestNormalizeAccountsProducesCanonicalEntities(t *testing.T) {
	fetchedAt := time.Date(2026, 11, 9, 14, 0, 0, 0, time.UTC)
	snapshot, err := DecodeResponse([]byte(accountsBody), accountsResource, "p1", fetchedAt)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(snapshot.Accounts) != 3 {
		t.Fatalf("want 3 accounts, got %d", len(snapshot.Accounts))
	}
	first := snapshot.Accounts[0]
	if first.ID != "a1" || first.Name != "alice@example.com" || first.Provider != "claude" {
		t.Fatalf("identity not mapped: %+v", first)
	}
	if first.Availability.State != AccountReady {
		t.Errorf("state = %q, want ready", first.Availability.State)
	}
	if first.Success != 1204 || first.Failed != 0 {
		t.Errorf("counters = %d/%d, want 1204/0", first.Success, first.Failed)
	}
	if first.Plan != "anthropic" {
		t.Errorf("plan = %q, want anthropic", first.Plan)
	}
	// 上游私有字段进入 Extra，不丢失信息；已映射字段不重复。
	if first.Extra["label"] != "主力账号" {
		t.Errorf("extra should keep unmapped fields: %v", first.Extra)
	}
	if _, ok := first.Extra["status"]; ok {
		t.Errorf("mapped fields must not be duplicated in extra: %v", first.Extra)
	}
}

// TestAccountStateNormalizationFoldsUpstreamWords 验证状态词归一到统一枚举。
func TestAccountStateNormalizationFoldsUpstreamWords(t *testing.T) {
	fetchedAt := time.Now()
	body := `{"files":[
 {"auth_index":"a1","status":"active"},
 {"auth_index":"a2","status":"cooldown"},
 {"auth_index":"a3","status":"invalid"},
 {"auth_index":"a4","status":"disabled"},
 {"auth_index":"a5","status":"something-new"}
]}`
	snapshot, err := DecodeResponse([]byte(body), accountsResource, "p1", fetchedAt)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []AccountState{AccountReady, AccountCooldown, AccountError, AccountDisabled, AccountUnknown}
	for i, expected := range want {
		if got := snapshot.Accounts[i].Availability.State; got != expected {
			t.Errorf("account %d state = %q, want %q", i, got, expected)
		}
	}
}

// TestCooldownUntilIsAbsoluteTime 验证冷却截止时间是绝对时间。
func TestCooldownUntilIsAbsoluteTime(t *testing.T) {
	fetchedAt := time.Date(2026, 11, 9, 14, 0, 0, 0, time.UTC)
	body := `{"files":[{"auth_index":"a2","status":"cooldown","quota_cooldown_until":"2026-11-09T14:32:00Z"}]}`
	snapshot, err := DecodeResponse([]byte(body), accountsResource, "p1", fetchedAt)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	until := snapshot.Accounts[0].Availability.NextAvailableAt
	if until == nil {
		t.Fatal("cooldown deadline missing")
	}
	if !until.Equal(time.Date(2026, 11, 9, 14, 32, 0, 0, time.UTC)) {
		t.Errorf("deadline = %v, want 14:32:00Z", until)
	}
}

// TestCooldownSecondsBecomeAbsoluteTime 验证相对秒数被转换为绝对时间。
func TestCooldownSecondsBecomeAbsoluteTime(t *testing.T) {
	spec := accountsResource
	spec.Mapping.NextAvailableSeconds = "retry_after"
	fetchedAt := time.Date(2026, 11, 9, 14, 0, 0, 0, time.UTC)
	body := `{"files":[{"auth_index":"a2","status":"cooldown","retry_after":120}]}`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", fetchedAt)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	until := snapshot.Accounts[0].Availability.NextAvailableAt
	if until == nil {
		t.Fatal("deadline missing")
	}
	if !until.Equal(fetchedAt.Add(2 * time.Minute)) {
		t.Errorf("deadline = %v, want %v", until, fetchedAt.Add(2*time.Minute))
	}
}

// TestCooldownWithoutDeadlineKeepsUnknownTime 验证冷却时间未知时不被猜测。
func TestCooldownWithoutDeadlineKeepsUnknownTime(t *testing.T) {
	body := `{"files":[{"auth_index":"a2","status":"cooldown"}]}`
	snapshot, err := DecodeResponse([]byte(body), accountsResource, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	account := snapshot.Accounts[0]
	if account.Availability.State != AccountCooldown {
		t.Errorf("state = %q, want cooldown", account.Availability.State)
	}
	if account.Availability.NextAvailableAt != nil {
		t.Errorf("deadline must stay unknown, got %v", account.Availability.NextAvailableAt)
	}
}

// TestBooleanStateMapping 验证布尔字段可以表达状态。
func TestBooleanStateMapping(t *testing.T) {
	spec := accountsResource
	spec.Mapping.State = driver.StateMap{
		Path: "disabled",
		Bool: map[string]string{"true": "disabled", "false": "ready"},
	}
	body := `{"files":[
 {"auth_index":"a1","disabled":false},
 {"auth_index":"a2","disabled":true}
]}`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if snapshot.Accounts[0].Availability.State != AccountReady {
		t.Errorf("state = %q, want ready", snapshot.Accounts[0].Availability.State)
	}
	if snapshot.Accounts[1].Availability.State != AccountDisabled {
		t.Errorf("state = %q, want disabled", snapshot.Accounts[1].Availability.State)
	}
}

// TestCountAccountsAggregatesByCanonicalState 验证摘要统计只认规范状态。
func TestCountAccountsAggregatesByCanonicalState(t *testing.T) {
	counts := CountAccounts([]Account{
		{Availability: Availability{State: AccountReady}},
		{Availability: Availability{State: AccountReady}},
		{Availability: Availability{State: AccountCooldown}},
		{Availability: Availability{State: AccountDisabled}},
		{Availability: Availability{State: AccountUnknown}},
	})
	if counts.Ready != 2 || counts.Cooldown != 1 || counts.Disabled != 1 || counts.Unknown != 1 {
		t.Errorf("counts = %+v", counts)
	}
	if counts.Error != 0 {
		t.Errorf("error count = %d, want 0", counts.Error)
	}
}

// TestNoticeNormalization 验证公告被归一为规范事件。
func TestNoticeNormalization(t *testing.T) {
	spec := driver.ResourceSpec{
		ID: "notices", Title: "维护公告", Type: "notices",
		Fetch: driver.ResourceFetch{Path: "/api/notices", ItemsPath: "items"},
		Mapping: driver.ResourceMapping{
			ID: "id", Title: "title",
			Level:    "severity",
			StartsAt: "starts_at", EndsAt: "ends_at", Content: "content",
		},
	}
	body := `{"items":[{"id":"n1","title":"计划维护","severity":"warning","starts_at":"2026-11-09T12:00:00Z","content":"预计持续 1 小时"}]}`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(snapshot.Notices) != 1 {
		t.Fatalf("want 1 notice, got %d", len(snapshot.Notices))
	}
	notice := snapshot.Notices[0]
	if notice.ID != "n1" || notice.Title != "计划维护" || notice.Level != "warning" {
		t.Errorf("notice = %+v", notice)
	}
	if notice.StartsAt == nil {
		t.Error("starts_at missing")
	}
}

// TestUsageBucketNormalization 验证用量桶被归一。
func TestUsageBucketNormalization(t *testing.T) {
	spec := driver.ResourceSpec{
		ID: "usage", Title: "用量", Type: "usage",
		Fetch: driver.ResourceFetch{Path: "/usage"},
		Mapping: driver.ResourceMapping{
			Start: "time", End: "end", Success: "success", Failed: "failed",
		},
	}
	body := `[{"time":"2026-11-09T12:00:00Z","end":"2026-11-09T12:10:00Z","success":3,"failed":1}]`
	snapshot, err := DecodeResponse([]byte(body), spec, "p1", time.Now())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(snapshot.Buckets) != 1 {
		t.Fatalf("want 1 bucket, got %d", len(snapshot.Buckets))
	}
	bucket := snapshot.Buckets[0]
	if bucket.Success != 3 || bucket.Failed != 1 {
		t.Errorf("bucket = %+v", bucket)
	}
	if bucket.Start.IsZero() {
		t.Error("bucket start missing")
	}
}

// TestDecodeRejectsNonJSON 验证上游返回非 JSON 时报错而不是静默产生空快照。
func TestDecodeRejectsNonJSON(t *testing.T) {
	if _, err := DecodeResponse([]byte("not json"), accountsResource, "p1", time.Now()); err == nil {
		t.Fatal("want error for non-JSON response")
	}
}

// TestDecodeRejectsMissingItemsPath 验证 items_path 不存在时报错。
func TestDecodeRejectsMissingItemsPath(t *testing.T) {
	if _, err := DecodeResponse([]byte(`{"other":[]}`), accountsResource, "p1", time.Now()); err == nil {
		t.Fatal("want error when items_path is absent")
	}
}
