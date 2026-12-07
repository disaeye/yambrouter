package transport

import (
	"testing"

	"github.com/yambrouter/yambrouter/internal/model"
)

func TestManager_ClientCachingAndProxy(t *testing.T) {
	mgr := NewManager()

	p1 := &model.Provider{
		ID:   "p1",
		Name: "Direct Provider",
	}

	c1 := mgr.Client(p1)
	if c1 == nil {
		t.Fatal("expected non-nil client")
	}

	// Should return the exact same cached client instance
	c1Again := mgr.Client(p1)
	if c1 != c1Again {
		t.Fatal("expected cached client instance to be reused")
	}

	// Provider with proxy
	p2 := &model.Provider{
		ID:   "p2",
		Name: "Proxied Provider",
		Meta: &model.ProviderMeta{
			ProxyURL: "http://127.0.0.1:8080",
		},
	}

	c2 := mgr.Client(p2)
	if c2 == nil {
		t.Fatal("expected non-nil client for proxied provider")
	}
	if c2 == c1 {
		t.Fatal("proxied client must not share instance with direct client")
	}

	// Dynamic update of proxy URL invalidates cache
	p2Updated := &model.Provider{
		ID:   "p2",
		Name: "Proxied Provider",
		Meta: &model.ProviderMeta{
			ProxyURL: "http://127.0.0.1:9090",
		},
	}
	c2Updated := mgr.Client(p2Updated)
	if c2Updated == c2 {
		t.Fatal("changing proxyURL must produce a new client instance")
	}

	mgr.CloseIdleConnections()
}

func TestManager_ProxyPoolResolution(t *testing.T) {
	mgr := NewManager()
	poolURL := "socks5://127.0.0.1:1080"
	mgr.SetProxyResolver(func(proxyID string) string {
		if proxyID == "pxy_1" {
			return poolURL
		}
		return ""
	})

	p := &model.Provider{
		ID:   "p1",
		Name: "Pool Provider",
		Meta: &model.ProviderMeta{
			ProxyID:  "pxy_1",
			ProxyURL: "http://127.0.0.1:8888",
		},
	}

	if got := mgr.ResolveProxyURL(p); got != poolURL {
		t.Fatalf("expected pool URL %q, got %q", poolURL, got)
	}
	c1 := mgr.Client(p)

	// Changing the resolved URL in the pool invalidates on next Client() call.
	poolURL = "http://127.0.0.1:7890"
	c2 := mgr.Client(p)
	if c1 == c2 {
		t.Fatal("expected new client when resolved pool URL changes")
	}

	if _, err := ValidateProxyURL("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("expected unsupported scheme error")
	}
	if _, err := ValidateProxyURL("socks5h://127.0.0.1:1080"); err != nil {
		t.Fatalf("expected socks5h to be valid, got %v", err)
	}
}
