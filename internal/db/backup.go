package db

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// BackupFormat identifies the backup schema so a future version can migrate an
// older file instead of guessing.
const BackupFormat = "yambrouter-backup"

// BackupVersion is the current backup schema version.
const BackupVersion = 1

// Backup is a complete snapshot of the gateway's configuration and ledger.
//
// Providers could already be exported, but routes and API keys could not, so
// migrating an installation lost its routing rules and reset every key's usage.
type Backup struct {
	Format     string    `json:"format"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`

	Providers  []model.Provider  `json:"providers"`
	RouteRules []model.RouteRule `json:"route_rules"`
	ApiKeys    []model.ApiKey    `json:"api_keys"`
	Usage      []UsageLedgerRow  `json:"usage_ledger"`
}

// UsageLedgerRow is one key's durable usage counters.
type UsageLedgerRow struct {
	APIKeyID        string `json:"api_key_id"`
	CommittedTokens int64  `json:"committed_tokens"`
	ReservedTokens  int64  `json:"reserved_tokens"`
}

// BackupOptions controls what a backup includes.
//
// The two dimensions are independent: omitting secrets makes a file shareable,
// while the usage ledger is accounting data that should survive a migration
// regardless, so it is included by default.
type BackupOptions struct {
	// IncludeSecrets keeps provider API keys and client key values in the
	// output. When false (the default) they are omitted so a backup file can be
	// shared or stored less carefully.
	IncludeSecrets bool
	// ExcludeUsage drops the usage ledger. The zero value includes it, because
	// losing the ledger resets every key's lifetime accounting.
	ExcludeUsage bool
}

// Export produces a backup of the current state.
func (s *Store) Export(ctx context.Context, opts BackupOptions) (*Backup, error) {
	providers, err := s.ListProviders()
	if err != nil {
		return nil, fmt.Errorf("export providers: %w", err)
	}
	rules, err := s.ListRouteRules()
	if err != nil {
		return nil, fmt.Errorf("export route rules: %w", err)
	}
	keys, err := s.ListApiKeys()
	if err != nil {
		return nil, fmt.Errorf("export api keys: %w", err)
	}

	out := &Backup{
		Format:     BackupFormat,
		Version:    BackupVersion,
		ExportedAt: time.Now().UTC(),
		Providers:  make([]model.Provider, 0, len(providers)),
		RouteRules: make([]model.RouteRule, 0, len(rules)),
		ApiKeys:    make([]model.ApiKey, 0, len(keys)),
	}

	for _, p := range providers {
		cp := p
		if !opts.IncludeSecrets {
			cp.APIKey = ""
			// The management key is a credential too, so it follows the same
			// rule as the inference key.
			cp.ManagementKey = ""
		}
		// Probe results are runtime state, not configuration.
		cp.LastLatencyMs = 0
		out.Providers = append(out.Providers, cp)
	}
	out.RouteRules = append(out.RouteRules, rules...)
	if out.RouteRules == nil {
		out.RouteRules = []model.RouteRule{}
	}

	for _, k := range keys {
		cp := k
		if !opts.IncludeSecrets {
			cp.Key = ""
		}
		out.ApiKeys = append(out.ApiKeys, cp)
	}

	if !opts.ExcludeUsage {
		usage, err := s.exportUsage(ctx)
		if err != nil {
			return nil, err
		}
		if usage == nil {
			usage = []UsageLedgerRow{}
		}
		out.Usage = usage
	}

	return out, nil
}

