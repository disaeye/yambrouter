package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yambrouter/yambrouter/internal/model"
	_ "modernc.org/sqlite"
)

// Store handles embedded SQLite persistence with WAL mode.
type Store struct {
	db    *sql.DB
	cache registryCache
}

// NewStore opens and initializes SQLite DB at the given path.
func NewStore(dbPath string) (*Store, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create db directory: %w", err)
	}

	// SQLite connection string with WAL mode and busy_timeout
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-16384)&_pragma=mmap_size(67108864)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite db: %w", err)
	}

	db.SetMaxOpenConns(1) // Single writer for SQLite to ensure safety

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to migrate schema: %w", err)
	}

	return s, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping verifies that the SQLite connection is usable.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database is not initialized")
	}
	var one int
	return s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

func (s *Store) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		base_url TEXT NOT NULL,
		api_key TEXT NOT NULL,
		management_key TEXT NOT NULL DEFAULT '',
		driver TEXT NOT NULL DEFAULT 'generic',
		protocol TEXT NOT NULL DEFAULT 'anthropic',
		priority INTEGER NOT NULL DEFAULT 1,
		weight INTEGER NOT NULL DEFAULT 10,
		status TEXT NOT NULL DEFAULT 'active',
		concurrency_limit INTEGER DEFAULT 0,
		models_supported TEXT NOT NULL DEFAULT '',
		endpoints TEXT NOT NULL DEFAULT '',
		model_protocols TEXT NOT NULL DEFAULT '',
		meta TEXT NOT NULL DEFAULT '{}',
		quota TEXT NOT NULL DEFAULT '{}',
		last_latency_ms INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS route_rules (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		pattern TEXT NOT NULL,
		target_model TEXT NOT NULL,
		target_provider_ids TEXT NOT NULL,
		session_sticky INTEGER NOT NULL DEFAULT 1,
		request_kinds TEXT NOT NULL DEFAULT '[]',
		strategy TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS api_keys (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		key TEXT NOT NULL UNIQUE,
		role TEXT NOT NULL DEFAULT 'standard',
		models TEXT NOT NULL DEFAULT '',
		token_quota INTEGER NOT NULL DEFAULT 0,
		tokens_used INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		rate_limit_rpm INTEGER NOT NULL DEFAULT 0,
		rate_limit_tpm INTEGER NOT NULL DEFAULT 0,
		concurrency_limit INTEGER NOT NULL DEFAULT 0,
		budget_tokens INTEGER NOT NULL DEFAULT 0,
		budget_window_seconds INTEGER NOT NULL DEFAULT 0,
		expires_at DATETIME,
		project_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);

	-- Projects group keys under a shared budget so a team cannot bypass its
	-- allowance by minting more keys.
	CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		token_quota INTEGER NOT NULL DEFAULT 0,
		cost_quota_usd REAL NOT NULL DEFAULT 0,
		rate_limit_rpm INTEGER NOT NULL DEFAULT 0,
		concurrency_limit INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		expires_at DATETIME,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	-- Per-project settled usage, kept separate from the project row so the
	-- hot-path increment does not contend with project metadata edits.
	CREATE TABLE IF NOT EXISTS project_usage (
		project_id TEXT PRIMARY KEY,
		committed_tokens INTEGER NOT NULL DEFAULT 0,
		committed_cost_usd REAL NOT NULL DEFAULT 0,
		reserved_tokens INTEGER NOT NULL DEFAULT 0,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_api_keys_key ON api_keys(key);

	CREATE TABLE IF NOT EXISTS api_key_usage (
		api_key_id TEXT PRIMARY KEY,
		committed_tokens INTEGER NOT NULL DEFAULT 0,
		reserved_tokens INTEGER NOT NULL DEFAULT 0,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_api_key_usage_updated_at ON api_key_usage(updated_at);

	CREATE TABLE IF NOT EXISTS decision_logs (
		id TEXT PRIMARY KEY,
		request_id TEXT NOT NULL DEFAULT '',
		api_key_id TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL,
		client_ip TEXT NOT NULL,
		model_requested TEXT NOT NULL,
		model_resolved TEXT NOT NULL,
		final_provider_id TEXT NOT NULL,
		final_provider_name TEXT NOT NULL,
		decision_chain TEXT NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		completion_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		latency_ms INTEGER NOT NULL,
		status_code INTEGER NOT NULL,
		metadata TEXT NOT NULL DEFAULT '{}',
		cost_usd REAL NOT NULL DEFAULT 0,
		cost_known INTEGER NOT NULL DEFAULT 0,
		cost_breakdown TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_decision_logs_created_at ON decision_logs(created_at);
	CREATE INDEX IF NOT EXISTS idx_decision_logs_session_id ON decision_logs(session_id);

	-- Management actions record every upstream management call the console
	-- triggers, so an operator can see who disabled which account.
	CREATE TABLE IF NOT EXISTS management_actions (
		id TEXT PRIMARY KEY,
		actor TEXT NOT NULL DEFAULT '',
		provider_id TEXT NOT NULL DEFAULT '',
		resource_id TEXT NOT NULL DEFAULT '',
		action_id TEXT NOT NULL DEFAULT '',
		entity_id TEXT NOT NULL DEFAULT '',
		entity_name TEXT NOT NULL DEFAULT '',
		status_code INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		request TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_management_actions_created_at ON management_actions(created_at);
	CREATE INDEX IF NOT EXISTS idx_management_actions_provider_id ON management_actions(provider_id);

	-- Generation tasks track image and video generations. Synchronous and
	-- asynchronous generations share one table so the console renders them
	-- uniformly.
	CREATE TABLE IF NOT EXISTS generation_tasks (
		id TEXT PRIMARY KEY,
		request_id TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'image',
		mode TEXT NOT NULL DEFAULT 'sync',
		model TEXT NOT NULL DEFAULT '',
		prompt TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT 'submitted',
		progress REAL NOT NULL DEFAULT 0,
		artifacts TEXT NOT NULL DEFAULT '[]',
		error TEXT NOT NULL DEFAULT '',
		upstream_provider_id TEXT NOT NULL DEFAULT '',
		upstream_task_id TEXT NOT NULL DEFAULT '',
		upstream_poll_path TEXT NOT NULL DEFAULT '',
		upstream_cancel_path TEXT NOT NULL DEFAULT '',
		provider_id TEXT NOT NULL DEFAULT '',
		provider_name TEXT NOT NULL DEFAULT '',
		api_key_id TEXT NOT NULL DEFAULT '',
		cost_usd REAL NOT NULL DEFAULT 0,
		cost_known INTEGER NOT NULL DEFAULT 0,
		consumed TEXT NOT NULL DEFAULT 'null',
		latency_ms INTEGER NOT NULL DEFAULT 0,
		poll_count INTEGER NOT NULL DEFAULT 0,
		next_poll_at DATETIME,
		idempotency_key TEXT NOT NULL DEFAULT '',
		extra TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		finished_at DATETIME
	);
	CREATE INDEX IF NOT EXISTS idx_generation_tasks_created_at ON generation_tasks(created_at);
	CREATE INDEX IF NOT EXISTS idx_generation_tasks_state_poll ON generation_tasks(state, next_poll_at);
	CREATE INDEX IF NOT EXISTS idx_generation_tasks_provider_id ON generation_tasks(provider_id);
	CREATE INDEX IF NOT EXISTS idx_generation_tasks_idempotency ON generation_tasks(idempotency_key, api_key_id);

	CREATE TABLE IF NOT EXISTS generation_task_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id TEXT NOT NULL,
		from_state TEXT NOT NULL DEFAULT '',
		to_state TEXT NOT NULL DEFAULT '',
		progress REAL NOT NULL DEFAULT 0,
		message TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_generation_task_events_task_id ON generation_task_events(task_id);

	CREATE TABLE IF NOT EXISTS proxies (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		url TEXT NOT NULL,
		no_proxy TEXT NOT NULL DEFAULT '',
		remark TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'active',
		last_latency_ms INTEGER NOT NULL DEFAULT 0,
		last_check_at DATETIME,
		last_error TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Backward compatibility: ensure decision_logs has api_key_id column if table already existed
	checkColumn := func(table, col string) bool {
		rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dfltValue sql.NullString
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err == nil {
				if name == col {
					return true
				}
			}
		}
		return false
	}

	if !checkColumn("decision_logs", "api_key_id") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN api_key_id TEXT NOT NULL DEFAULT ''")
		_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_decision_logs_api_key_id ON decision_logs(api_key_id)")
	}

	if !checkColumn("providers", "meta") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN meta TEXT NOT NULL DEFAULT '{}'")
	}

	if !checkColumn("decision_logs", "metadata") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN metadata TEXT NOT NULL DEFAULT '{}'")
	}
	if !checkColumn("decision_logs", "request_id") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN request_id TEXT NOT NULL DEFAULT ''")
		_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_decision_logs_request_id ON decision_logs(request_id)")
	}
	// Cost columns. cost_known separates "this request cost nothing" from "this
	// model has no price", which a bare REAL defaulting to 0 cannot express.
	if !checkColumn("decision_logs", "cost_usd") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0")
	}
	if !checkColumn("decision_logs", "cost_known") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN cost_known INTEGER NOT NULL DEFAULT 0")
	}
	if !checkColumn("decision_logs", "cost_breakdown") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN cost_breakdown TEXT NOT NULL DEFAULT ''")
	}
	// Generation columns. request_kind separates generation spend from
	// inference spend, and task_id links the entry to the generation task.
	if !checkColumn("decision_logs", "request_kind") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN request_kind TEXT NOT NULL DEFAULT ''")
	}
	if !checkColumn("decision_logs", "task_id") {
		_, _ = s.db.Exec("ALTER TABLE decision_logs ADD COLUMN task_id TEXT NOT NULL DEFAULT ''")
		_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_decision_logs_task_id ON decision_logs(task_id)")
	}
	if !checkColumn("api_keys", "project_id") {
		_, _ = s.db.Exec("ALTER TABLE api_keys ADD COLUMN project_id TEXT NOT NULL DEFAULT ''")
		_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_api_keys_project_id ON api_keys(project_id)")
	}
	if !checkColumn("providers", "driver") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN driver TEXT NOT NULL DEFAULT 'generic'")
	}
	if !checkColumn("providers", "management_key") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN management_key TEXT NOT NULL DEFAULT ''")
	}
	// Route rules may be limited to specific request types, so a text rewrite
	// does not also rewrite a generation request for the same model name.
	if !checkColumn("route_rules", "request_kinds") {
		_, _ = s.db.Exec("ALTER TABLE route_rules ADD COLUMN request_kinds TEXT NOT NULL DEFAULT '[]'")
	}
	if !checkColumn("route_rules", "strategy") {
		_, _ = s.db.Exec("ALTER TABLE route_rules ADD COLUMN strategy TEXT NOT NULL DEFAULT ''")
	}
	// Rules carry an updated_at so two console sessions editing the same rule
	// can detect a conflict instead of silently overwriting each other.
	if !checkColumn("route_rules", "updated_at") {
		_, _ = s.db.Exec("ALTER TABLE route_rules ADD COLUMN updated_at DATETIME NOT NULL DEFAULT '0001-01-01 00:00:00'")
		_, _ = s.db.Exec("UPDATE route_rules SET updated_at = created_at")
	}
	// The upstream-reported consumption of a generation, kept apart from the
	// gateway's own price so a billing mismatch is visible.
	if !checkColumn("generation_tasks", "consumed") {
		_, _ = s.db.Exec("ALTER TABLE generation_tasks ADD COLUMN consumed TEXT NOT NULL DEFAULT 'null'")
	}
	if !checkColumn("api_keys", "models") {
		_, _ = s.db.Exec("ALTER TABLE api_keys ADD COLUMN models TEXT NOT NULL DEFAULT ''")
	}
	for _, col := range []struct{ name, ddl string }{
		{"rate_limit_rpm", "INTEGER NOT NULL DEFAULT 0"},
		{"rate_limit_tpm", "INTEGER NOT NULL DEFAULT 0"},
		{"concurrency_limit", "INTEGER NOT NULL DEFAULT 0"},
		{"budget_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"budget_window_seconds", "INTEGER NOT NULL DEFAULT 0"},
		{"expires_at", "DATETIME"},
	} {
		if !checkColumn("api_keys", col.name) {
			_, _ = s.db.Exec("ALTER TABLE api_keys ADD COLUMN " + col.name + " " + col.ddl)
		}
	}
	if !checkColumn("providers", "quota") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN quota TEXT NOT NULL DEFAULT '{}'")
	}
	if !checkColumn("providers", "last_latency_ms") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN last_latency_ms INTEGER NOT NULL DEFAULT 0")
	}
	// Capability surfaces. Existing rows keep an empty value, which the router
	// interprets as "derive the surface from the Protocol field", so no data
	// migration is required.
	if !checkColumn("providers", "endpoints") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN endpoints TEXT NOT NULL DEFAULT ''")
	}
	if !checkColumn("providers", "model_protocols") {
		_, _ = s.db.Exec("ALTER TABLE providers ADD COLUMN model_protocols TEXT NOT NULL DEFAULT ''")
	}
	// Preserve usage accumulated by existing installations before usage became
	// independent from retention-pruned decision logs.
	if _, err := s.db.Exec(`
		INSERT INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
		SELECT api_key_id, COALESCE(SUM(prompt_tokens + completion_tokens), 0), 0, ?
		FROM decision_logs
		WHERE api_key_id <> ''
		GROUP BY api_key_id
		ON CONFLICT(api_key_id) DO NOTHING
	`, time.Now()); err != nil {
		return err
	}

	return nil
}

