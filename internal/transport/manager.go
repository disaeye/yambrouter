package transport

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// Manager manages pooled, isolated HTTP clients and transports for each provider,
// supporting per-provider HTTP/HTTPS/SOCKS5 proxies, timeouts, and connection reuse.
type Manager struct {
	mu            sync.RWMutex
	clients       map[string]*cachedClient
	proxyResolver func(proxyID string) string
}

type cachedClient struct {
	client      *http.Client
	fingerprint string
}

// NewManager initializes the transport manager.
func NewManager() *Manager {
	return &Manager{
		clients: make(map[string]*cachedClient),
	}
}

// SetProxyResolver installs a callback that maps a managed ProxyNode ID to its URL.
func (m *Manager) SetProxyResolver(fn func(proxyID string) string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proxyResolver = fn
	// Clear cached transports so updated resolver takes effect on next request.
	m.clients = make(map[string]*cachedClient)
}

// Invalidate clears cached provider clients so updated proxy settings take effect immediately.
func (m *Manager) Invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients = make(map[string]*cachedClient)
}

// ResolveProxyURL returns the effective outbound proxy URL for a provider.
func (m *Manager) ResolveProxyURL(p *model.Provider) string {
	if p == nil || p.Meta == nil {
		return ""
	}
	if p.Meta.ProxyID != "" {
		m.mu.RLock()
		resolver := m.proxyResolver
		m.mu.RUnlock()
		if resolver != nil {
			if resolved := strings.TrimSpace(resolver(p.Meta.ProxyID)); resolved != "" {
				return resolved
			}
		}
	}
	return strings.TrimSpace(p.Meta.ProxyURL)
}

// Client returns or creates an isolated *http.Client configured for the given provider.
func (m *Manager) Client(p *model.Provider) *http.Client {
	if p == nil {
		return http.DefaultClient
	}

	proxyURL := m.ResolveProxyURL(p)
	proxyID := ""
	if p.Meta != nil {
		proxyID = p.Meta.ProxyID
	}
	fp := fmt.Sprintf("%s|%s|%s", p.ID, proxyID, proxyURL)

	m.mu.RLock()
	cached, ok := m.clients[p.ID]
	if ok && cached.fingerprint == fp {
		m.mu.RUnlock()
		return cached.client
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()

	// Double check after lock
	if cached, ok := m.clients[p.ID]; ok && cached.fingerprint == fp {
		return cached.client
	}

	client := m.buildClient(proxyURL, 5*time.Minute)
	m.clients[p.ID] = &cachedClient{
		client:      client,
		fingerprint: fp,
	}
	return client
}

// ProbeClient returns an *http.Client with a short timeout for health checks and metadata fetches.
func (m *Manager) ProbeClient(p *model.Provider) *http.Client {
	proxyURL := m.ResolveProxyURL(p)
	return m.buildClient(proxyURL, 15*time.Second)
}

// ValidateProxyURL checks that a proxy URL uses a supported scheme and specifies a host.
func ValidateProxyURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("proxy url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (want http, https, socks5, or socks5h)", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("proxy url must include host:port")
	}
	return u, nil
}

// TestProxy verifies connectivity through rawProxy to targetURL and returns latency in ms.
func TestProxy(ctx context.Context, rawProxy string, targetURL string) (int64, int, error) {
	if _, err := ValidateProxyURL(rawProxy); err != nil {
		return 0, 0, err
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = "https://cp.cloudflare.com/generate_204"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid target url: %w", err)
	}
	client := (&Manager{}).buildClient(rawProxy, 10*time.Second)
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return latency, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	if resp.StatusCode >= 500 {
		return latency, resp.StatusCode, fmt.Errorf("target responded with status %d", resp.StatusCode)
	}
	return latency, resp.StatusCode, nil
}

func (m *Manager) buildClient(rawProxy string, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}

	if rawProxy != "" {
		if u, err := ValidateProxyURL(rawProxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}

	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

// CloseIdleConnections releases all idle pooled connections.
func (m *Manager) CloseIdleConnections() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.clients {
		if tr, ok := c.client.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	m.clients = make(map[string]*cachedClient)
}
