package mgmt

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
)

// DecodeResponse 解析上游 JSON 并生成资源快照。
func DecodeResponse(body []byte, spec driver.ResourceSpec, providerID string, fetchedAt time.Time) (ResourceSnapshot, error) {
	var root any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return ResourceSnapshot{}, fmt.Errorf("管理资源响应不是 JSON: %w", err)
	}
	snapshot := ResourceSnapshot{
		ProviderID: providerID, ResourceID: spec.ID, Title: spec.Title,
		Type: spec.Type, FetchedAt: fetchedAt,
	}
	// A quota resource describes one balance rather than a list, so it is read
	// from the whole response instead of from the items. The check comes before
	// the items lookup because a balance response is not an array.
	if spec.Type == "quota" {
		quota, err := normalizeQuota(root, spec.Mapping)
		if err != nil {
			return ResourceSnapshot{}, err
		}
		snapshot.Quota = quota
		return snapshot, nil
	}
	items, err := resourceItems(root, spec.Fetch.ItemsPath)
	if err != nil {
		return ResourceSnapshot{}, err
	}
	for _, item := range items {
		switch spec.Type {
		case "accounts":
			snapshot.Accounts = append(snapshot.Accounts, normalizeAccount(item, spec.Mapping, fetchedAt))
		case "usage":
			snapshot.Buckets = append(snapshot.Buckets, normalizeBucket(item, spec.Mapping))
		case "notices":
			snapshot.Notices = append(snapshot.Notices, normalizeNotice(item, spec.Mapping))
		}
	}
	return snapshot, nil
}

// normalizeQuota 归一化余额为规范 Quota 实体。
//
// 金额按 currency + 小数表示，时间为绝对时间，重置策略单独记录，
// 使“额度还剩多少”与“额度何时恢复”成为两个独立的事实。
func normalizeQuota(root any, mapping driver.ResourceMapping) (*Quota, error) {
	scale := mapping.QuotaScale
	if scale <= 0 {
		scale = 1
	}
	read := func(path string) (float64, bool) {
		value, ok := driver.ResolvePath(root, path)
		if !ok {
			return 0, false
		}
		number, ok := toNumber(value)
		if !ok {
			return 0, false
		}
		return number / scale, true
	}
	total, hasTotal := read(mapping.QuotaTotal)
	remaining, hasRemaining := read(mapping.QuotaRemaining)
	used, hasUsed := read(mapping.QuotaUsed)

	unlimited := false
	if mapping.QuotaUnlimited != "" {
		if value, ok := driver.ResolvePath(root, mapping.QuotaUnlimited); ok {
			unlimited = isTrue(value)
		}
	}
	if unlimited {
		return &Quota{Kind: "unlimited"}, nil
	}
	if !hasTotal && !hasRemaining && !hasUsed {
		return nil, fmt.Errorf("余额资源未取到任何金额")
	}
	kind := mapping.QuotaKind
	if kind == "" {
		kind = "currency"
	}
	quota := &Quota{
		Kind:      kind,
		Total:     total,
		Remaining: remaining,
		Used:      used,
		Currency:  mapping.QuotaCurrency,
	}
	if quota.Currency == "" {
		quota.Currency = "USD"
	}
	if mapping.QuotaResetAt != "" {
		quota.ResetAt = timestamp(root, mapping.QuotaResetAt)
	}
	if mapping.ResetPolicyKind != "" {
		quota.Policy = &ResetPolicy{
			Kind:          mapping.ResetPolicyKind,
			PeriodSeconds: mapping.ResetPolicyPeriodSeconds,
			BackoffLevel:  mapping.ResetPolicyBackoffLevel,
		}
	}
	return quota, nil
}

// toNumber 把 JSON 值转换为数字。
func toNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case float64:
		return v, true
	case int:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

// isTrue 判断 JSON 值是否为真。
func isTrue(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case float64:
		return v != 0
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		return err == nil && parsed
	default:
		return false
	}
}

func resourceItems(root any, path string) ([]any, error) {
	if path != "" {
		value, ok := driver.ResolvePath(root, path)
		if !ok {
			return nil, fmt.Errorf("管理资源 items_path %q 未找到", path)
		}
		root = value
	}
	items, ok := root.([]any)
	if !ok {
		return nil, fmt.Errorf("管理资源列表不是数组")
	}
	return items, nil
}

func text(root any, path string) string {
	if path == "" {
		return ""
	}
	value, ok := driver.ResolvePath(root, path)
	if !ok || value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case json.Number, float64, bool:
		return fmt.Sprint(v)
	default:
		return ""
	}
}

func integer(root any, path string) int64 {
	value := text(root, path)
	if value == "" {
		return 0
	}
	n, _ := strconv.ParseInt(value, 10, 64)
	return n
}

