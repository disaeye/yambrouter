package server

import "context"

// adminActorKey carries the authenticated admin token's name.
type adminActorKey struct{}

// WithAdminActor records which admin token made a request.
func WithAdminActor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, adminActorKey{}, name)
}

// adminScopeKey carries the authenticated admin token's scope.
type adminScopeKey struct{}

// WithAdminScope records the acting token's scope.
func WithAdminScope(ctx context.Context, scope string) context.Context {
	return context.WithValue(ctx, adminScopeKey{}, scope)
}

// AdminScope reads the authenticated admin token's scope, if any.
func AdminScope(ctx context.Context) string {
	if v, ok := ctx.Value(adminScopeKey{}).(string); ok {
		return v
	}
	return ""
}

// AdminActor reads the authenticated admin token's name, if any.
//
// It exists so a mutating handler can attribute a change in the audit trail.
// Without it, a control-plane change would be recorded as having happened but
// not by whom, which is the first question asked after an incident.
func AdminActor(ctx context.Context) string {
	if v, ok := ctx.Value(adminActorKey{}).(string); ok {
		return v
	}
	return ""
}
