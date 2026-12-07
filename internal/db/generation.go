package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/gen"
)

// SaveGenerationTask inserts or updates a generation task.
func (s *Store) SaveGenerationTask(task *gen.GenerationTask) error {
	if task == nil || task.ID == "" {
		return fmt.Errorf("generation task requires an id")
	}
	artifacts, _ := json.Marshal(task.Artifacts)
	extra, _ := json.Marshal(task.Extra)
	if len(extra) == 0 {
		extra = []byte("{}")
	}
	consumed, _ := json.Marshal(task.Consumed)
	if len(consumed) == 0 || string(consumed) == "null" {
		consumed = []byte("null")
	}
	_, err := s.db.ExecContext(context.Background(), `
		INSERT INTO generation_tasks (
			id, request_id, kind, mode, model, prompt, state, progress,
			artifacts, error, upstream_provider_id, upstream_task_id,
			upstream_poll_path, upstream_cancel_path,
			provider_id, provider_name, api_key_id,
			cost_usd, cost_known, consumed, latency_ms,
			poll_count, next_poll_at, idempotency_key, extra,
			created_at, updated_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			state = excluded.state,
			progress = excluded.progress,
			artifacts = excluded.artifacts,
			error = excluded.error,
			upstream_task_id = excluded.upstream_task_id,
			upstream_poll_path = excluded.upstream_poll_path,
			upstream_cancel_path = excluded.upstream_cancel_path,
			provider_id = excluded.provider_id,
			provider_name = excluded.provider_name,
			cost_usd = excluded.cost_usd,
			cost_known = excluded.cost_known,
			consumed = excluded.consumed,
			latency_ms = excluded.latency_ms,
			poll_count = excluded.poll_count,
			next_poll_at = excluded.next_poll_at,
			extra = excluded.extra,
			updated_at = excluded.updated_at,
			finished_at = excluded.finished_at
	`, task.ID, task.RequestID, task.Kind, task.Mode, task.Model, task.Prompt,
		string(task.State), task.Progress, string(artifacts), task.Error,
		task.Upstream.ProviderID, task.Upstream.TaskID, task.Upstream.PollPath, task.Upstream.CancelPath,
		task.ProviderID, task.ProviderName, task.APIKeyID,
		task.CostUSD, task.CostKnown, string(consumed), task.LatencyMs,
		task.PollCount, task.NextPollAt, task.IdempotencyKey, string(extra),
		task.CreatedAt, task.UpdatedAt, task.FinishedAt)
	return err
}

// GetGenerationTask returns one task.
func (s *Store) GetGenerationTask(id string) (*gen.GenerationTask, error) {
	row := s.db.QueryRow(generationTaskSelect+" WHERE id = ?", id)
	task, err := scanGenerationTask(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return task, err
}

// generationTaskSelect lists every column in the order scanGenerationTask reads.
const generationTaskSelect = `
	SELECT id, request_id, kind, mode, model, prompt, state, progress,
	       artifacts, error, upstream_provider_id, upstream_task_id,
	       upstream_poll_path, upstream_cancel_path,
	       provider_id, provider_name, api_key_id,
	       cost_usd, cost_known, consumed, latency_ms,
	       poll_count, next_poll_at, idempotency_key, extra,
	       created_at, updated_at, finished_at
	FROM generation_tasks`

// scanner is satisfied by both sql.Row and sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// scanGenerationTask reads one task row.
//
// The query, the row scan and the JSON decoding live in one place so a new
// column cannot be added to the query without being read here.
func scanGenerationTask(row scanner) (*gen.GenerationTask, error) {
	var task gen.GenerationTask
	var artifactsStr, extraStr, consumedStr string
	var nextPollAt, finishedAt sql.NullTime
	if err := row.Scan(
		&task.ID, &task.RequestID, &task.Kind, &task.Mode, &task.Model, &task.Prompt,
		&task.State, &task.Progress, &artifactsStr, &task.Error,
		&task.Upstream.ProviderID, &task.Upstream.TaskID, &task.Upstream.PollPath, &task.Upstream.CancelPath,
		&task.ProviderID, &task.ProviderName, &task.APIKeyID,
		&task.CostUSD, &task.CostKnown, &consumedStr, &task.LatencyMs,
		&task.PollCount, &nextPollAt, &task.IdempotencyKey, &extraStr,
		&task.CreatedAt, &task.UpdatedAt, &finishedAt,
	); err != nil {
		return nil, err
	}
	if artifactsStr != "" {
		_ = json.Unmarshal([]byte(artifactsStr), &task.Artifacts)
	}
	if consumedStr != "" && consumedStr != "null" {
		var consumed gen.ConsumedAmount
		if json.Unmarshal([]byte(consumedStr), &consumed) == nil {
			task.Consumed = &consumed
		}
	}
	if extraStr != "" && extraStr != "{}" {
		_ = json.Unmarshal([]byte(extraStr), &task.Extra)
	}
	if nextPollAt.Valid {
		value := nextPollAt.Time
		task.NextPollAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		task.FinishedAt = &value
	}
	return &task, nil
}

// ListGenerationTasks returns tasks matching the filter, newest first.
func (s *Store) ListGenerationTasks(filter gen.TaskFilter) ([]gen.GenerationTask, int, error) {
	where := []string{}
	args := []any{}
	if filter.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, filter.Kind)
	}
	if filter.State != "" {
		where = append(where, "state = ?")
		args = append(args, filter.State)
	}
	if filter.Model != "" {
		where = append(where, "model = ?")
		args = append(args, filter.Model)
	}
	if filter.ProviderID != "" {
		where = append(where, "provider_id = ?")
		args = append(args, filter.ProviderID)
	}
	if filter.APIKeyID != "" {
		where = append(where, "api_key_id = ?")
		args = append(args, filter.APIKeyID)
	}
	if filter.Since != nil {
		where = append(where, "created_at >= ?")
		args = append(args, *filter.Since)
	}
	if filter.Until != nil {
		where = append(where, "created_at <= ?")
		args = append(args, *filter.Until)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM generation_tasks"+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := generationTaskSelect + clause + " ORDER BY created_at DESC LIMIT ? OFFSET ?"
	args = append(args, limit, filter.Offset)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []gen.GenerationTask
	for rows.Next() {
		task, err := scanGenerationTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *task)
	}
	return out, total, rows.Err()
}

