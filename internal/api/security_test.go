package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

// raw performs a request with full control over headers and returns the
// status and body text.
func (e *testEnv) raw(t *testing.T, client *http.Client, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "ResberryVPN")
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

const exampleVLESS = `vless://11111111-2222-4333-8444-555555555555@server.example.com:443?type=ws&security=tls&path=/x&host=server.example.com#Example`

func (e *testEnv) addServer(t *testing.T, link string) string {
	t.Helper()
	code, body := e.do(t, http.MethodPost, "/api/v1/servers", fmt.Sprintf(`{"link":%q}`, link))
	if code != http.StatusCreated {
		t.Fatalf("add server = %d %v", code, body)
	}
	return body["profile"].(map[string]any)["id"].(string)
}

func TestLoginRateLimitIgnoresForwardedHeaders(t *testing.T) {
	// A client must not get a fresh rate-limit bucket by inventing the
	// X-Forwarded-For / X-Real-IP headers.
	e := newTestEnv(t)
	c := newClient()
	var last int
	for i := 0; i < 8; i++ {
		last, _ = e.raw(t, c, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"wrong"}`,
			map[string]string{"X-Forwarded-For": fmt.Sprintf("10.9.8.%d", i), "X-Real-IP": fmt.Sprintf("10.9.7.%d", i)})
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("8th failed login with spoofed headers = %d, want 429", last)
	}
	// And the right password is refused too while limited.
	if code, _ := e.raw(t, c, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin"}`, nil); code != http.StatusTooManyRequests {
		t.Errorf("login while rate limited = %d, want 429", code)
	}
}

func TestFailedLoginDoesNotStoreSubmittedUsername(t *testing.T) {
	e := newTestEnv(t)
	huge := strings.Repeat("A", 3000)
	if code, _ := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/login",
		fmt.Sprintf(`{"username":%q,"password":"x"}`, huge), nil); code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", code)
	}
	events, err := e.store.ListEvents(10, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("events = %v, %v", events, err)
	}
	if got := events[0].Actor; got != "anonymous" {
		t.Errorf("failed-login actor = %q, want the constant \"anonymous\"", got[:min(len(got), 40)])
	}
	// A body over the login limit is rejected outright.
	if code, _ := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/login",
		fmt.Sprintf(`{"username":%q,"password":"x"}`, strings.Repeat("A", 8000)), nil); code != http.StatusBadRequest {
		t.Errorf("oversized login body = %d, want 400", code)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	e := newTestEnv(t)
	if code := e.login(t, "admin", "admin"); code != 200 {
		t.Fatalf("login = %d", code)
	}
	// An attacker's copy of the cookie.
	u := e.srv.URL
	stolen := newClient()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	stolen.Jar.SetCookies(req.URL, e.client.Jar.Cookies(req.URL))
	if code, _ := e.raw(t, stolen, http.MethodGet, "/api/v1/auth/me", "", nil); code != 200 {
		t.Fatalf("copied cookie should work before logout, got %d", code)
	}

	if code, _ := e.do(t, http.MethodPost, "/api/v1/auth/logout", ""); code != 200 {
		t.Fatalf("logout = %d", code)
	}
	if code, _ := e.raw(t, stolen, http.MethodGet, "/api/v1/auth/me", "", nil); code != http.StatusUnauthorized {
		t.Errorf("copied cookie after logout = %d, want 401", code)
	}
}

func TestAnonymousLogoutDoesNotRevokeSessions(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	if code, _ := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/logout", "", nil); code != 200 {
		t.Fatalf("anonymous logout = %d", code)
	}
	if code, _ := e.do(t, http.MethodGet, "/api/v1/auth/me", ""); code != 200 {
		t.Errorf("admin session after someone else's logout = %d, want 200", code)
	}
}

func TestPasswordChangeRevokesOtherSessions(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	other := newClient()
	if code, _ := e.raw(t, other, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin"}`, nil); code != 200 {
		t.Fatalf("second login = %d", code)
	}

	if code, _ := e.do(t, http.MethodPut, "/api/v1/auth/password", `{"current":"admin","new":"short"}`); code != http.StatusBadRequest {
		t.Errorf("short new password = %d, want 400", code)
	}
	if code, _ := e.do(t, http.MethodPut, "/api/v1/auth/password", `{"current":"wrong","new":"a-much-longer-password"}`); code != http.StatusForbidden {
		t.Errorf("wrong current password = %d, want 403", code)
	}
	if code, body := e.do(t, http.MethodPut, "/api/v1/auth/password", `{"current":"admin","new":"a-much-longer-password"}`); code != 200 {
		t.Fatalf("change password = %d %v", code, body)
	}
	// The session that changed it stays signed in...
	if code, _ := e.do(t, http.MethodGet, "/api/v1/auth/me", ""); code != 200 {
		t.Errorf("own session after password change = %d, want 200", code)
	}
	// ...every other one is out.
	if code, _ := e.raw(t, other, http.MethodGet, "/api/v1/auth/me", "", nil); code != http.StatusUnauthorized {
		t.Errorf("other session after password change = %d, want 401", code)
	}
	// Old password no longer works; new one does.
	if code, _ := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"admin"}`, nil); code != http.StatusUnauthorized {
		t.Errorf("old password = %d, want 401", code)
	}
	if code, _ := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"a-much-longer-password"}`, nil); code != 200 {
		t.Errorf("new password = %d, want 200", code)
	}
}

