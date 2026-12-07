package db

import (
	"context"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// CostQuery selects what to report.
type CostQuery struct {
	// Since bounds the window start. Zero means "all time".
	Since time.Time
	// Until bounds the window end. Zero means "now".
	Until time.Time
	// Limit caps each breakdown's length. Zero uses a default.
	Limit int
}

// DefaultCostBucketLimit keeps a report readable when there are many models.
const DefaultCostBucketLimit = 20

// CostReport aggregates spend over a window.
//
// Amounts come from the cost columns written at request time, so this is a pure
// read: no pricing happens here, and a request that could not be priced at the
// time is not retroactively priced with today's table. That is deliberate —
// re-pricing history would silently rewrite past bills whenever a price changed.
func (s *Store) CostReport(ctx context.Context, q CostQuery) (*model.CostReport, error) {
	until := q.Until
	if until.IsZero() {
		until = time.Now()
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultCostBucketLimit
	}

	where := "WHERE created_at <= ?"
	args := []any{until}
	if !q.Since.IsZero() {
		where += " AND created_at >= ?"
		args = append(args, q.Since)
	}

	rep := &model.CostReport{
		Window: model.CostWindow{Since: q.Since, Until: until},
	}
	if !q.Since.IsZero() {
		rep.Window.Hours = until.Sub(q.Since).Hours()
	}

	// Totals.
	row := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cost_usd), 0),
		       COUNT(*),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(completion_tokens), 0)
		FROM decision_logs `+where, args...)
	if err := row.Scan(&rep.Total, &rep.Requests, &rep.PromptTokens, &rep.CompletionTokens); err != nil {
		return nil, err
	}

	// Cache savings. Counting them apart from Total keeps "spent" and "avoided"
	// from being added together into a number that means nothing.
	_ = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cached_tokens), 0) FROM decision_logs `+where, args...).
		Scan(&rep.TotalSavedTokens)

	// Unpriced requests: those with a known=false row. Counting them is what
	// makes the total trustworthy, because it says how much is missing.
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM decision_logs `+where+` AND cost_known = 0`, args...).
		Scan(&rep.Unpriced); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT model_requested, COUNT(*) FROM decision_logs `+where+` AND cost_known = 0
		GROUP BY model_requested ORDER BY COUNT(*) DESC LIMIT ?`, append(args, limit)...)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var name string
			var n int64
			if rows.Scan(&name, &n) == nil && name != "" {
				rep.UnpricedModels = append(rep.UnpricedModels, name)
			}
		}
	}

	buckets := []struct {
		expr  string
		dest  *[]model.CostBucket
		label string
	}{
		{"model_requested", &rep.ByModel, "model"},
		{"COALESCE(NULLIF(final_provider_name, ''), final_provider_id)", &rep.ByProvider, "provider"},
		{"COALESCE(NULLIF(api_key_id, ''), '(no key)')", &rep.ByKey, "key"},
		{"COALESCE(NULLIF(request_kind, ''), 'chat')", &rep.ByKind, "kind"},
	}
	for _, b := range buckets {
		list, berr := s.costBuckets(ctx, b.expr, where, args, limit)
		if berr != nil {
			return nil, berr
		}
		*b.dest = list
	}

	// Project spend needs a join through the key that made the request. The
	// shared where clause qualifies created_at because projects also has one.
	projectWhere := strings.ReplaceAll(where, "created_at", "d.created_at")
	projectRows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(p.name, ''), COALESCE(SUM(d.cost_usd), 0), COUNT(*),
		       COALESCE(SUM(d.prompt_tokens + d.completion_tokens), 0),
		       SUM(CASE WHEN d.cost_known = 0 THEN 1 ELSE 0 END)
		FROM decision_logs d
		LEFT JOIN api_keys k ON k.id = d.api_key_id
		LEFT JOIN projects p ON p.id = k.project_id
		`+projectWhere+`
		GROUP BY 1 ORDER BY 2 DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer projectRows.Close()
	for projectRows.Next() {
		var bucket model.CostBucket
		if err := projectRows.Scan(&bucket.Name, &bucket.Cost, &bucket.Requests, &bucket.Tokens, &bucket.Unpriced); err != nil {
			return nil, err
		}
		if bucket.Name == "" {
			bucket.Name = "未归属项目"
		}
		rep.ByProject = append(rep.ByProject, bucket)
	}
	if err := projectRows.Err(); err != nil {
		return nil, err
	}

	// Cost trend. The bucket size follows the window so a short investigation
	// keeps resolution and a monthly view stays readable.
	rep.BucketMinutes = 60
	if !q.Since.IsZero() {
		duration := until.Sub(q.Since)
		switch {
		case duration <= 6*time.Hour:
			rep.BucketMinutes = 5
		case duration > 48*time.Hour:
			rep.BucketMinutes = 240
		}
		bucketDur := time.Duration(rep.BucketMinutes) * time.Minute
		count := int(duration/bucketDur) + 1
		if count < 1 {
			count = 1
		}
		if count > 720 {
			count = 720
		}
		series := make([]model.CostSeriesPoint, count)
		for i := range series {
			series[i].Bucket = q.Since.Add(time.Duration(i) * bucketDur)
		}
		seriesRows, err := s.db.QueryContext(ctx, `
			SELECT created_at, COALESCE(cost_usd, 0) FROM decision_logs `+where+` ORDER BY created_at ASC`, args...)
		if err != nil {
			return nil, err
		}
		defer seriesRows.Close()
		for seriesRows.Next() {
			var at time.Time
			var cost float64
			if err := seriesRows.Scan(&at, &cost); err != nil {
				return nil, err
			}
			idx := int(at.Sub(q.Since) / bucketDur)
			if idx < 0 {
				idx = 0
			}
			if idx >= count {
				idx = count - 1
			}
			series[idx].Cost += cost
			series[idx].Requests++
		}
		if err := seriesRows.Err(); err != nil {
			return nil, err
		}
		rep.Series = series
	}

	// Value the avoided tokens at the blended rate actually observed, which is
	// the only defensible estimate without a per-request price on the cache hit.
	if rep.TotalSavedTokens > 0 && rep.PromptTokens+rep.CompletionTokens > 0 {
		perToken := rep.Total / float64(rep.PromptTokens+rep.CompletionTokens)
		rep.SavedUSD = perToken * float64(rep.TotalSavedTokens)
	}
	return rep, nil
}