// ----------------- Providers CRUD -----------------

// ListProviders returns all providers (cached snapshot; read-only result).
func (s *Store) ListProviders() ([]model.Provider, error) {
	return s.snapshotProviders()
}

// decodeProviderJSON restores the JSON-encoded provider columns. Empty values
// are left nil so callers can distinguish "not configured" from "configured
// empty".
func decodeProviderJSON(p *model.Provider, metaStr, quotaStr, endpointsStr, modelProtocolsStr string) {
	if metaStr != "" && metaStr != "{}" {
		var meta model.ProviderMeta
		if err := json.Unmarshal([]byte(metaStr), &meta); err == nil {
			p.Meta = &meta
		}
	}
	if quotaStr != "" && quotaStr != "{}" {
		var q model.ProviderQuota
		if err := json.Unmarshal([]byte(quotaStr), &q); err == nil {
			p.Quota = &q
		}
	}
	if endpointsStr != "" {
		var eps []model.Endpoint
		if err := json.Unmarshal([]byte(endpointsStr), &eps); err == nil {
			p.Endpoints = eps
		}
	}
	if modelProtocolsStr != "" {
		var mps []model.ModelProtocol
		if err := json.Unmarshal([]byte(modelProtocolsStr), &mps); err == nil {
			p.ModelProtocols = mps
		}
	}
}