// DueGenerationTasks returns tasks whose poll is due.
func (s *Store) DueGenerationTasks(now time.Time, limit int) ([]gen.GenerationTask, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(generationTaskSelect+`
		WHERE state IN (?, ?) AND next_poll_at IS NOT NULL AND next_poll_at <= ?
		ORDER BY next_poll_at ASC LIMIT ?`,
		string(gen.TaskSubmitted), string(gen.TaskRunning), now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []gen.GenerationTask
	for rows.Next() {
		task, err := scanGenerationTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *task)
	}
	return out, rows.Err()
}

// FindGenerationTaskByIdempotencyKey returns a task submitted with the same key.
func (s *Store) FindGenerationTaskByIdempotencyKey(key, apiKeyID string) (*gen.GenerationTask, error) {
	if key == "" {
		return nil, nil
	}
	row := s.db.QueryRow(generationTaskSelect+" WHERE idempotency_key = ? AND api_key_id = ? LIMIT 1", key, apiKeyID)
	task, err := scanGenerationTask(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return task, err
}

// DeleteGenerationTask removes a task and its transition history.
//
// The artifacts on disk are removed by the caller, which knows where they live.
func (s *Store) DeleteGenerationTask(id string) error {
	if id == "" {
		return fmt.Errorf("generation task id is required")
	}
	if _, err := s.db.ExecContext(context.Background(),
		"DELETE FROM generation_task_events WHERE task_id = ?", id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(context.Background(),
		"DELETE FROM generation_tasks WHERE id = ?", id)
	return err
}

// OldestGenerationTasks returns the least recently created tasks, oldest first.
//
// The caller uses it to reclaim stored artifacts once the media directory
// grows past its budget.
func (s *Store) OldestGenerationTasks(limit int) ([]gen.GenerationTask, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.Query(generationTaskSelect+
		" ORDER BY created_at ASC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []gen.GenerationTask
	for rows.Next() {
		task, err := scanGenerationTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *task)
	}
	return out, rows.Err()
}

// SaveGenerationTaskEvent records a state transition.
func (s *Store) SaveGenerationTaskEvent(event gen.TaskEvent) error {
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	_, err := s.db.ExecContext(context.Background(), `
		INSERT INTO generation_task_events (task_id, from_state, to_state, progress, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, event.TaskID, string(event.From), string(event.To), event.Progress, event.Message, event.CreatedAt)
	return err
}

// ListGenerationTaskEvents returns the transition history of a task.
func (s *Store) ListGenerationTaskEvents(taskID string) ([]gen.TaskEvent, error) {
	rows, err := s.db.Query(`
		SELECT task_id, from_state, to_state, progress, message, created_at
		FROM generation_task_events WHERE task_id = ? ORDER BY created_at ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []gen.TaskEvent
	for rows.Next() {
		var event gen.TaskEvent
		if err := rows.Scan(&event.TaskID, &event.From, &event.To, &event.Progress, &event.Message, &event.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}
