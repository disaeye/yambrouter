package db

import (
	"context"
	"testing"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// TestCostReportSplitsSpendByRequestKind 验证生成与推理花费分开统计。
//
// 生成按件计费、推理按 token 计费，混在一个总数里就看不出钱花在哪。
func TestCostReportSplitsSpendByRequestKind(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()
	now := time.Now()

	chat := costLog("c1", "gpt-4o", 10.0, true, 1000, 500, now)
	chat.RequestKind = "chat"
	image := costLog("g1", "seedream-4.0", 0.04, true, 0, 0, now)
	image.RequestKind = "image"
	video := costLog("g2", "kling-v2", 0.20, true, 0, 0, now)
	video.RequestKind = "video"
	for _, log := range []*model.DecisionLog{chat, image, video} {
		if err := s.SaveDecisionLog(log); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := s.CostReport(context.Background(), CostQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ByKind) != 3 {
		t.Fatalf("by_kind: %+v", rep.ByKind)
	}
	byName := map[string]float64{}
	for _, bucket := range rep.ByKind {
		byName[bucket.Name] = bucket.Cost
	}
	if byName["chat"] != 10.0 {
		t.Errorf("chat spend = %v, want 10", byName["chat"])
	}
	if byName["image"] != 0.04 {
		t.Errorf("image spend = %v, want 0.04", byName["image"])
	}
	if byName["video"] != 0.20 {
		t.Errorf("video spend = %v, want 0.2", byName["video"])
	}
}

// TestAuditEntryLinksTheGenerationTask 验证审计条目关联生成任务。
//
// 断言从存储层回读，而不是信任接口响应：响应可以回显请求而未真正写入。
func TestAuditEntryLinksTheGenerationTask(t *testing.T) {
	s, _ := NewStore(":memory:")
	defer s.Close()

	log := costLog("t1", "seedream-4.0", 0.04, true, 0, 0, time.Now())
	log.RequestKind = "image"
	log.TaskID = "gen_abc123"
	log.FinalProviderID = "p1"
	log.FinalProviderName = "CPA"
	if err := s.SaveDecisionLog(log); err != nil {
		t.Fatal(err)
	}
	logs, _, err := s.ListDecisionLogs(DecisionLogFilter{}, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want 1 log, got %d", len(logs))
	}
	if logs[0].TaskID != "gen_abc123" {
		t.Errorf("task id = %q", logs[0].TaskID)
	}
	if logs[0].RequestKind != "image" {
		t.Errorf("request kind = %q", logs[0].RequestKind)
	}
}
