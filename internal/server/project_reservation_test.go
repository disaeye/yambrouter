package server

import (
	"context"
	"testing"

	"github.com/yambrouter/yambrouter/internal/db"
	"github.com/yambrouter/yambrouter/internal/model"
)

// TestStartupReleasesLeakedProjectReservations covers the team budget at the
// point that matters: process startup.
//
// A project reservation is taken before the upstream call and returned at
// settlement. A process that dies in between leaves it behind, and because
// admission tests "committed + reserved + estimate <= quota", the leftover
// quietly shrinks what the whole team can spend. On a small budget one crashed
// request is enough to make the project reject every key it owns, while each
// individual key still reports almost no usage — the same shape as a per-key
// reservation leak, one level up.
func TestStartupReleasesLeakedProjectReservations(t *testing.T) {
	store, err := db.NewStore(":memory:")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	p := &model.Project{Name: "team", TokenQuota: 1000}
	if err := store.CreateProject(p); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if ok, err := store.ReserveProjectTokens(ctx, p.ID, 900); err != nil || !ok {
		t.Fatalf("setup reservation: ok=%v err=%v", ok, err)
	}
	if ok, _ := store.ReserveProjectTokens(ctx, p.ID, 200); ok {
		t.Fatal("budget should be exhausted by the leaked reservation")
	}

	if _, err := store.ReconcileProjectReservations(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if ok, err := store.ReserveProjectTokens(ctx, p.ID, 200); err != nil || !ok {
		t.Errorf("project budget still held after startup reconciliation: ok=%v err=%v", ok, err)
	}
}
