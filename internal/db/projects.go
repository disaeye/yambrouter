package db

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/yambrouter/yambrouter/internal/model"
)

// ----------------- Projects -----------------

// CreateProject inserts a project.
func (s *Store) CreateProject(p *model.Project) error {
	if p.ID == "" {
		p.ID = "prj_" + uuid.NewString()[:8]
	}
	now := time.Now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Status == "" {
		p.Status = "active"
	}
	_, err := s.db.Exec(`
		INSERT INTO projects (
			id, name, description, token_quota, cost_quota_usd,
			rate_limit_rpm, concurrency_limit, status, expires_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.ID, p.Name, p.Description, p.TokenQuota, p.CostQuotaUSD,
		p.RateLimitRPM, p.ConcurrencyLimit, p.Status, p.ExpiresAt,
		p.CreatedAt, p.UpdatedAt)
	if err == nil {
		s.invalidate()
	}
	return err
}

// projectColumns is qualified with the `p` alias: both projects and
// project_usage carry an updated_at column, so an unqualified list is ambiguous
// in the JOIN below.
const projectColumns = `p.id, p.name, COALESCE(p.description, ''), p.token_quota,
	COALESCE(p.cost_quota_usd, 0), COALESCE(p.rate_limit_rpm, 0),
	COALESCE(p.concurrency_limit, 0), p.status, p.expires_at, p.created_at, p.updated_at`

func scanProject(sc rowScanner, p *model.Project) error {
	return sc.Scan(&p.ID, &p.Name, &p.Description, &p.TokenQuota,
		&p.CostQuotaUSD, &p.RateLimitRPM, &p.ConcurrencyLimit,
		&p.Status, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt)
}

// ListProjects returns all projects with their settled usage folded in.
func (s *Store) ListProjects() ([]model.Project, error) {
	rows, err := s.db.Query(`
		SELECT ` + projectColumns + `,
		       COALESCE(u.committed_tokens, 0), COALESCE(u.committed_cost_usd, 0)
		FROM projects p
		LEFT JOIN project_usage u ON u.project_id = p.id
		ORDER BY p.created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Project
	for rows.Next() {
		var p model.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.TokenQuota,
			&p.CostQuotaUSD, &p.RateLimitRPM, &p.ConcurrencyLimit,
			&p.Status, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt,
			&p.TokensUsed, &p.CostUsedUSD); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProject returns a project by ID, or nil when absent.
func (s *Store) GetProject(id string) (*model.Project, error) {
	if id == "" {
		return nil, nil
	}
	row := s.db.QueryRow(`
		SELECT `+projectColumns+`,
		       COALESCE(u.committed_tokens, 0), COALESCE(u.committed_cost_usd, 0)
		FROM projects p
		LEFT JOIN project_usage u ON u.project_id = p.id
		WHERE p.id = ?
	`, id)
	var p model.Project
	if err := row.Scan(&p.ID, &p.Name, &p.Description, &p.TokenQuota,
		&p.CostQuotaUSD, &p.RateLimitRPM, &p.ConcurrencyLimit,
		&p.Status, &p.ExpiresAt, &p.CreatedAt, &p.UpdatedAt,
		&p.TokensUsed, &p.CostUsedUSD); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

// UpdateProject replaces a project's mutable configuration.
func (s *Store) UpdateProject(p *model.Project) error {
	p.UpdatedAt = time.Now()
	_, err := s.db.Exec(`
		UPDATE projects SET
			name = ?, description = ?, token_quota = ?, cost_quota_usd = ?,
			rate_limit_rpm = ?, concurrency_limit = ?, status = ?,
			expires_at = ?, updated_at = ?
		WHERE id = ?
	`, p.Name, p.Description, p.TokenQuota, p.CostQuotaUSD,
		p.RateLimitRPM, p.ConcurrencyLimit, p.Status, p.ExpiresAt,
		p.UpdatedAt, p.ID)
	if err == nil {
		s.invalidate()
	}
	return err
}

// DeleteProject removes a project.
//
// Member keys are detached rather than deleted: deleting a team's project must
// not silently destroy its credentials, and the operator can then reassign or
// remove them deliberately.
func (s *Store) DeleteProject(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE api_keys SET project_id = '' WHERE project_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM project_usage WHERE project_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM projects WHERE id = ?", id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidate()
	return nil
}

// ProjectUsageOf reports a project's consumption and how many keys it holds.
func (s *Store) ProjectUsageOf(id string) (*model.ProjectUsage, error) {
	p, err := s.GetProject(id)
	if err != nil || p == nil {
		return nil, err
	}
	var keyCount int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM api_keys WHERE project_id = ?", id).Scan(&keyCount); err != nil {
		return nil, err
	}
	u := &model.ProjectUsage{
		ProjectID:   p.ID,
		ProjectName: p.Name,
		KeyCount:    keyCount,
		TokensUsed:  p.TokensUsed,
		TokenQuota:  p.TokenQuota,
		CostUsedUSD: p.CostUsedUSD,
		CostQuota:   p.CostQuotaUSD,
	}
	if p.TokenQuota > 0 {
		u.UsagePercent = float64(p.TokensUsed) / float64(p.TokenQuota) * 100
		if u.UsagePercent > 100 {
			u.UsagePercent = 100
		}
		u.IsDepleted = p.TokensUsed >= p.TokenQuota
	}
	return u, nil
}

// ListProjectsWithUsage returns every project with its aggregated usage, which
// is what the console renders.
func (s *Store) ListProjectsWithUsage() ([]model.ProjectUsage, error) {
	projects, err := s.ListProjects()
	if err != nil {
		return nil, err
	}
	out := make([]model.ProjectUsage, 0, len(projects))
	for _, p := range projects {
		u := model.ProjectUsage{
			ProjectID:        p.ID,
			ProjectName:      p.Name,
			TokensUsed:       p.TokensUsed,
			TokenQuota:       p.TokenQuota,
			CostUsedUSD:      p.CostUsedUSD,
			CostQuota:        p.CostQuotaUSD,
			Status:           p.Status,
			ExpiresAt:        p.ExpiresAt,
			RateLimitRPM:     p.RateLimitRPM,
			ConcurrencyLimit: p.ConcurrencyLimit,
			IsUnlimited:      p.TokenQuota <= 0 && p.CostQuotaUSD <= 0,
		}
		if p.TokenQuota > 0 {
			u.TokenRemaining = p.TokenQuota - p.TokensUsed
			if u.TokenRemaining < 0 {
				u.TokenRemaining = 0
			}
		}
		if p.CostQuotaUSD > 0 {
			u.CostRemaining = p.CostQuotaUSD - p.CostUsedUSD
			if u.CostRemaining < 0 {
				u.CostRemaining = 0
			}
		}
		if p.TokenQuota > 0 {
			u.UsagePercent = float64(p.TokensUsed) / float64(p.TokenQuota) * 100
			if u.UsagePercent > 100 {
				u.UsagePercent = 100
			}
			u.IsDepleted = p.TokensUsed >= p.TokenQuota
		}
		out = append(out, u)
	}
	return out, nil
}

// CountProjectKeys returns how many keys belong to a project.
func (s *Store) CountProjectKeys(id string) (int, error) {
	var n int
	err := s.db.QueryRow("SELECT COUNT(*) FROM api_keys WHERE project_id = ?", id).Scan(&n)
	return n, err
}

// ReserveProjectTokens atomically reserves tokens against a project's shared
// budget. A zero quota means unlimited.
//
// The returned bool is false when the reservation would exceed the budget. It
// mirrors ReserveApiKeyTokens so the request path handles both identically, and
// the check-plus-reserve happens inside one transaction so two concurrent
// requests from different keys in the same project cannot both observe the
// same remaining budget and overspend it.
func (s *Store) ReserveProjectTokens(ctx context.Context, projectID string, estimate int64) (bool, error) {
	if projectID == "" || estimate <= 0 {
		return true, nil
	}
	now := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var quota int64
	if err := tx.QueryRowContext(ctx,
		"SELECT token_quota FROM projects WHERE id = ? AND status = 'active'", projectID).Scan(&quota); err != nil {
		if err == sql.ErrNoRows {
			// A key pointing at a missing or disabled project must not be able
			// to spend: silently allowing it would turn project suspension into
			// a no-op.
			return false, nil
		}
		return false, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO project_usage (project_id, committed_tokens, committed_cost_usd, reserved_tokens, updated_at)
		VALUES (?, 0, 0, 0, ?)
		ON CONFLICT(project_id) DO NOTHING
	`, projectID, now); err != nil {
		return false, err
	}

	if quota > 0 {
		res, err := tx.ExecContext(ctx, `
			UPDATE project_usage
			SET reserved_tokens = reserved_tokens + ?, updated_at = ?
			WHERE project_id = ?
			  AND committed_tokens + reserved_tokens + ? <= ?
		`, estimate, now, projectID, estimate, quota)
		if err != nil {
			return false, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if affected == 0 {
			return false, nil
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SettleProjectTokens converts a reservation into committed usage (and charges
// optional cost against the project's cost budget).
func (s *Store) SettleProjectTokens(ctx context.Context, projectID string, reserved, actual int64, costUSD float64) error {
	if projectID == "" {
		return nil
	}
	if reserved < 0 {
		reserved = 0
	}
	if actual < 0 {
		actual = 0
	}
	if costUSD < 0 {
		costUSD = 0
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO project_usage (project_id, committed_tokens, committed_cost_usd, reserved_tokens, updated_at)
		VALUES (?, ?, ?, 0, ?)
		ON CONFLICT(project_id) DO UPDATE SET
			committed_tokens = project_usage.committed_tokens + excluded.committed_tokens,
			committed_cost_usd = project_usage.committed_cost_usd + excluded.committed_cost_usd,
			reserved_tokens = MAX(0, project_usage.reserved_tokens - ?),
			updated_at = excluded.updated_at
	`, projectID, actual, costUSD, time.Now(), reserved)
	return err
}

// ReleaseProjectReservation returns reserved tokens without committing usage,
// used when a request fails before producing billable output.
func (s *Store) ReleaseProjectReservation(ctx context.Context, projectID string, reserved int64) error {
	if projectID == "" || reserved <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE project_usage
		SET reserved_tokens = MAX(0, reserved_tokens - ?), updated_at = ?
		WHERE project_id = ?
	`, reserved, time.Now(), projectID)
	return err
}

// ReconcileProjectReservations clears reservations leaked by a process that
// died mid-request. Without this a crash permanently holds a team's budget.
func (s *Store) ReconcileProjectReservations(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE project_usage SET reserved_tokens = 0 WHERE reserved_tokens > 0
	`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// StartProjectReservationReaper periodically releases team-budget
// reservations that outlived any plausible request. It stops when ctx is done.
func (s *Store) StartProjectReservationReaper(ctx context.Context, maxAge, interval time.Duration) {
	if maxAge <= 0 || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := s.ReleaseStaleProjectReservations(ctx, maxAge); err != nil {
					log.Printf("[db] failed to release stale project reservations: %v", err)
				}
			}
		}
	}()
}