// costBuckets groups cost by one expression.
func (s *Store) costBuckets(ctx context.Context, expr, where string, args []any, limit int) ([]model.CostBucket, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+expr+` AS name,
		       COALESCE(SUM(cost_usd), 0),
		       COUNT(*),
		       COALESCE(SUM(prompt_tokens + completion_tokens), 0),
		       SUM(CASE WHEN cost_known = 0 THEN 1 ELSE 0 END)
		FROM decision_logs `+where+`
		GROUP BY name
		ORDER BY 2 DESC
		LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.CostBucket{}
	for rows.Next() {
		var b model.CostBucket
		if err := rows.Scan(&b.Name, &b.Cost, &b.Requests, &b.Tokens, &b.Unpriced); err != nil {
			return nil, err
		}
		if b.Name == "" {
			b.Name = "(unknown)"
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListUnpricedModels returns every model seen without a known price.
//
// It is the actionable half of the cost report: each name is a row to add to the
// price table, and until it is added the reported total is an undercount.
func (s *Store) ListUnpricedModels(ctx context.Context, limit int) (map[string]int64, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT model_requested, COUNT(*) FROM decision_logs
		WHERE cost_known = 0 AND model_requested != ''
		GROUP BY model_requested ORDER BY COUNT(*) DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}

// costColumnsExist guards against reporting on a database that predates the
// cost columns being added. Reporting zeros from a missing column would look
// like "spend is zero" rather than "this database has no cost data".
func (s *Store) costColumnsExist(ctx context.Context) bool {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info(decision_logs)")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) == nil && name == "cost_usd" {
			return true
		}
	}
	return false
}

// HasCostData reports whether cost reporting is meaningful for this database.
func (s *Store) HasCostData(ctx context.Context) bool { return s.costColumnsExist(ctx) }