func TestHostGuardBlocksRebinding(t *testing.T) {
	e := newTestEnv(t)
	code, body := e.raw(t, newClient(), http.MethodPost, "/api/v1/auth/login",
		`{"username":"admin","password":"admin"}`, map[string]string{"Host": "attacker.example:4000"})
	if code != http.StatusMisdirectedRequest {
		t.Fatalf("login under a foreign Host = %d %s, want 421", code, body)
	}
	// IP literals and localhost are always fine.
	for _, h := range []string{"192.168.1.50:4000", "localhost:4000", "[fe80::1]:4000"} {
		if code, _ := e.raw(t, newClient(), http.MethodGet, "/api/v1/healthz", "", map[string]string{"Host": h}); code != 200 {
			t.Errorf("Host %q = %d, want 200", h, code)
		}
	}
}

func TestWebSocketRejectsCrossOrigin(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/ws/logs"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: e.client,
		HTTPHeader: http.Header{"Origin": []string{"http://evil.example"}},
	})
	if err == nil {
		c.CloseNow()
		t.Fatal("cross-origin WebSocket was accepted")
	}
	// Same origin still works.
	c, _, err = websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: e.client,
		HTTPHeader: http.Header{"Origin": []string{e.srv.URL}},
	})
	if err != nil {
		t.Fatalf("same-origin WebSocket refused: %v", err)
	}
	c.CloseNow()
}

func TestSettingsAreValidatedAndAtomic(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")

	bad := []string{
		`{"mgmt_lan":"garbage"}`,
		`{"tun_mtu":"50"}`,
		`{"tun_mtu":"1e3"}`,
		`{"kill_switch":"banana"}`,
		`{"health_interval_m":"153722868"}`, // used to overflow into a hot loop
		`{"health_interval_m":"0"}`,
		`{"sub_refresh_hours":"-1"}`,
		`{"speedtest_region":"mars"}`,
		`{"tun_mtu":1400}`, // numbers must be strings
	}
	for _, body := range bad {
		if code, _ := e.do(t, http.MethodPut, "/api/v1/settings", body); code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", body, code)
		}
	}
	// One invalid key rejects the whole request: nothing is stored.
	if code, _ := e.do(t, http.MethodPut, "/api/v1/settings", `{"sub_refresh_hours":"5","bogus":"1"}`); code != http.StatusBadRequest {
		t.Fatalf("mixed valid/invalid = %d, want 400", code)
	}
	_, s := e.do(t, http.MethodGet, "/api/v1/settings", "")
	if s["sub_refresh_hours"] != "12" || s["tun_mtu"] != "1400" || s["mgmt_lan"] != "" || s["kill_switch"] != "on" {
		t.Errorf("settings changed by rejected requests: %v", s)
	}
	// Valid values are stored in canonical form.
	if code, s := e.do(t, http.MethodPut, "/api/v1/settings", `{"mgmt_lan":"192.168.1.77/24","speedtest_region":"ir"}`); code != 200 ||
		s["mgmt_lan"] != "192.168.1.0/24" || s["speedtest_region"] != "ir" {
		t.Errorf("valid settings = %d %v", code, s)
	}
}

