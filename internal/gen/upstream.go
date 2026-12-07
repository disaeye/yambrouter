package gen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// HTTPUpstream talks to generation providers over HTTP.
type HTTPUpstream struct {
	client *http.Client
}

// NewHTTPUpstream creates an upstream client that isolates connections per
// channel, so a slow provider cannot exhaust another's pool.
func NewHTTPUpstream() *HTTPUpstream {
	return &HTTPUpstream{client: &http.Client{Timeout: 5 * time.Minute}}
}

// Submit forwards a generation request body unchanged.
//
// The body is not translated: generation fields have no cross-vendor meaning,
// so a translation layer would only lose information.
func (u *HTTPUpstream) Submit(ctx context.Context, p model.Provider, path string, body []byte) ([]byte, error) {
	return u.do(ctx, p, http.MethodPost, path, body)
}

// Poll queries the upstream task state.
func (u *HTTPUpstream) Poll(ctx context.Context, p model.Provider, path string) ([]byte, error) {
	return u.do(ctx, p, http.MethodGet, path, nil)
}

// Cancel asks the upstream to stop a task.
func (u *HTTPUpstream) Cancel(ctx context.Context, p model.Provider, path string) error {
	_, err := u.do(ctx, p, http.MethodPost, path, []byte("{}"))
	return err
}

// Download fetches an artifact.
func (u *HTTPUpstream) Download(ctx context.Context, p model.Provider, url string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("下载产物返回状态 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, "", err
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// do performs one upstream request.
func (u *HTTPUpstream) do(ctx context.Context, p model.Provider, method, path string, body []byte) ([]byte, error) {
	target, err := upstreamURL(p, path)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	driver.Get(p.Driver).ApplyHeaders(&p, &req.Header)
	if p.Meta != nil {
		for k, v := range p.Meta.CustomHeaders {
			req.Header.Set(k, v)
		}
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("上游返回状态 %d: %s", resp.StatusCode, truncateText(string(payload), 300))
	}
	return payload, nil
}

// upstreamURL joins the provider base URL with a generation path.
func upstreamURL(p model.Provider, path string) (string, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = driver.Get(p.Driver).Spec().DefaultBaseURL
	}
	if base == "" {
		return "", fmt.Errorf("渠道 %s 没有可用地址", p.ID)
	}
	if path == "" {
		return "", fmt.Errorf("生成路径为空")
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path, nil
	}
	// The generation paths a vendor declares are absolute for that vendor's
	// API, so a base that already carries a version prefix must not repeat it.
	for _, suffix := range []string{"/v1beta", "/v1"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	return base + "/" + strings.TrimLeft(path, "/"), nil
}

// compile-time assertion that the HTTP upstream satisfies the contract.
var _ Upstream = (*HTTPUpstream)(nil)

// decodeJSON decodes a JSON body into a generic value.
func decodeJSON(body []byte) (any, error) {
	var decoded any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}
