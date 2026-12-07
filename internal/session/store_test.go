package session

import (
	"testing"
	"time"
)

func TestSessionStore_BindGetUnbind(t *testing.T) {
	s := NewStore(50 * time.Millisecond)

	s.Bind("sess-1", "prov-A", "claude-3-7-sonnet")

	prov, found := s.Get("sess-1")
	if !found || prov != "prov-A" {
		t.Fatalf("expected prov-A, got %q (found=%v)", prov, found)
	}

	if s.Count() != 1 {
		t.Fatalf("expected count 1, got %d", s.Count())
	}

	s.Unbind("sess-1")
	_, found = s.Get("sess-1")
	if found {
		t.Fatal("expected sess-1 to be unbound")
	}

	if s.Count() != 0 {
		t.Fatalf("expected count 0, got %d", s.Count())
	}
}

func TestSessionStore_Expiry(t *testing.T) {
	s := NewStore(30 * time.Millisecond)
	s.Bind("sess-exp", "prov-B", "claude-3-5-sonnet")

	time.Sleep(50 * time.Millisecond)
	_, found := s.Get("sess-exp")
	if found {
		t.Fatal("expected sess-exp to be expired")
	}
}