func TestWiFiRejectsConfigInjection(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	base := `{"ssid":%q,"passphrase":%q,"band":"2.4","channel":6,"country":%q}`
	cases := map[string]string{
		"newline in passphrase": fmt.Sprintf(base, "Net", "aaaaaaaa\nwpa=0", "US"),
		"newline in ssid":       fmt.Sprintf(base, "Net\nwpa=0", "strongpass1", "US"),
		"newline in country":    fmt.Sprintf(base, "Net", "strongpass1", "U\n"),
		"non-ascii passphrase":  fmt.Sprintf(base, "Net", "pässwörd123", "US"),
		"channel not allowed":   `{"ssid":"Net","passphrase":"strongpass1","band":"2.4","channel":13,"country":"US"}`,
	}
	for name, body := range cases {
		if code, resp := e.do(t, http.MethodPut, "/api/v1/wifi", body); code != http.StatusBadRequest {
			t.Errorf("%s = %d %v, want 400", name, code, resp)
		}
	}
	// The interface is fixed by the gateway, whatever the client sends.
	code, resp := e.do(t, http.MethodPut, "/api/v1/wifi",
		`{"interface":"eth0","ssid":"Net","passphrase":"strongpass1","band":"2.4","channel":6,"country":"US"}`)
	if code != 200 {
		t.Fatalf("valid wifi = %d %v", code, resp)
	}
	if got := resp["config"].(map[string]any)["interface"]; got != "wlan0" {
		t.Errorf("stored interface = %v, want wlan0", got)
	}
}

func TestServerListDoesNotLeakCredentials(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	e.addServer(t, exampleVLESS)
	e.addServer(t, "socks5://proxyuser:proxypass@proxy.example.com:1080#P")

	for _, path := range []string{"/api/v1/servers", "/api/v1/connection"} {
		_, body := e.raw(t, e.client, http.MethodGet, path, "", nil)
		for _, secret := range []string{"11111111-2222-4333-8444-555555555555", "proxyuser", "proxypass", "vless://", "socks5://"} {
			if strings.Contains(body, secret) {
				t.Errorf("GET %s leaks %q", path, secret)
			}
		}
	}
}

func TestActiveRouteCannotBeDeletedOrDisabled(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	id := e.addServer(t, exampleVLESS)
	if code, body := e.do(t, http.MethodPost, "/api/v1/connection/select", fmt.Sprintf(`{"target":%q}`, id)); code != 200 {
		t.Fatalf("select = %d %v", code, body)
	}
	if code, _ := e.do(t, http.MethodDelete, "/api/v1/servers/"+id, ""); code != http.StatusConflict {
		t.Errorf("delete active server = %d, want 409", code)
	}
	if code, _ := e.do(t, http.MethodPut, "/api/v1/servers/"+id, `{"enabled":false}`); code != http.StatusConflict {
		t.Errorf("disable active server = %d, want 409", code)
	}
	e.do(t, http.MethodPost, "/api/v1/connection/select", `{"target":"direct"}`)
	if code, _ := e.do(t, http.MethodDelete, "/api/v1/servers/"+id, ""); code != 200 {
		t.Errorf("delete after switching away = %d, want 200", code)
	}
	// Unknown ids are reported, not swallowed.
	if code, _ := e.do(t, http.MethodDelete, "/api/v1/servers/nope", ""); code != http.StatusNotFound {
		t.Errorf("delete unknown = %d, want 404", code)
	}
	if code, _ := e.do(t, http.MethodPut, "/api/v1/servers/nope", `{"name":"x"}`); code != http.StatusNotFound {
		t.Errorf("update unknown = %d, want 404", code)
	}
	if code, _ := e.do(t, http.MethodPut, "/api/v1/servers/nope", `{"engine":"bogus"}`); code == 200 {
		t.Error("bogus engine accepted")
	}
}

func TestRefreshThatReturnsNoServersKeepsExistingOnes(t *testing.T) {
	// Providers and captive portals answer 200 with a web page when something
	// is wrong. That must not be read as "the subscription is now empty".
	var broken atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.Write([]byte("<html><body>Your plan has expired</body></html>"))
			return
		}
		w.Header().Set("subscription-userinfo", "upload=1; download=2; total=100; expire=0")
		fmt.Fprintln(w, exampleVLESS)
		fmt.Fprintln(w, strings.Replace(exampleVLESS, "server.example.com:443", "second.example.com:443", 1))
	}))
	defer upstream.Close()

	e := newTestEnv(t)
	e.api.subClient = func(*store.Subscription) (*http.Client, error) { return upstream.Client(), nil }
	e.login(t, "admin", "admin")

	code, body := e.do(t, http.MethodPost, "/api/v1/subs", fmt.Sprintf(`{"name":"Mine","url":%q}`, upstream.URL+"/sub?token=SECRETTOKEN"))
	if code != http.StatusCreated {
		t.Fatalf("create sub = %d %v", code, body)
	}
	subID := body["subscription"].(map[string]any)["id"].(string)
	if _, rows := e.doArray(t, http.MethodGet, "/api/v1/servers"); len(rows) != 2 {
		t.Fatalf("servers after import = %d, want 2", len(rows))
	}

	broken.Store(true)
	if code, _ := e.do(t, http.MethodPost, "/api/v1/subs/"+subID+"/refresh", ""); code != http.StatusBadGateway {
		t.Errorf("refresh of an empty response = %d, want 502", code)
	}
	if _, rows := e.doArray(t, http.MethodGet, "/api/v1/servers"); len(rows) != 2 {
		t.Errorf("servers after a broken refresh = %d, want 2 (must be kept)", len(rows))
	}

	// The list shows the host, never the tokenised URL.
	_, list := e.raw(t, e.client, http.MethodGet, "/api/v1/subs", "", nil)
	if strings.Contains(list, "SECRETTOKEN") {
		t.Error("GET /subs leaks the subscription URL token")
	}
	if !strings.Contains(list, `"server_count":2`) || !strings.Contains(list, `"last_status":"error:`) {
		t.Errorf("subscription view missing count or error status: %s", list)
	}
}