// exportUsage reads every ledger row.
func (s *Store) exportUsage(ctx context.Context) ([]UsageLedgerRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT api_key_id, committed_tokens, reserved_tokens FROM api_key_usage
	`)
	if err != nil {
		return nil, fmt.Errorf("export usage: %w", err)
	}
	defer rows.Close()

	var out []UsageLedgerRow
	for rows.Next() {
		var r UsageLedgerRow
		if err := rows.Scan(&r.APIKeyID, &r.CommittedTokens, &r.ReservedTokens); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RestoreOptions controls how a backup is applied.
type RestoreOptions struct {
	// Replace deletes existing configuration before importing, so the result
	// matches the backup exactly. When false the backup is merged: existing
	// rows with the same ID are overwritten and others are left alone.
	Replace bool
	// RestoreUsage applies the usage ledger. Ignored when the backup has no
	// ledger.
	RestoreUsage bool
}

// RestoreResult reports what a restore changed.
type RestoreResult struct {
	ProvidersRestored  int  `json:"providers_restored"`
	RouteRulesRestored int  `json:"route_rules_restored"`
	ApiKeysRestored    int  `json:"api_keys_restored"`
	UsageRestored      int  `json:"usage_restored"`
	SkippedMissingKeys int  `json:"skipped_missing_keys"`
	Replaced           bool `json:"replaced"`
}

// Restore applies a backup.
//
// It runs in a single transaction so a failure part-way through leaves the
// previous configuration intact rather than a half-imported mixture.
func (s *Store) Restore(ctx context.Context, b *Backup, opts RestoreOptions) (*RestoreResult, error) {
	if b == nil {
		return nil, fmt.Errorf("restore: no backup supplied")
	}
	if b.Format != BackupFormat {
		return nil, fmt.Errorf("restore: unrecognized format %q", b.Format)
	}
	if b.Version > BackupVersion {
		return nil, fmt.Errorf("restore: backup version %d is newer than this build supports (%d)",
			b.Version, BackupVersion)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res := &RestoreResult{Replaced: opts.Replace}

	if opts.Replace {
		// Deleting keys cascades to their usage ledger rows: a full replace
		// must not leave orphaned accounting behind.
		for _, stmt := range []string{
			"DELETE FROM api_key_usage",
			"DELETE FROM api_keys",
			"DELETE FROM route_rules",
			"DELETE FROM providers",
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return nil, fmt.Errorf("restore: clear table: %w", err)
			}
		}
	}

	// Providers.
	for _, p := range b.Providers {
		if p.ID == "" {
			continue
		}
		if p.Driver == "" {
			p.Driver = model.DriverGeneric
		}
		if p.Protocol == "" {
			p.Protocol = model.ProtoAnthropic
		}
		if p.Status == "" {
			p.Status = "active"
		}
		if p.CreatedAt.IsZero() {
			p.CreatedAt = time.Now()
		}
		p.UpdatedAt = time.Now()

		metaBytes, _ := json.Marshal(p.Meta)
		quotaBytes, _ := json.Marshal(p.Quota)
		endpointsBytes, _ := json.Marshal(p.Endpoints)
		modelProtocolsBytes, _ := json.Marshal(p.ModelProtocols)
		if len(metaBytes) == 0 || string(metaBytes) == "null" {
			metaBytes = []byte("{}")
		}
		if len(quotaBytes) == 0 || string(quotaBytes) == "null" {
			quotaBytes = []byte("{}")
		}
		if string(endpointsBytes) == "null" || string(endpointsBytes) == "[]" {
			endpointsBytes = nil
		}
		if string(modelProtocolsBytes) == "null" || string(modelProtocolsBytes) == "[]" {
			modelProtocolsBytes = nil
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO providers (
				id, name, base_url, api_key, management_key, driver, protocol, priority, weight, status,
				concurrency_limit, models_supported, endpoints, model_protocols,
				meta, quota, last_latency_ms, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				name = excluded.name, base_url = excluded.base_url, api_key = excluded.api_key,
				management_key = excluded.management_key,
				driver = excluded.driver, protocol = excluded.protocol,
				priority = excluded.priority, weight = excluded.weight, status = excluded.status,
				concurrency_limit = excluded.concurrency_limit,
				models_supported = excluded.models_supported,
				endpoints = excluded.endpoints, model_protocols = excluded.model_protocols,
				meta = excluded.meta, quota = excluded.quota,
				updated_at = excluded.updated_at
		`, p.ID, p.Name, p.BaseURL, p.APIKey, p.ManagementKey, p.Driver, p.Protocol, p.Priority, p.Weight,
			p.Status, p.ConcurrencyLimit, p.ModelsSupported, string(endpointsBytes),
			string(modelProtocolsBytes), string(metaBytes), string(quotaBytes),
			p.LastLatencyMs, p.CreatedAt, p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("restore provider %s: %w", p.ID, err)
		}
		res.ProvidersRestored++
	}

	// Route rules.
	for _, r := range b.RouteRules {
		if r.ID == "" {
			continue
		}
		if r.CreatedAt.IsZero() {
			r.CreatedAt = time.Now()
		}
		if r.UpdatedAt.IsZero() {
			r.UpdatedAt = r.CreatedAt
		}
		sticky := 0
		if r.SessionSticky {
			sticky = 1
		}
		pidsBytes, _ := json.Marshal(r.TargetProviderIDs)
		kindsBytes, _ := json.Marshal(r.RequestKinds)
		if len(kindsBytes) == 0 || string(kindsBytes) == "null" {
			kindsBytes = []byte("[]")
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO route_rules (id, name, pattern, target_model, target_provider_ids, session_sticky, request_kinds, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				name = excluded.name, pattern = excluded.pattern,
				target_model = excluded.target_model,
				target_provider_ids = excluded.target_provider_ids,
				session_sticky = excluded.session_sticky,
				request_kinds = excluded.request_kinds,
				updated_at = excluded.updated_at
		`, r.ID, r.Name, r.Pattern, r.TargetModel, string(pidsBytes), sticky, string(kindsBytes), r.CreatedAt, r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("restore route rule %s: %w", r.ID, err)
		}
		res.RouteRulesRestored++
	}

	// API keys. A key whose value was stripped by a secret-free backup cannot
	// be recreated (the hash is not recoverable), so it is counted separately
	// instead of being written with an empty secret.
	for _, k := range b.ApiKeys {
		if k.ID == "" {
			continue
		}
		if k.Key == "" {
			res.SkippedMissingKeys++
			continue
		}
		if k.Role == "" {
			k.Role = "standard"
		}
		if k.Status == "" {
			k.Status = "active"
		}
		if k.CreatedAt.IsZero() {
			k.CreatedAt = time.Now()
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_keys (
				id, name, key, role, models, token_quota, tokens_used, status,
				rate_limit_rpm, rate_limit_tpm, concurrency_limit,
				budget_tokens, budget_window_seconds, expires_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				name = excluded.name, role = excluded.role, models = excluded.models,
				token_quota = excluded.token_quota, status = excluded.status,
				rate_limit_rpm = excluded.rate_limit_rpm,
				rate_limit_tpm = excluded.rate_limit_tpm,
				concurrency_limit = excluded.concurrency_limit,
				budget_tokens = excluded.budget_tokens,
				budget_window_seconds = excluded.budget_window_seconds,
				expires_at = excluded.expires_at
		`, k.ID, k.Name, k.Key, k.Role, k.Models, k.TokenQuota, k.TokensUsed, k.Status,
			k.RateLimitRPM, k.RateLimitTPM, k.ConcurrencyLimit,
			k.BudgetTokens, k.BudgetWindowSeconds, k.ExpiresAt, k.CreatedAt); err != nil {
			return nil, fmt.Errorf("restore api key %s: %w", k.ID, err)
		}
		res.ApiKeysRestored++
	}

	// Usage ledger. Rows for keys that do not exist are skipped rather than
	// failing the whole restore.
	if opts.RestoreUsage {
		for _, u := range b.Usage {
			if u.APIKeyID == "" {
				continue
			}
			var exists int
			if err := tx.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM api_keys WHERE id = ?", u.APIKeyID).Scan(&exists); err != nil {
				return nil, err
			}
			if exists == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO api_key_usage (api_key_id, committed_tokens, reserved_tokens, updated_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT(api_key_id) DO UPDATE SET
					committed_tokens = excluded.committed_tokens,
					reserved_tokens = excluded.reserved_tokens,
					updated_at = excluded.updated_at
			`, u.APIKeyID, u.CommittedTokens, u.ReservedTokens, time.Now()); err != nil {
				return nil, fmt.Errorf("restore usage for %s: %w", u.APIKeyID, err)
			}
			res.UsageRestored++
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.invalidate()
	return res, nil
}
