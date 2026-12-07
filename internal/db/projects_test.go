package db

import (
	"context"
	"sync"
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

func newProject(t *testing.T, quota int64) (*Store, *model.Project) {
	t.Helper()
	s, err := NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	p := &model.Project{Name: "team", TokenQuota: quota}
	if err := s.CreateProject(p); err != nil {
		t.Fatal(err)
	}
	return s, p
}

// TestProjectBudgetIsSharedAcrossKeys is the whole point of the feature: a team
// must not be able to exceed its allowance by minting additional keys, which is
// exactly what a per-key-only budget allowed.
func TestProjectBudgetIsSharedAcrossKeys(t *testing.T) {
	s, p := newProject(t, 100)
	ctx := context.Background()

	k1 := &model.ApiKey{Name: "k1", Key: "sk-k1", Role: "standard", ProjectID: p.ID}
	k2 := &model.ApiKey{Name: "k2", Key: "sk-k2", Role: "standard", ProjectID: p.ID}
	if err := s.CreateApiKey(k1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateApiKey(k2); err != nil {
		t.Fatal(err)
	}

	// k1 spends 60 of the 100.
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 60); err != nil || !ok {
		t.Fatalf("k1 reserve: ok=%v err=%v", ok, err)
	}
	if err := s.SettleProjectTokens(ctx, p.ID, 60, 60, 0); err != nil {
		t.Fatal(err)
	}

	// k2 asks for 60 more: only 40 remains, so this must be refused even
	// though k2 itself has spent nothing.
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 60); err != nil || ok {
		t.Fatalf("k2 must be refused by the shared budget: ok=%v err=%v", ok, err)
	}
	// What does fit is allowed.
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 40); err != nil || !ok {
		t.Fatalf("remaining budget should be usable: ok=%v err=%v", ok, err)
	}
}

// TestProjectReservationIsAtomicUnderConcurrency: two keys reserving at the same
// instant must not both succeed on the same remaining budget. A read-then-write
// check would let them overspend.
func TestProjectReservationIsAtomicUnderConcurrency(t *testing.T) {
	s, p := newProject(t, 100)
	ctx := context.Background()

	const workers = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.ReserveProjectTokens(ctx, p.ID, 10)
			if err != nil {
				return
			}
			if ok {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if granted != 10 {
		t.Fatalf("exactly 10 reservations of 10 fit in a 100 budget, got %d", granted)
	}
}

// TestUnlimitedProjectAlwaysReserves: quota 0 means no budget, which must not be
// mistaken for "budget of zero".
func TestUnlimitedProjectAlwaysReserves(t *testing.T) {
	s, p := newProject(t, 0)
	for i := 0; i < 5; i++ {
		ok, err := s.ReserveProjectTokens(context.Background(), p.ID, 1_000_000)
		if err != nil || !ok {
			t.Fatalf("an unlimited project must always reserve: ok=%v err=%v", ok, err)
		}
	}
}

// TestDisabledOrExpiredProjectRejectsSpending makes suspending a team effective
// without touching its keys.
func TestDisabledOrExpiredProjectRejectsSpending(t *testing.T) {
	s, p := newProject(t, 0)
	ctx := context.Background()

	p.Status = "disabled"
	if err := s.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 10); err != nil || ok {
		t.Fatalf("a disabled project must not admit spending: ok=%v err=%v", ok, err)
	}

	p.Status = "active"
	if err := s.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 10); !ok {
		t.Fatal("re-enabling should restore spending")
	}
}

// TestDeletedProjectStopsItsKeys: a key pointing at a project that no longer
// exists must not silently become unlimited.
func TestDeletedProjectStopsItsKeys(t *testing.T) {
	s, p := newProject(t, 100)
	ctx := context.Background()
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 10); err != nil || !ok {
		t.Fatalf("setup reserve failed: %v", err)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ReserveProjectTokens(ctx, p.ID, 10); err != nil || ok {
		t.Fatalf("a deleted project must not admit spending: ok=%v err=%v", ok, err)
	}
}