func TestSubscriptionThatCannotBeFetchedIsNotCreated(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer upstream.Close()
	e := newTestEnv(t)
	e.api.subClient = func(*store.Subscription) (*http.Client, error) { return upstream.Client(), nil }
	e.login(t, "admin", "admin")

	if code, _ := e.do(t, http.MethodPost, "/api/v1/subs", fmt.Sprintf(`{"url":%q}`, upstream.URL)); code != http.StatusBadGateway {
		t.Errorf("create with a failing fetch = %d, want 502", code)
	}
	if _, list := e.doArray(t, http.MethodGet, "/api/v1/subs"); len(list) != 0 {
		t.Errorf("failed subscription was kept: %d entries", len(list))
	}
	for _, u := range []string{"file:///etc/passwd", "/relative", "ftp://x.example/s", ""} {
		if code, _ := e.do(t, http.MethodPost, "/api/v1/subs", fmt.Sprintf(`{"url":%q}`, u)); code != http.StatusBadRequest {
			t.Errorf("create with URL %q = %d, want 400", u, code)
		}
	}
}

func TestDNSProfileIsValidated(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	bad := []string{
		`{"upstream":"1.1.1.1","mode":"tls","bootstrap":"1.1.1.1","rules":[{"match":"","action":"block"}]}`, // would block everything
		`{"upstream":"1.1.1.1","mode":"quic","bootstrap":"1.1.1.1"}`,
		`{"upstream":"not a host","mode":"tls","bootstrap":"1.1.1.1"}`,
		`{"upstream":"1.1.1.1","mode":"tls","bootstrap":"dns.example"}`,
		`{"upstream":"1.1.1.1","mode":"tls","bootstrap":"1.1.1.1","rules":[{"match":"a.example","action":"nuke"}]}`,
		`{"upstream":"dns.example","mode":"udp","bootstrap":"1.1.1.1"}`,
	}
	for _, body := range bad {
		if code, _ := e.do(t, http.MethodPut, "/api/v1/dns", body); code != http.StatusBadRequest {
			t.Errorf("PUT dns %s = %d, want 400", body, code)
		}
	}
	code, resp := e.do(t, http.MethodPut, "/api/v1/dns",
		`{"upstream":"DNS.Example","mode":"https","through_tunnel":true,"bootstrap":"9.9.9.9","ipv4_only":true,"rules":[{"match":".Ads.Example.","action":"block"}]}`)
	if code != 200 {
		t.Fatalf("valid dns = %d %v", code, resp)
	}
	p := resp["profile"].(map[string]any)
	if p["upstream"] != "dns.example" || p["rules"].([]any)[0].(map[string]any)["match"] != "ads.example" {
		t.Errorf("profile not normalised: %v", p)
	}
}

func TestEmptyListsEncodeAsArrays(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")
	for _, path := range []string{"/api/v1/subs", "/api/v1/servers", "/api/v1/speedtest/history",
		"/api/v1/system/metrics/history", "/api/v1/jobs/active"} {
		if code, body := e.raw(t, e.client, http.MethodGet, path, "", nil); code != 200 || strings.TrimSpace(body) != "[]" {
			t.Errorf("GET %s = %d %q, want []", path, code, strings.TrimSpace(body))
		}
	}
	if _, body := e.raw(t, e.client, http.MethodGet, "/api/v1/logs/core?engine=xray", "", nil); !strings.Contains(body, `"lines":[]`) {
		t.Errorf("empty log = %s, want lines: []", body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := newTestEnv(t)
	resp, err := http.Get(e.srv.URL + "/api/v1/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "connect-src 'self'", "object-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q is missing %q", csp, want)
		}
	}
	if strings.Contains(csp, "ws:") {
		t.Errorf("CSP still allows WebSockets to any host: %q", csp)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("API responses must not be cacheable")
	}
}
