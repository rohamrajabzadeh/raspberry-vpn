package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ClashClient talks to sing-box's Clash API (experimental.clash_api). It
// powers restart-free server switching and per-server delay tests — both
// engines are uniform here because Xray servers are sing-box socks
// outbounds.
type ClashClient struct {
	base   string // e.g. "http://127.0.0.1:9090"
	secret string
	hc     *http.Client
	// timeout bounds an ordinary API call. It is applied per request rather
	// than as http.Client.Timeout because a delay test legitimately runs for
	// as long as the caller asked (see Delay).
	timeout time.Duration
}

// delayMargin is how long past a delay test's own timeout the HTTP request
// may run: sing-box answers only once the test has finished or timed out.
const delayMargin = 5 * time.Second

func NewClashClient(controller, secret string) *ClashClient {
	return &ClashClient{
		base:    "http://" + controller,
		secret:  secret,
		hc:      &http.Client{},
		timeout: 10 * time.Second,
	}
}

func (c *ClashClient) do(ctx context.Context, method, path string, body, out any) error {
	return c.doWithin(ctx, c.timeout, method, path, body, out)
}

func (c *ClashClient) doWithin(ctx context.Context, timeout time.Duration, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("clash API %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// SelectorInfo describes a selector proxy's current selection and members.
type SelectorInfo struct {
	Name string   `json:"name"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

// Selector returns the PROXY selector's current state.
func (c *ClashClient) Selector(ctx context.Context) (*SelectorInfo, error) {
	var info SelectorInfo
	if err := c.do(ctx, http.MethodGet, "/proxies/"+SelectorTag, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// Select switches the PROXY selector to the given outbound tag (server
// Tag(), "direct", or "auto") with no process restart.
func (c *ClashClient) Select(ctx context.Context, tag string) error {
	return c.do(ctx, http.MethodPut, "/proxies/"+SelectorTag,
		map[string]string{"name": tag}, nil)
}

// Delay measures real end-to-end latency through a specific outbound tag.
// Returns milliseconds. A zero delay with no error means the endpoint
// responded but reported 0 (rare); callers treat >0 as usable.
func (c *ClashClient) Delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error) {
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", strconv.Itoa(int(timeout.Milliseconds())))
	var res struct {
		Delay int `json:"delay"`
	}
	// With a deadline equal to the test's own timeout, a slow but successful
	// test raced the client and came back as a client-side timeout.
	err := c.doWithin(ctx, timeout+delayMargin, http.MethodGet,
		"/proxies/"+url.PathEscape(tag)+"/delay?"+q.Encode(), nil, &res)
	if err != nil {
		return 0, err
	}
	return res.Delay, nil
}

// Version returns the running sing-box version reported by the Clash API;
// doubles as a readiness probe (returns error until the API is up).
func (c *ClashClient) Version(ctx context.Context) (string, error) {
	var res struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, &res); err != nil {
		return "", err
	}
	return res.Version, nil
}