func timestamp(root any, path string) *time.Time {
	value, ok := driver.ResolvePath(root, path)
	if !ok || value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return &t
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil
		}
		return unixTime(f)
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return nil
		}
		return unixTime(f)
	case float64:
		return unixTime(v)
	default:
		return nil
	}
}

func unixTime(value float64) *time.Time {
	if value <= 0 {
		return nil
	}
	if value > 1e15 {
		value /= 1e9
	} else if value > 1e12 {
		value /= 1e3
	}
	t := time.Unix(int64(value), 0).UTC()
	return &t
}

func normalizeState(root any, mapping driver.StateMap) AccountState {
	if mapping.Path == "" {
		return AccountUnknown
	}
	value, ok := driver.ResolvePath(root, mapping.Path)
	if !ok {
		return AccountUnknown
	}
	if len(mapping.Bool) > 0 {
		var key string
		switch v := value.(type) {
		case bool:
			key = strconv.FormatBool(v)
		case string:
			key = strings.ToLower(strings.TrimSpace(v))
		}
		if state, ok := mapping.Bool[key]; ok {
			return AccountState(state)
		}
	}
	word := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	for state, candidates := range mapping.States {
		for _, candidate := range candidates {
			if word == strings.ToLower(candidate) {
				return AccountState(state)
			}
		}
	}
	return AccountUnknown
}

func availability(root any, mapping driver.ResourceMapping, fetchedAt time.Time) Availability {
	result := Availability{State: normalizeState(root, mapping.State)}
	result.Reason = text(root, mapping.Message)
	result.NextAvailableAt = timestamp(root, mapping.NextAvailableAt)
	if result.NextAvailableAt == nil {
		result.NextAvailableAt = timestamp(root, mapping.CooldownUntil)
	}
	if seconds := integer(root, mapping.NextAvailableSeconds); seconds > 0 {
		t := fetchedAt.Add(time.Duration(seconds) * time.Second).UTC()
		result.NextAvailableAt = &t
	}
	// The quota reset and the account becoming usable are separate facts: an
	// account may be usable while its quota is still spent.
	result.ResetAt = timestamp(root, mapping.QuotaResetAt)
	if mapping.ResetPolicyKind != "" {
		result.Policy = &ResetPolicy{
			Kind:          mapping.ResetPolicyKind,
			PeriodSeconds: mapping.ResetPolicyPeriodSeconds,
			BackoffLevel:  mapping.ResetPolicyBackoffLevel,
		}
	}
	return result
}

func normalizeAccount(root any, mapping driver.ResourceMapping, fetchedAt time.Time) Account {
	return Account{
		ID: text(root, mapping.ID), Name: text(root, mapping.Name),
		Provider: text(root, mapping.Provider), Availability: availability(root, mapping, fetchedAt),
		Message: text(root, mapping.Message), Success: integer(root, mapping.Success),
		Failed: integer(root, mapping.Failed), Plan: text(root, mapping.Plan),
		Email: text(root, mapping.Email), Extra: extraFields(root, mappingPaths(mapping)),
	}
}

func normalizeBucket(root any, mapping driver.ResourceMapping) UsageBucket {
	start := timestamp(root, mapping.Start)
	end := timestamp(root, mapping.End)
	return UsageBucket{Start: valueTime(start), End: valueTime(end), Success: integer(root, mapping.Success), Failed: integer(root, mapping.Failed)}
}

func normalizeNotice(root any, mapping driver.ResourceMapping) Notice {
	return Notice{ID: text(root, mapping.ID), Title: text(root, mapping.Title),
		Level: text(root, mapping.Level), StartsAt: timestamp(root, mapping.StartsAt),
		EndsAt: timestamp(root, mapping.EndsAt), Content: text(root, mapping.Content)}
}

func valueTime(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}

func mappingPaths(mapping driver.ResourceMapping) []string {
	return []string{mapping.ID, mapping.Name, mapping.Provider, mapping.State.Path, mapping.Message,
		mapping.CooldownUntil, mapping.NextAvailableAt, mapping.NextAvailableSeconds, mapping.Success,
		mapping.Failed, mapping.Plan, mapping.Email}
}

func extraFields(root any, mapped []string) map[string]any {
	object, ok := root.(map[string]any)
	if !ok {
		return nil
	}
	used := map[string]bool{}
	for _, path := range mapped {
		if i := strings.IndexAny(path, ".["); i >= 0 {
			path = path[:i]
		}
		used[path] = true
	}
	var extra map[string]any
	for key, value := range object {
		if used[key] {
			continue
		}
		if extra == nil {
			extra = map[string]any{}
		}
		extra[key] = value
	}
	return extra
}