func (s *Store) listProvidersFromDB() ([]model.Provider, error) {
	rows, err := s.db.Query(`
		SELECT id, name, base_url, api_key, management_key, driver, protocol, priority, weight, status,
		       concurrency_limit, models_supported, endpoints, model_protocols,
		       meta, quota, last_latency_ms, created_at, updated_at
		FROM providers ORDER BY priority ASC, weight DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Provider
	for rows.Next() {
		var p model.Provider
		var metaStr, quotaStr, endpointsStr, modelProtocolsStr string
		if err := rows.Scan(
			&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.ManagementKey, &p.Driver, &p.Protocol,
			&p.Priority, &p.Weight, &p.Status, &p.ConcurrencyLimit,
			&p.ModelsSupported, &endpointsStr, &modelProtocolsStr,
			&metaStr, &quotaStr, &p.LastLatencyMs, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		decodeProviderJSON(&p, metaStr, quotaStr, endpointsStr, modelProtocolsStr)
		list = append(list, p)
	}
	return list, nil
}

func (s *Store) GetProvider(id string) (*model.Provider, error) {
	row := s.db.QueryRow(`
		SELECT id, name, base_url, api_key, management_key, driver, protocol, priority, weight, status,
		       concurrency_limit, models_supported, endpoints, model_protocols,
		       meta, quota, last_latency_ms, created_at, updated_at
		FROM providers WHERE id = ?
	`, id)

	var p model.Provider
	var metaStr, quotaStr, endpointsStr, modelProtocolsStr string
	if err := row.Scan(
		&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.ManagementKey, &p.Driver, &p.Protocol,
		&p.Priority, &p.Weight, &p.Status, &p.ConcurrencyLimit,
		&p.ModelsSupported, &endpointsStr, &modelProtocolsStr,
		&metaStr, &quotaStr, &p.LastLatencyMs, &p.CreatedAt, &p.UpdatedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	decodeProviderJSON(&p, metaStr, quotaStr, endpointsStr, modelProtocolsStr)
	return &p, nil
}

func (s *Store) UpsertProvider(p *model.Provider) error {
	now := time.Now()
	if p.ID == "" {
		p.ID = uuid.NewString()[:8]
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Driver == "" {
		p.Driver = model.DriverGeneric
	}
	if p.Protocol == "" {
		p.Protocol = model.ProtoAnthropic
	}

	metaBytes, _ := json.Marshal(p.Meta)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	quotaBytes, _ := json.Marshal(p.Quota)
	if len(quotaBytes) == 0 || string(quotaBytes) == "null" {
		quotaBytes = []byte("{}")
	}

	endpointsBytes, _ := json.Marshal(p.Endpoints)
	if len(endpointsBytes) == 0 || string(endpointsBytes) == "null" {
		endpointsBytes = []byte("")
	} else if string(endpointsBytes) == "[]" {
		endpointsBytes = []byte("")
	}
	modelProtocolsBytes, _ := json.Marshal(p.ModelProtocols)
	if len(modelProtocolsBytes) == 0 || string(modelProtocolsBytes) == "null" || string(modelProtocolsBytes) == "[]" {
		modelProtocolsBytes = []byte("")
	}

	_, err := s.db.Exec(`
		INSERT INTO providers (id, name, base_url, api_key, management_key, driver, protocol, priority, weight, status, concurrency_limit, models_supported, endpoints, model_protocols, meta, quota, last_latency_ms, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			base_url = excluded.base_url,
			api_key = excluded.api_key,
			management_key = excluded.management_key,
			driver = excluded.driver,
			protocol = excluded.protocol,
			priority = excluded.priority,
			weight = excluded.weight,
			status = excluded.status,
			concurrency_limit = excluded.concurrency_limit,
			models_supported = excluded.models_supported,
			endpoints = excluded.endpoints,
			model_protocols = excluded.model_protocols,
			meta = excluded.meta,
			quota = excluded.quota,
			last_latency_ms = excluded.last_latency_ms,
			updated_at = excluded.updated_at
	`, p.ID, p.Name, p.BaseURL, p.APIKey, p.ManagementKey, p.Driver, p.Protocol, p.Priority, p.Weight, p.Status, p.ConcurrencyLimit, p.ModelsSupported, string(endpointsBytes), string(modelProtocolsBytes), string(metaBytes), string(quotaBytes), p.LastLatencyMs, p.CreatedAt, p.UpdatedAt)

	if err == nil {
		s.invalidate()
	}
	return err
}

func (s *Store) UpdateProviderQuota(id string, quota *model.ProviderQuota) error {
	quotaBytes, _ := json.Marshal(quota)
	if len(quotaBytes) == 0 || string(quotaBytes) == "null" {
		quotaBytes = []byte("{}")
	}
	_, err := s.db.Exec(`
		UPDATE providers SET quota = ?, updated_at = ? WHERE id = ?
	`, string(quotaBytes), time.Now(), id)
	if err == nil {
		s.updateCachedProviderQuota(id, quota)
	}
	return err
}

func (s *Store) UpdateProviderLatency(id string, latencyMs int64) error {
	_, err := s.db.Exec(`
		UPDATE providers SET last_latency_ms = ?, updated_at = ? WHERE id = ?
	`, latencyMs, time.Now(), id)
	if err == nil {
		s.updateCachedProviderLatency(id, latencyMs)
	}
	return err
}

func (s *Store) DeleteProvider(id string) error {
	_, err := s.db.Exec("DELETE FROM providers WHERE id = ?", id)
	s.invalidate()
	return err
}

func (s *Store) BatchDeleteProviders(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare("DELETE FROM providers WHERE id = ?")
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()

	for _, id := range ids {
		if _, err := stmt.Exec(id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidate()
	return nil
}

// ----------------- RouteRules CRUD -----------------

// ListRouteRules returns all route rules (cached snapshot; read-only result).
func (s *Store) ListRouteRules() ([]model.RouteRule, error) {
	return s.snapshotRules()
}

func (s *Store) listRouteRulesFromDB() ([]model.RouteRule, error) {
	rows, err := s.db.Query("SELECT id, name, pattern, target_model, target_provider_ids, session_sticky, request_kinds, strategy, created_at, updated_at FROM route_rules ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.RouteRule
	for rows.Next() {
		var r model.RouteRule
		var pidsJSON, kindsJSON string
		var sticky int
		if err := rows.Scan(&r.ID, &r.Name, &r.Pattern, &r.TargetModel, &pidsJSON, &sticky, &kindsJSON, &r.Strategy, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(pidsJSON), &r.TargetProviderIDs)
		if kindsJSON != "" {
			_ = json.Unmarshal([]byte(kindsJSON), &r.RequestKinds)
		}
		r.SessionSticky = sticky == 1
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *Store) UpsertRouteRule(r *model.RouteRule) error {
	if r.ID == "" {
		r.ID = uuid.NewString()[:8]
		r.CreatedAt = time.Now()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	r.UpdatedAt = time.Now()
	pidsBytes, _ := json.Marshal(r.TargetProviderIDs)
	kindsBytes, _ := json.Marshal(r.RequestKinds)
	if len(kindsBytes) == 0 || string(kindsBytes) == "null" {
		kindsBytes = []byte("[]")
	}
	sticky := 0
	if r.SessionSticky {
		sticky = 1
	}

	_, err := s.db.Exec(`
		INSERT INTO route_rules (id, name, pattern, target_model, target_provider_ids, session_sticky, request_kinds, strategy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			pattern = excluded.pattern,
			target_model = excluded.target_model,
			target_provider_ids = excluded.target_provider_ids,
			session_sticky = excluded.session_sticky,
			request_kinds = excluded.request_kinds,
			strategy = excluded.strategy,
			updated_at = excluded.updated_at
	`, r.ID, r.Name, r.Pattern, r.TargetModel, string(pidsBytes), sticky, string(kindsBytes), r.Strategy, r.CreatedAt, r.UpdatedAt)
	if err == nil {
		s.invalidate()
	}
	return err
}

func (s *Store) GetRouteRule(id string) (*model.RouteRule, error) {
	list, err := s.ListRouteRules()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

func (s *Store) DeleteRouteRule(id string) error {
	_, err := s.db.Exec("DELETE FROM route_rules WHERE id = ?", id)
	s.invalidate()
	return err
}

// ----------------- API Keys CRUD -----------------

func (s *Store) ListApiKeys() ([]model.ApiKey, error) {
	rows, err := s.db.Query(`
		SELECT k.id, k.name, k.key, k.role, COALESCE(k.models, ''), k.token_quota,
		       COALESCE(u.committed_tokens, 0) AS tokens_used,
		       k.status,
		       COALESCE(k.rate_limit_rpm, 0), COALESCE(k.rate_limit_tpm, 0),
		       COALESCE(k.concurrency_limit, 0), COALESCE(k.budget_tokens, 0),
		       COALESCE(k.budget_window_seconds, 0), k.expires_at,
		       COALESCE(k.project_id, ''),
		       k.created_at
		FROM api_keys k
		LEFT JOIN api_key_usage u ON u.api_key_id = k.id
		ORDER BY k.created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.ApiKey
	for rows.Next() {
		var k model.ApiKey
		if err := scanApiKey(rows, &k); err != nil {
			return nil, err
		}
		list = append(list, k)
	}
	return list, nil
}

func (s *Store) listApiKeysFromDB() ([]model.ApiKey, error) {
	return s.ListApiKeys()
}

func (s *Store) GetApiKey(id string) (*model.ApiKey, error) {
	keys, err := s.snapshotApiKeys()
	if err == nil {
		for _, k := range keys {
			if k.ID == id {
				return &k, nil
			}
		}
		return nil, nil
	}

	row := s.db.QueryRow(`
		SELECT k.id, k.name, k.key, k.role, COALESCE(k.models, ''), k.token_quota,
		       COALESCE(u.committed_tokens, 0) AS tokens_used,
		       k.status,
		       COALESCE(k.rate_limit_rpm, 0), COALESCE(k.rate_limit_tpm, 0),
		       COALESCE(k.concurrency_limit, 0), COALESCE(k.budget_tokens, 0),
		       COALESCE(k.budget_window_seconds, 0), k.expires_at,
		       COALESCE(k.project_id, ''),
		       k.created_at
		FROM api_keys k
		LEFT JOIN api_key_usage u ON u.api_key_id = k.id
		WHERE k.id = ?
	`, id)

	var k model.ApiKey
	if err := scanApiKey(row, &k); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &k, nil
}

func (s *Store) GetApiKeyByToken(token string) (*model.ApiKey, error) {
	keys, err := s.snapshotApiKeys()
	if err == nil {
		for _, k := range keys {
			if k.Key == token {
				return &k, nil
			}
		}
		return nil, nil
	}

	row := s.db.QueryRow(`
		SELECT k.id, k.name, k.key, k.role, COALESCE(k.models, ''), k.token_quota,
		       COALESCE(u.committed_tokens, 0) AS tokens_used,
		       k.status,
		       COALESCE(k.rate_limit_rpm, 0), COALESCE(k.rate_limit_tpm, 0),
		       COALESCE(k.concurrency_limit, 0), COALESCE(k.budget_tokens, 0),
		       COALESCE(k.budget_window_seconds, 0), k.expires_at,
		       COALESCE(k.project_id, ''),
		       k.created_at
		FROM api_keys k
		LEFT JOIN api_key_usage u ON u.api_key_id = k.id
		WHERE k.key = ?
	`, token)

	var k model.ApiKey
	if err := scanApiKey(row, &k); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &k, nil
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanApiKey reads an api_keys row including the limit columns.
func scanApiKey(sc rowScanner, k *model.ApiKey) error {
	return sc.Scan(
		&k.ID, &k.Name, &k.Key, &k.Role, &k.Models, &k.TokenQuota, &k.TokensUsed,
		&k.Status,
		&k.RateLimitRPM, &k.RateLimitTPM, &k.ConcurrencyLimit,
		&k.BudgetTokens, &k.BudgetWindowSeconds, &k.ExpiresAt,
		&k.ProjectID,
		&k.CreatedAt,
	)
}

func (s *Store) CreateApiKey(k *model.ApiKey) error {
	if k.ID == "" {
		k.ID = "key_" + uuid.NewString()[:8]
	}
	if k.CreatedAt.IsZero() {
		k.CreatedAt = time.Now()
	}
	if k.Role == "" {
		k.Role = "standard"
	}
	if k.Status == "" {
		k.Status = "active"
	}
	_, err := s.db.Exec(`
		INSERT INTO api_keys (
			id, name, key, role, models, token_quota, tokens_used, status,
			rate_limit_rpm, rate_limit_tpm, concurrency_limit,
			budget_tokens, budget_window_seconds, expires_at, project_id, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, k.ID, k.Name, k.Key, k.Role, k.Models, k.TokenQuota, k.TokensUsed, k.Status,
		k.RateLimitRPM, k.RateLimitTPM, k.ConcurrencyLimit,
		k.BudgetTokens, k.BudgetWindowSeconds, k.ExpiresAt, k.ProjectID, k.CreatedAt)
	if err == nil {
		s.invalidate()
	}
	return err
}

// ApiKeyPatch describes a partial update to an API key. A nil field is left
// unchanged, which is what makes a "disable this key" call safe: sending only
// {"status":"disabled"} must not blank the role, widen the model allow-list or
// reset the quota.
type ApiKeyPatch struct {
	Name                *string
	Role                *string
	Models              *string
	TokenQuota          *int64
	Status              *string
	RateLimitRPM        *int
	RateLimitTPM        *int
	ConcurrencyLimit    *int
	BudgetTokens        *int64
	BudgetWindowSeconds *int
	// ProjectID moves the key between projects. Nil leaves it untouched; a
	// pointer to "" detaches it, which is how a key is removed from a group
	// without deleting the credential.
	ProjectID *string
	// ExpiresAt sets a new expiry. Nil leaves the stored value untouched, so a
	// partial update cannot clear an expiry by omission.
	ExpiresAt *time.Time
	// ClearExpiresAt removes the expiry. It exists because a nil ExpiresAt is
	// indistinguishable from "field absent" once the JSON body has been decoded
	// into a pointer, which made it impossible for a client to remove an expiry.
	ClearExpiresAt bool
}

// UpdateApiKey applies a partial update. It returns the updated key.
func (s *Store) UpdateApiKey(id string, patch ApiKeyPatch) (*model.ApiKey, error) {
	current, err := s.GetApiKey(id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, fmt.Errorf("api key %q not found", id)
	}

	if patch.Name != nil {
		current.Name = *patch.Name
	}
	if patch.Role != nil {
		current.Role = *patch.Role
	}
	if patch.Models != nil {
		current.Models = *patch.Models
	}
	if patch.TokenQuota != nil {
		current.TokenQuota = *patch.TokenQuota
	}
	if patch.Status != nil {
		current.Status = *patch.Status
	}
	if patch.RateLimitRPM != nil {
		current.RateLimitRPM = *patch.RateLimitRPM
	}
	if patch.RateLimitTPM != nil {
		current.RateLimitTPM = *patch.RateLimitTPM
	}
	if patch.ConcurrencyLimit != nil {
		current.ConcurrencyLimit = *patch.ConcurrencyLimit
	}
	if patch.BudgetTokens != nil {
		current.BudgetTokens = *patch.BudgetTokens
	}
	if patch.BudgetWindowSeconds != nil {
		current.BudgetWindowSeconds = *patch.BudgetWindowSeconds
	}
	if patch.ProjectID != nil {
		current.ProjectID = *patch.ProjectID
	}
	if patch.ClearExpiresAt {
		current.ExpiresAt = nil
	} else if patch.ExpiresAt != nil {
		current.ExpiresAt = patch.ExpiresAt
	}

	if _, err := s.db.Exec(`
		UPDATE api_keys
		SET name = ?, role = ?, models = ?, token_quota = ?, status = ?,
		    rate_limit_rpm = ?, rate_limit_tpm = ?, concurrency_limit = ?,
		    budget_tokens = ?, budget_window_seconds = ?, expires_at = ?, project_id = ?
		WHERE id = ?
	`, current.Name, current.Role, current.Models, current.TokenQuota, current.Status,
		current.RateLimitRPM, current.RateLimitTPM, current.ConcurrencyLimit,
		current.BudgetTokens, current.BudgetWindowSeconds, current.ExpiresAt,
		current.ProjectID,
		id); err != nil {
		return nil, err
	}
	s.invalidate()
	return current, nil
}

func (s *Store) DeleteApiKey(id string) error {
	_, err := s.db.Exec("DELETE FROM api_keys WHERE id = ?", id)
	if err == nil {
		s.invalidate()
	}
	return err
}

// ReserveApiKeyTokens atomically reserves an estimated token budget for a key.
// A zero quota means unlimited. The returned bool is false when the reservation
// would exceed the configured quota.
func (s *Store) ReserveApiKeyTokens(ctx context.Context, apiKeyID string, estimate int64) (bool, error) {
	if apiKeyID == "" || estimate <= 0 {
		return true, nil
	}
	now := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var quota int64
	if err := tx.QueryRowContext(ctx, "SELECT token_quota FROM api_keys WHERE id = ? AND status = 'active'", apiKeyID).Scan(&quota); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if quota <= 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
			VALUES (?, 0, 0, ?)
			ON CONFLICT(api_key_id) DO UPDATE SET updated_at = excluded.updated_at
		`, apiKeyID, now); err != nil {
			return false, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
			VALUES (?, 0, 0, ?)
		`, apiKeyID, now); err != nil {
			return false, err
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE api_key_usage
			SET reserved_tokens = reserved_tokens + ?, updated_at = ?
			WHERE api_key_id = ?
			  AND committed_tokens + reserved_tokens + ? <= ?
		`, estimate, now, apiKeyID, estimate, quota)
		if err != nil {
			return false, err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return false, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SettleApiKeyTokens replaces a reservation with the actual usage. It is
// idempotent for zero-token requests and safely clamps the reservation at zero.
func (s *Store) SettleApiKeyTokens(ctx context.Context, apiKeyID string, reserved, actual int64) error {
	if apiKeyID == "" {
		return nil
	}
	if reserved < 0 {
		reserved = 0
	}
	if actual < 0 {
		actual = 0
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(api_key_id) DO UPDATE SET
			committed_tokens = api_key_usage.committed_tokens + excluded.committed_tokens,
			reserved_tokens = MAX(0, api_key_usage.reserved_tokens - ?),
			updated_at = excluded.updated_at
	`, apiKeyID, actual, time.Now(), reserved)
	return err
}

// ApiKeyUsage returns committed, in-flight, and total token usage from the
// durable quota ledger. It is independent of decision-log retention.
func (s *Store) ApiKeyUsage(ctx context.Context, apiKeyID string) (committed, reserved int64, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT committed_tokens, reserved_tokens
		FROM api_key_usage WHERE api_key_id = ?
	`, apiKeyID).Scan(&committed, &reserved)
	if err == sql.ErrNoRows {
		return 0, 0, nil
	}
	return committed, reserved, err
}

func (s *Store) HasApiKeys() (bool, error) {
	keys, err := s.snapshotApiKeys()
	if err == nil {
		return len(keys) > 0, nil
	}
	var count int
	err = s.db.QueryRow("SELECT COUNT(*) FROM api_keys").Scan(&count)
	return count > 0, err
}

// boolToInt renders a bool as the 0/1 SQLite stores.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ----------------- DecisionLogs -----------------

func (s *Store) SaveDecisionLog(log *model.DecisionLog) error {
	chainBytes, _ := json.Marshal(log.DecisionChain)
	if log.ID == "" {
		log.ID = "log_" + uuid.NewString()[:12]
	}
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now()
	}

	metaBytes, _ := json.Marshal(log.Metadata)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}

	// An empty string rather than "null" so a row written before this column
	// existed and a row with no breakdown are indistinguishable to a reader.
	costBreakdownJSON := ""
	if log.CostBreakdown != nil {
		if b, err := json.Marshal(log.CostBreakdown); err == nil {
			costBreakdownJSON = string(b)
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT INTO decision_logs (
			id, request_id, api_key_id, session_id, client_ip, model_requested, model_resolved,
			final_provider_id, final_provider_name, decision_chain,
			prompt_tokens, completion_tokens, cached_tokens,
			latency_ms, status_code, metadata, cost_usd, cost_known, cost_breakdown,
			request_kind, task_id, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, log.ID, log.RequestID, log.APIKeyID, log.SessionID, log.ClientIP, log.ModelRequested, log.ModelResolved,
		log.FinalProviderID, log.FinalProviderName, string(chainBytes),
		log.PromptTokens, log.CompletionTokens, log.CachedTokens,
		log.LatencyMs, log.StatusCode, string(metaBytes),
		log.CostUSD, boolToInt(log.CostKnown), costBreakdownJSON,
		log.RequestKind, log.TaskID, log.CreatedAt); err != nil {
		return err
	}
	if log.APIKeyID != "" && !log.UsageAccounted {
		if _, err := tx.Exec(`
			INSERT INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
			VALUES (?, ?, 0, ?)
			ON CONFLICT(api_key_id) DO UPDATE SET
				committed_tokens = api_key_usage.committed_tokens + excluded.committed_tokens,
				updated_at = excluded.updated_at
		`, log.APIKeyID, log.PromptTokens+log.CompletionTokens, time.Now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DecisionLogFilter narrows an audit-log query. Zero-valued fields are
// ignored, so an empty filter returns everything.
type DecisionLogFilter struct {
	// ID matches the audit row id exactly.
	ID string
	// RequestID matches the client-facing correlation id exactly.
	RequestID string
	// ProjectID matches keys that belong to the project.
	ProjectID string
	// Protocol matches any api_format recorded in the decision chain.
	Protocol string
	// HasLosses restricts the result to conversions that dropped fields.
	HasLosses bool
	// Outcome classifies the result: success, client_error, upstream_error,
	// timeout or gateway_rejected.
	Outcome string
	// APIKeyID matches the key that made the request.
	APIKeyID string
	// SessionID matches the conversation identifier.
	SessionID string
	// Model matches either the requested or the resolved model.
	Model string
	// ProviderID matches the provider that served the request.
	ProviderID string
	// StatusCode matches the HTTP status exactly.
	StatusCode int
	// StatusClass matches a class of statuses (2, 4, 5) when non-zero.
	StatusClass int
	// Since and Until bound the time range.
	Since *time.Time
	Until *time.Time
	// Query is a free-text search across the identifiers an operator is most
	// likely to have: request id, session, model, provider name, client IP.
	Query string
	// Sort is one of created_at, latency_ms, cost_usd; Order is asc or desc.
	Sort  string
	Order string
}

// MaxLogPageSize bounds a single audit query so one request cannot pull the
// whole table into memory.
const MaxLogPageSize = 1000

// ListDecisionLogs returns audit entries newest first.
//
// The query is filtered in SQL rather than in the client: the console used to
// receive one page and filter it locally, so searching for an older request
// silently returned nothing.
func (s *Store) ListDecisionLogs(filter DecisionLogFilter, limit, offset int) ([]model.DecisionLog, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > MaxLogPageSize {
		limit = MaxLogPageSize
	}
	if offset < 0 {
		offset = 0
	}

	where, args := buildLogWhere(filter)

	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM decision_logs"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `
		SELECT id, request_id, api_key_id, session_id, client_ip, model_requested, model_resolved,
		       final_provider_id, final_provider_name, decision_chain,
		       prompt_tokens, completion_tokens, cached_tokens,
		       latency_ms, status_code, metadata,
		       cost_usd, cost_known, cost_breakdown,
		       request_kind, task_id, created_at
		FROM decision_logs` + where + `
		ORDER BY ` + logOrderClause(filter) + `
		LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []model.DecisionLog
	for rows.Next() {
		var l model.DecisionLog
		var chainStr, metaStr, costStr string
		var costKnown int
		if err := rows.Scan(
			&l.ID, &l.RequestID, &l.APIKeyID, &l.SessionID, &l.ClientIP, &l.ModelRequested, &l.ModelResolved,
			&l.FinalProviderID, &l.FinalProviderName, &chainStr,
			&l.PromptTokens, &l.CompletionTokens, &l.CachedTokens,
			&l.LatencyMs, &l.StatusCode, &metaStr,
			&l.CostUSD, &costKnown, &costStr, &l.RequestKind, &l.TaskID, &l.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		l.CostKnown = costKnown != 0
		if costStr != "" {
			var cb model.CostBreakdown
			if json.Unmarshal([]byte(costStr), &cb) == nil {
				l.CostBreakdown = &cb
			}
		}
		_ = json.Unmarshal([]byte(chainStr), &l.DecisionChain)
		if metaStr != "" && metaStr != "{}" {
			_ = json.Unmarshal([]byte(metaStr), &l.Metadata)
		}
		list = append(list, l)
	}

	return list, total, rows.Err()
}

// logOrderClause maps the requested sort to a whitelisted column, so a query
// parameter can never become SQL.
func logOrderClause(f DecisionLogFilter) string {
	column := "created_at"
	switch f.Sort {
	case "latency_ms", "cost_usd", "created_at":
		column = f.Sort
	}
	direction := "DESC"
	if strings.EqualFold(f.Order, "asc") {
		direction = "ASC"
	}
	return column + " " + direction
}

// buildLogWhere renders the filter as a WHERE clause with bound arguments.
func buildLogWhere(f DecisionLogFilter) (string, []any) {
	var conds []string
	var args []any

	if f.RequestID != "" {
		conds = append(conds, "request_id = ?")
		args = append(args, f.RequestID)
	}
	if f.ID != "" {
		conds = append(conds, "id = ?")
		args = append(args, f.ID)
	}
	if f.APIKeyID != "" {
		conds = append(conds, "api_key_id = ?")
		args = append(args, f.APIKeyID)
	}
	if f.ProjectID != "" {
		conds = append(conds, "api_key_id IN (SELECT id FROM api_keys WHERE project_id = ?)")
		args = append(args, f.ProjectID)
	}
	if f.Protocol != "" {
		// decision_chain is stored JSON. The protocol value comes from a fixed
		// allowlist, so a LIKE on the serialized field is safe and avoids a
		// JSON1 dependency.
		conds = append(conds, "decision_chain LIKE ?")
		args = append(args, "%\"api_format\":\""+f.Protocol+"\"%")
	}
	if f.HasLosses {
		conds = append(conds, "decision_chain LIKE '%\"losses\":[\"%'")
	}
	switch f.Outcome {
	case "success":
		conds = append(conds, "status_code >= 200 AND status_code < 300")
	case "client_error":
		conds = append(conds, "status_code >= 400 AND status_code < 500 AND status_code NOT IN (408, 429)")
	case "upstream_error":
		conds = append(conds, "status_code >= 500 AND status_code <> 504")
	case "timeout":
		conds = append(conds, "status_code IN (408, 504)")
	case "gateway_rejected":
		conds = append(conds, "status_code IN (401, 403, 429, 503)")
	}
	if f.SessionID != "" {
		conds = append(conds, "session_id = ?")
		args = append(args, f.SessionID)
	}
	if f.Model != "" {
		conds = append(conds, "(model_requested = ? OR model_resolved = ?)")
		args = append(args, f.Model, f.Model)
	}
	if f.ProviderID != "" {
		conds = append(conds, "final_provider_id = ?")
		args = append(args, f.ProviderID)
	}
	if f.StatusCode != 0 {
		conds = append(conds, "status_code = ?")
		args = append(args, f.StatusCode)
	} else if f.StatusClass != 0 {
		conds = append(conds, "status_code >= ? AND status_code < ?")
		args = append(args, f.StatusClass*100, f.StatusClass*100+100)
	}
	if f.Since != nil {
		conds = append(conds, "created_at >= ?")
		args = append(args, *f.Since)
	}
	if f.Until != nil {
		conds = append(conds, "created_at <= ?")
		args = append(args, *f.Until)
	}
	if f.Query != "" {
		like := "%" + f.Query + "%"
		conds = append(conds, "(request_id LIKE ? OR session_id LIKE ? OR model_requested LIKE ? OR model_resolved LIKE ? OR final_provider_name LIKE ? OR client_ip LIKE ?)")
		args = append(args, like, like, like, like, like, like)
	}

	if len(conds) == 0 {
		return "", nil
	}
	out := " WHERE "
	for i, c := range conds {
		if i > 0 {
			out += " AND "
		}
		out += c
	}
	return out, args
}

func (s *Store) GetStats() (*model.OverviewStats, error) {
	if cached := s.getCachedStats(); cached != nil {
		return cached, nil
	}

	var stats model.OverviewStats
	row := s.db.QueryRow(`
		SELECT COUNT(*), 
		       COALESCE(SUM(prompt_tokens), 0), 
		       COALESCE(SUM(cached_tokens), 0)
		FROM decision_logs
	`)
	_ = row.Scan(&stats.TotalRequests, &stats.TotalPromptTokens, &stats.TotalCachedTokens)

	if stats.TotalPromptTokens > 0 {
		stats.CacheHitRatio = float64(stats.TotalCachedTokens) / float64(stats.TotalPromptTokens)
	}

	// Lifetime spend, plus how much of it is missing. Without the unpriced
	// count a reader cannot tell "$0 spent" from "nothing could be priced".
	_ = s.db.QueryRow(`
		SELECT COALESCE(SUM(cost_usd), 0),
		       SUM(CASE WHEN cost_known = 0 THEN 1 ELSE 0 END)
		FROM decision_logs
	`).Scan(&stats.TotalCostUSD, &stats.UnpricedRequests)

	_ = s.db.QueryRow("SELECT COUNT(*) FROM providers WHERE status = 'active'").Scan(&stats.ActiveProviders)
	s.setCachedStats(&stats, 3*time.Second)
	return &stats, nil
}

// GetDecisionLog returns one audit row by ID, or nil when absent.
//
// A direct primary-key lookup rather than a filtered list: replay needs the
// exact row, and scanning a page of logs to find it would be both slower and
// wrong if the row fell outside the page.
func (s *Store) GetDecisionLog(id string) (*model.DecisionLog, error) {
	if id == "" {
		return nil, nil
	}
	row := s.db.QueryRow(`
		SELECT id, request_id, api_key_id, session_id, client_ip, model_requested, model_resolved,
		       final_provider_id, final_provider_name, decision_chain,
		       prompt_tokens, completion_tokens, cached_tokens,
		       latency_ms, status_code, metadata,
		       cost_usd, cost_known, cost_breakdown, created_at
		FROM decision_logs WHERE id = ?
	`, id)

	var l model.DecisionLog
	var chainStr, metaStr, costStr string
	var costKnown int
	if err := row.Scan(
		&l.ID, &l.RequestID, &l.APIKeyID, &l.SessionID, &l.ClientIP, &l.ModelRequested, &l.ModelResolved,
		&l.FinalProviderID, &l.FinalProviderName, &chainStr,
		&l.PromptTokens, &l.CompletionTokens, &l.CachedTokens,
		&l.LatencyMs, &l.StatusCode, &metaStr,
		&l.CostUSD, &costKnown, &costStr, &l.CreatedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	l.CostKnown = costKnown != 0
	_ = json.Unmarshal([]byte(chainStr), &l.DecisionChain)
	if metaStr != "" && metaStr != "{}" {
		_ = json.Unmarshal([]byte(metaStr), &l.Metadata)
	}
	if costStr != "" {
		var cb model.CostBreakdown
		if json.Unmarshal([]byte(costStr), &cb) == nil {
			l.CostBreakdown = &cb
		}
	}
	return &l, nil
}

// ApiKeyLastUsed returns the newest audit timestamp for each key.
//
// It is one grouped query so the key list can show activity without an N+1
// lookup per row.
func (s *Store) ApiKeyLastUsed() (map[string]*time.Time, error) {
	rows, err := s.db.Query(`
		SELECT api_key_id, MAX(created_at)
		FROM decision_logs
		WHERE api_key_id <> ''
		GROUP BY api_key_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]*time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		t := at
		out[id] = &t
	}
	return out, rows.Err()
}