// TestDeleteProjectDetachesKeysNotDeletesThem: deleting a team must not destroy
// credentials, which would break every client using them.
func TestDeleteProjectDetachesKeysNotDeletesThem(t *testing.T) {
	s, p := newProject(t, 100)
	k := &model.ApiKey{Name: "k", Key: "sk-k", Role: "standard", ProjectID: p.ID}
	if err := s.CreateApiKey(k); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetApiKey(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("the key must survive its project's deletion")
	}
	if got.ProjectID != "" {
		t.Errorf("the key should be detached, got project %q", got.ProjectID)
	}
}

// TestProjectUsageResetStartsANewPeriod: a quota is usually per-period, so the
// counter must be resettable without deleting the project (which would detach
// every key).
func TestProjectUsageResetStartsANewPeriod(t *testing.T) {
	s, p := newProject(t, 100)
	ctx := context.Background()
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 100); !ok {
		t.Fatal("setup")
	}
	s.SettleProjectTokens(ctx, p.ID, 100, 100, 1.5)

	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 10); ok {
		t.Fatal("budget should be exhausted")
	}
	if err := s.ResetProjectUsage(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	u, err := s.ProjectUsageOf(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.TokensUsed != 0 || u.CostUsedUSD != 0 {
		t.Errorf("reset left usage behind: %+v", u)
	}
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 10); !ok {
		t.Error("a reset project should have budget again")
	}
}

// TestProjectCostBudgetIsAccumulated keeps the currency dimension honest: a
// token cap and a cost cap measure different things.
func TestProjectCostBudgetIsAccumulated(t *testing.T) {
	s, p := newProject(t, 0)
	ctx := context.Background()
	if err := s.SettleProjectTokens(ctx, p.ID, 10, 10, 2.25); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleProjectTokens(ctx, p.ID, 10, 10, 0.75); err != nil {
		t.Fatal(err)
	}
	u, err := s.ProjectUsageOf(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.CostUsedUSD != 3.0 {
		t.Errorf("cost should accumulate to 3.0, got %v", u.CostUsedUSD)
	}
	if u.TokensUsed != 20 {
		t.Errorf("tokens should accumulate to 20, got %v", u.TokensUsed)
	}
}

// TestStaleProjectReservationsAreReclaimed: a crashed request must not hold a
// team's budget forever.
func TestStaleProjectReservationsAreReclaimed(t *testing.T) {
	s, p := newProject(t, 100)
	ctx := context.Background()
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 100); !ok {
		t.Fatal("setup")
	}
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 10); ok {
		t.Fatal("budget should be fully reserved")
	}
	// A zero max-age makes every existing reservation stale.
	if _, err := s.ReleaseStaleProjectReservations(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ReserveProjectTokens(ctx, p.ID, 50); !ok {
		t.Error("reclaiming reservations should free the budget")
	}
}

// TestProjectKeyReassignment preserves credentials across regrouping.
func TestProjectKeyReassignment(t *testing.T) {
	s, p1 := newProject(t, 0)
	p2 := &model.Project{Name: "other"}
	if err := s.CreateProject(p2); err != nil {
		t.Fatal(err)
	}
	k := &model.ApiKey{Name: "k", Key: "sk-k", Role: "standard", ProjectID: p1.ID}
	if err := s.CreateApiKey(k); err != nil {
		t.Fatal(err)
	}

	target := p2.ID
	if _, err := s.UpdateApiKey(k.ID, ApiKeyPatch{ProjectID: &target}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetApiKey(k.ID)
	if got.ProjectID != p2.ID {
		t.Errorf("key should have moved to %s, got %s", p2.ID, got.ProjectID)
	}

	// And detaching must be possible with an explicit empty string.
	empty := ""
	if _, err := s.UpdateApiKey(k.ID, ApiKeyPatch{ProjectID: &empty}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetApiKey(k.ID)
	if got.ProjectID != "" {
		t.Errorf("key should be detached, got %q", got.ProjectID)
	}
}