// ReleaseStaleProjectReservations returns reservations older than maxAge, so a
// long-running request cannot hold a project's budget indefinitely.
func (s *Store) ReleaseStaleProjectReservations(ctx context.Context, maxAge time.Duration) (int64, error) {
	cutoff := time.Now().Add(-maxAge)
	res, err := s.db.ExecContext(ctx, `
		UPDATE project_usage
		SET reserved_tokens = 0, updated_at = ?
		WHERE reserved_tokens > 0 AND updated_at < ?
	`, time.Now(), cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ListApiKeysByProject returns the keys belonging to a project.
func (s *Store) ListApiKeysByProject(projectID string) ([]model.ApiKey, error) {
	all, err := s.ListApiKeys()
	if err != nil {
		return nil, err
	}
	out := make([]model.ApiKey, 0, len(all))
	for _, k := range all {
		if k.ProjectID == projectID {
			out = append(out, k)
		}
	}
	return out, nil
}

// ResetProjectUsage clears a project's accumulated usage.
//
// A quota usually represents a per-period allowance, so an operator must be
// able to start a new period without deleting the project — deletion would
// detach every member key and invalidate its clients. Reservations are cleared
// too: a stale in-flight reservation from before the reset would otherwise
// make the fresh budget look partly spent.
func (s *Store) ResetProjectUsage(ctx context.Context, projectID string) error {
	if projectID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE project_usage
		SET committed_tokens = 0, committed_cost_usd = 0, reserved_tokens = 0, updated_at = ?
		WHERE project_id = ?
	`, time.Now(), projectID)
	return err
}

// ProjectSeries returns request counts and failures for one project over time.
//
// It joins through the member keys because a request records only the key that
// made it. The result feeds the project detail trend; latency percentiles are
// intentionally left out here because the trend only shows volume and errors.
func (s *Store) ProjectSeries(projectID string, since time.Time, bucketMinutes int) ([]OverviewBucket, error) {
	if bucketMinutes <= 0 {
		bucketMinutes = 60
	}
	bucketDur := time.Duration(bucketMinutes) * time.Minute
	count := int(time.Since(since)/bucketDur) + 1
	if count < 1 {
		count = 1
	}
	if count > 720 {
		count = 720
	}

	buckets := make([]OverviewBucket, count)
	for i := range buckets {
		buckets[i].Bucket = since.Add(time.Duration(i) * bucketDur)
	}

	rows, err := s.db.Query(`
		SELECT d.created_at, d.status_code
		FROM decision_logs d
		JOIN api_keys k ON k.id = d.api_key_id
		WHERE k.project_id = ? AND d.created_at >= ?
		ORDER BY d.created_at ASC`, projectID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var at time.Time
		var status int
		if err := rows.Scan(&at, &status); err != nil {
			return nil, err
		}
		idx := int(at.Sub(since) / bucketDur)
		if idx < 0 {
			idx = 0
		}
		if idx >= count {
			idx = count - 1
		}
		buckets[idx].Requests++
		if status >= 400 {
			buckets[idx].Errors++
		}
	}
	return buckets, rows.Err()
}
