package db

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/yambrouter/yambrouter/internal/mgmt"
)

// SaveManagementAction records one upstream management action.
func (s *Store) SaveManagementAction(action mgmt.ManagementAction) error {
	if action.CreatedAt.IsZero() {
		return fmt.Errorf("management action requires created_at")
	}
	requestBytes, _ := json.Marshal(action.Request)
	_, err := s.db.ExecContext(context.Background(), `
		INSERT INTO management_actions (
			id, actor, provider_id, resource_id, action_id,
			entity_id, entity_name, status_code, error, request, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, action.ID, action.Actor, action.ProviderID, action.ResourceID, action.ActionID,
		action.EntityID, action.EntityName, action.StatusCode, action.Error,
		string(requestBytes), action.CreatedAt)
	return err
}

// ListManagementActions returns recorded management actions, newest first.
//
// An empty providerID lists actions across all channels.
func (s *Store) ListManagementActions(providerID string, limit int) ([]mgmt.ManagementAction, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	query := `
		SELECT id, actor, provider_id, resource_id, action_id,
		       entity_id, entity_name, status_code, error, request, created_at
		FROM management_actions`
	args := []any{}
	if providerID != "" {
		query += " WHERE provider_id = ?"
		args = append(args, providerID)
	}
	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []mgmt.ManagementAction
	for rows.Next() {
		var action mgmt.ManagementAction
		var requestStr string
		if err := rows.Scan(&action.ID, &action.Actor, &action.ProviderID, &action.ResourceID,
			&action.ActionID, &action.EntityID, &action.EntityName, &action.StatusCode,
			&action.Error, &requestStr, &action.CreatedAt); err != nil {
			return nil, err
		}
		if requestStr != "" {
			_ = json.Unmarshal([]byte(requestStr), &action.Request)
		}
		out = append(out, action)
	}
	return out, rows.Err()
}
