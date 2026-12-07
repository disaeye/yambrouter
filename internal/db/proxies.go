package db

import (
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/yambrouter/yambrouter/internal/model"
)

// ListProxies returns all configured proxy nodes ordered by name.
func (s *Store) ListProxies() ([]model.ProxyNode, error) {
	rows, err := s.db.Query(`
		SELECT id, name, url, no_proxy, remark, status, last_latency_ms, last_check_at, last_error, created_at, updated_at
		FROM proxies
		ORDER BY name ASC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.ProxyNode
	for rows.Next() {
		var node model.ProxyNode
		var lastCheckAt sql.NullTime
		if err := rows.Scan(
			&node.ID, &node.Name, &node.URL, &node.NoProxy, &node.Remark,
			&node.Status, &node.LastLatencyMs, &lastCheckAt, &node.LastError,
			&node.CreatedAt, &node.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if lastCheckAt.Valid {
			t := lastCheckAt.Time
			node.LastCheckAt = &t
		}
		list = append(list, node)
	}
	return list, rows.Err()
}

// GetProxy returns a single proxy node by ID, or nil if not found.
func (s *Store) GetProxy(id string) (*model.ProxyNode, error) {
	row := s.db.QueryRow(`
		SELECT id, name, url, no_proxy, remark, status, last_latency_ms, last_check_at, last_error, created_at, updated_at
		FROM proxies WHERE id = ?
	`, id)

	var node model.ProxyNode
	var lastCheckAt sql.NullTime
	if err := row.Scan(
		&node.ID, &node.Name, &node.URL, &node.NoProxy, &node.Remark,
		&node.Status, &node.LastLatencyMs, &lastCheckAt, &node.LastError,
		&node.CreatedAt, &node.UpdatedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if lastCheckAt.Valid {
		t := lastCheckAt.Time
		node.LastCheckAt = &t
	}
	return &node, nil
}

// ResolveProxyURL returns the proxy URL for an active proxy node, or empty if
// not found or disabled.
func (s *Store) ResolveProxyURL(proxyID string) string {
	if proxyID == "" {
		return ""
	}
	node, err := s.GetProxy(proxyID)
	if err != nil || node == nil || node.Status != "active" {
		return ""
	}
	return node.URL
}

// UpsertProxy inserts or updates a proxy node.
func (s *Store) UpsertProxy(node *model.ProxyNode) error {
	now := time.Now()
	if node.ID == "" {
		node.ID = "pxy_" + uuid.NewString()[:8]
		node.CreatedAt = now
	} else if node.CreatedAt.IsZero() {
		if existing, err := s.GetProxy(node.ID); err == nil && existing != nil {
			node.CreatedAt = existing.CreatedAt
		} else {
			node.CreatedAt = now
		}
	}
	node.UpdatedAt = now
	if node.Status == "" {
		node.Status = "active"
	}

	var lastCheck interface{}
	if node.LastCheckAt != nil {
		lastCheck = *node.LastCheckAt
	}

	_, err := s.db.Exec(`
		INSERT INTO proxies (id, name, url, no_proxy, remark, status, last_latency_ms, last_check_at, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			url = excluded.url,
			no_proxy = excluded.no_proxy,
			remark = excluded.remark,
			status = excluded.status,
			last_latency_ms = excluded.last_latency_ms,
			last_check_at = excluded.last_check_at,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at
	`, node.ID, node.Name, node.URL, node.NoProxy, node.Remark, node.Status,
		node.LastLatencyMs, lastCheck, node.LastError, node.CreatedAt, node.UpdatedAt)
	return err
}

// UpdateProxyCheck persists the latest connectivity probe outcome for a proxy node.
func (s *Store) UpdateProxyCheck(id string, latencyMs int64, errMsg string) error {
	now := time.Now()
	_, err := s.db.Exec(`
		UPDATE proxies SET last_latency_ms = ?, last_check_at = ?, last_error = ?, updated_at = ? WHERE id = ?
	`, latencyMs, now, errMsg, now, id)
	return err
}

// DeleteProxy deletes a proxy node and clears proxy_id on any referencing providers.
func (s *Store) DeleteProxy(id string) (int, error) {
	providers, err := s.ListProviders()
	if err != nil {
		return 0, err
	}
	unbound := 0
	for _, p := range providers {
		if p.Meta != nil && p.Meta.ProxyID == id {
			cp := p
			metaCopy := *cp.Meta
			metaCopy.ProxyID = ""
			cp.Meta = &metaCopy
			if err := s.UpsertProvider(&cp); err != nil {
				return unbound, err
			}
			unbound++
		}
	}
	if _, err := s.db.Exec("DELETE FROM proxies WHERE id = ?", id); err != nil {
		return unbound, err
	}
	return unbound, nil
}

// BindProxyProviders updates providers so that exactly providerIDs use proxyID.
func (s *Store) BindProxyProviders(proxyID string, providerIDs []string) error {
	targetSet := make(map[string]bool, len(providerIDs))
	for _, id := range providerIDs {
		targetSet[id] = true
	}

	providers, err := s.ListProviders()
	if err != nil {
		return err
	}
	for _, p := range providers {
		want := targetSet[p.ID]
		current := ""
		if p.Meta != nil {
			current = p.Meta.ProxyID
		}
		if want && current != proxyID {
			cp := p
			var metaCopy model.ProviderMeta
			if cp.Meta != nil {
				metaCopy = *cp.Meta
			}
			metaCopy.ProxyID = proxyID
			cp.Meta = &metaCopy
			if err := s.UpsertProvider(&cp); err != nil {
				return err
			}
		} else if !want && current == proxyID {
			cp := p
			metaCopy := *cp.Meta
			metaCopy.ProxyID = ""
			cp.Meta = &metaCopy
			if err := s.UpsertProvider(&cp); err != nil {
				return err
			}
		}
	}
	return nil
}
