package subs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// UserAgent identifies Resberry VPN to subscription servers. Some servers
// gate the response body format on a v2ray-compatible UA.
const UserAgent = "ResberryVPN/1.0 (sing-box compatible)"

// Limits on untrusted subscription input. A subscription is fetched from a
// third party on a timer; without bounds a hostile or broken one could grow
// the server table, the error report and the daemon's memory without limit.
const (
	maxBodyBytes = 4 << 20 // fetched body
	maxLineBytes = 8 << 10 // one share link
	maxServers   = 2000    // servers imported from one blob
	maxErrors    = 50      // error strings kept; Skipped keeps the full count
	maxRedirects = 3
)

// ParseResult is the outcome of decoding a subscription or a pasted blob.
type ParseResult struct {
	Servers  []*model.ServerProfile
	Total    int      // non-empty, non-comment lines seen
	Imported int      // successfully parsed
	Skipped  int      // lines not imported, for any reason
	Errors   []string // human-readable, for at most the first maxErrors skipped lines
	UserInfo *UserInfo
}

// UserInfo is decoded from the subscription-userinfo response header
// (bytes, and an expiry unix timestamp), when present.
type UserInfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// ParseBlob decodes a pasted blob or fetched subscription body: it may be
// base64 of a link list, or a raw newline-separated link list.
func ParseBlob(blob string) *ParseResult {
	text := strings.TrimSpace(blob)
	// A subscription body is usually one big base64 line. Try to decode the
	// whole thing first; fall back to treating it as plaintext links.
	if !strings.Contains(text, "://") {
		if decoded, err := decodeBase64Loose(text); err == nil && strings.Contains(string(decoded), "://") {
			text = string(decoded)
		}
	}

	const bom = "\ufeff"
	res := &ParseResult{}
	// Skipped lines are reported by line number, never by quoting the line:
	// the first characters of a share link are its credential.
	skip := func(lineNo int, reason string) {
		res.Skipped++
		if len(res.Errors) < maxErrors {
			res.Errors = append(res.Errors, fmt.Sprintf("line %d: %s", lineNo, reason))
		}
	}
	overLimit := 0
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, bom))
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
			continue
		}
		res.Total++
		if res.Imported >= maxServers {
			res.Skipped++
			overLimit++
			continue
		}
		if len(line) > maxLineBytes {
			skip(i+1, "line too long")
			continue
		}
		p, err := ParseLink(line)
		if err != nil {
			skip(i+1, err.Error())
			continue
		}
		res.Servers = append(res.Servers, p)
		res.Imported++
	}
	if overLimit > 0 {
		res.Errors = append(res.Errors, fmt.Sprintf(
			"server limit reached: imported the first %d, ignored %d more line(s)", maxServers, overLimit))
	}
	dedupeNames(res.Servers)
	return res
}

// Fetch retrieves a subscription URL and parses its body. Fetching happens
// on whatever route the provided client uses; callers choose direct vs
// through-tunnel by passing an appropriate client, normally
// one built by NewHTTPClient. A nil client fetches directly.
//
// Whatever the client, Fetch applies its own redirect policy (see
// redirectPolicy) for the duration of the call.
func Fetch(ctx context.Context, client *http.Client, subURL string) (*ParseResult, error) {
	u, err := url.Parse(strings.TrimSpace(subURL))
	if err != nil {
		return nil, fmt.Errorf("invalid subscription URL: %w", scrubError(err))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("subscription URL must be http or https")
	}
	if u.Hostname() == "" {
		return nil, errors.New("subscription URL has no host")
	}
	if client == nil {
		client = NewHTTPClient(nil)
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, scrubError(err)
	}
	req.Header.Set("User-Agent", UserAgent)

	// Work on a copy so the caller's client keeps its own redirect policy.
	c := *client
	resolve := !usesProxy(client, req)
	c.CheckRedirect = redirectPolicy(isInternalHost(ctx, u.Hostname(), resolve), resolve)

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch subscription: %w", scrubError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("subscription returned HTTP %d", resp.StatusCode)
	}

	// Read one byte past the cap: an over-long body is an error, not a
	// silently truncated server list (which would prune the missing servers).
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read subscription: %w", scrubError(err))
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("subscription body exceeds %d MiB", maxBodyBytes>>20)
	}

	res := ParseBlob(string(body))
	res.UserInfo = parseUserInfo(resp.Header.Get("subscription-userinfo"))
	return res, nil
}

// parseUserInfo decodes "upload=1; download=2; total=3; expire=4".
func parseUserInfo(header string) *UserInfo {
	if header == "" {
		return nil
	}
	ui := &UserInfo{}
	found := false
	for _, part := range strings.Split(header, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "upload":
			ui.Upload, found = n, true
		case "download":
			ui.Download, found = n, true
		case "total":
			ui.Total, found = n, true
		case "expire":
			ui.Expire, found = n, true
		}
	}
	if !found {
		return nil
	}
	return ui
}

// dedupeNames appends " (2)", " (3)", … to duplicate display names. A
// generated name is never one that is already in use, whether by another
// generated name or by a server genuinely called "A (2)".
func dedupeNames(servers []*model.ServerProfile) {
	taken := make(map[string]bool, len(servers))
	for _, s := range servers {
		taken[s.Name] = true
	}
	seen := map[string]bool{}
	next := map[string]int{}
	for _, s := range servers {
		if !seen[s.Name] {
			seen[s.Name] = true
			continue
		}
		base, n := s.Name, next[s.Name]
		if n < 2 {
			n = 2
		}
		for {
			candidate := fmt.Sprintf("%s (%d)", base, n)
			n++
			if !taken[candidate] {
				s.Name = candidate
				break
			}
		}
		next[base] = n
		taken[s.Name], seen[s.Name] = true, true
	}
}
