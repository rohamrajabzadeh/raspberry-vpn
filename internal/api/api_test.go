package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/config"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/netmgr"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/sysmon"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
)

// testEnv spins up the full API against MockController + MockDriver, exactly
// as `resberryd serve` does in mock mode (every endpoint must work against
// the mock).
type testEnv struct {
	srv    *httptest.Server
	client *http.Client
	store  *store.Store
	api    *Server
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	hash, _ := auth.HashPassword("admin")
	cfg := config.Default()
	cfg.AdminUser, cfg.AdminPassHash = "admin", hash
	cfg.SourcePath = filepath.Join(t.TempDir(), "config.yaml")
	drv := system.NewMockDriver()
	mon := sysmon.New(drv, st)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go mon.Run(ctx)

	api := New(cfg, st, core.NewMockController(), mon, drv, netmgr.New(drv, netmgr.Config{}))
	ts := httptest.NewServer(api.Router())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &testEnv{srv: ts, client: &http.Client{Jar: jar}, store: st, api: api}
}

// do performs an authenticated JSON request and returns the decoded body.
func (e *testEnv) do(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "ResberryVPN")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// doArray is like do but for endpoints returning a JSON array.
func (e *testEnv) doArray(t *testing.T, method, path string) (int, []any) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, nil)
	req.Header.Set("X-Requested-With", "ResberryVPN")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *testEnv) login(t *testing.T, user, pass string) int {
	code, _ := e.do(t, http.MethodPost, "/api/v1/auth/login",
		`{"username":"`+user+`","password":"`+pass+`"}`)
	return code
}

func TestAuthAndProtectedAccess(t *testing.T) {
	e := newTestEnv(t)

	// Unauthenticated → 401.
	if code, _ := e.do(t, http.MethodGet, "/api/v1/system/summary", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauth summary = %d, want 401", code)
	}
	// Wrong password → 401.
	if code := e.login(t, "admin", "nope"); code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", code)
	}
	// Correct → 200, cookie set.
	if code := e.login(t, "admin", "admin"); code != http.StatusOK {
		t.Fatalf("good login = %d, want 200", code)
	}
	if code, body := e.do(t, http.MethodGet, "/api/v1/auth/me", ""); code != 200 || body["username"] != "admin" {
		t.Fatalf("me = %d %v", code, body)
	}
	// CSRF: mutating without the header → 403.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v1/connection/stop", nil)
	resp, _ := e.client.Do(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no-CSRF-header = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestServerLifecycleAndDualEngine(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")

	xhttp := `vless://11111111-2222-4333-8444-555555555555@cdn.example.com:2053?type=xhttp&mode=auto&security=tls&sni=front.example.net&host=front.example.net&path=%2Fv2%2Fclient%2Fsync-config&fp=chrome#NL`
	code, body := e.do(t, http.MethodPost, "/api/v1/servers", `{"link":"`+xhttp+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("add server = %d %v", code, body)
	}
	if body["resolved_engine"] != "xray" {
		t.Errorf("xhttp resolved_engine = %v, want xray", body["resolved_engine"])
	}
	serverID := body["profile"].(map[string]any)["id"].(string)

	// Bad link → 400.
	if code, _ := e.do(t, http.MethodPost, "/api/v1/servers", `{"link":"nope://x"}`); code != http.StatusBadRequest {
		t.Errorf("bad link = %d, want 400", code)
	}

	// List → one server.
	code, list := e.doArray(t, http.MethodGet, "/api/v1/servers")
	if code != 200 || len(list) != 1 {
		t.Fatalf("list = %d, %d servers", code, len(list))
	}

	// Select it → connected.
	code, sel := e.do(t, http.MethodPost, "/api/v1/connection/select", `{"target":"`+serverID+`"}`)
	if code != 200 {
		t.Fatalf("select = %d %v", code, sel)
	}
	status := sel["status"].(map[string]any)
	if status["state"] != "connected" || status["xray_active"] != true {
		t.Errorf("after select: state=%v xray_active=%v", status["state"], status["xray_active"])
	}

	// Direct → state direct.
	_, sel = e.do(t, http.MethodPost, "/api/v1/connection/select", `{"target":"direct"}`)
	if sel["status"].(map[string]any)["state"] != "direct" {
		t.Errorf("direct select state = %v", sel["status"])
	}
}

func TestWiFiValidation(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")

	// 5GHz channel on a 2.4 band → 400.
	if code, _ := e.do(t, http.MethodPut, "/api/v1/wifi",
		`{"ssid":"x","passphrase":"strongpass1","band":"2.4","channel":149,"country":"DE"}`); code != http.StatusBadRequest {
		t.Errorf("invalid channel = %d, want 400", code)
	}
	// Valid 5GHz config → 200.
	if code, _ := e.do(t, http.MethodPut, "/api/v1/wifi",
		`{"interface":"wlan0","ssid":"Resberry5G","passphrase":"strongpass1","band":"5","channel":149,"country":"de","max_clients":16}`); code != 200 {
		t.Errorf("valid wifi = %d, want 200", code)
	}
	// Clients list works (mock has 2).
	if code, rows := e.doArray(t, http.MethodGet, "/api/v1/wifi/clients"); code != 200 || len(rows) != 2 {
		t.Errorf("clients = %d, %d rows", code, len(rows))
	}
}

func TestWSMetricsStream(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")

	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/ws/metrics"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: e.client})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer c.CloseNow()

	var frame map[string]any
	if err := wsjson.Read(ctx, c, &frame); err != nil {
		t.Fatalf("ws read: %v", err)
	}
	if frame["channel"] != "metrics" {
		t.Errorf("frame channel = %v, want metrics", frame["channel"])
	}
	if _, ok := frame["data"].(map[string]any)["state"]; !ok {
		t.Errorf("frame data missing state: %v", frame["data"])
	}
}

func TestSettingsRoundtrip(t *testing.T) {
	e := newTestEnv(t)
	e.login(t, "admin", "admin")

	if code, s := e.do(t, http.MethodGet, "/api/v1/settings", ""); code != 200 || s["kill_switch"] != "on" {
		t.Fatalf("default settings = %d %v", code, s)
	}
	if code, s := e.do(t, http.MethodPut, "/api/v1/settings", `{"kill_switch":"off","tun_mtu":"1420"}`); code != 200 || s["kill_switch"] != "off" {
		t.Fatalf("put settings = %d %v", code, s)
	}
	// Unknown key → 400.
	if code, _ := e.do(t, http.MethodPut, "/api/v1/settings", `{"bogus":"1"}`); code != http.StatusBadRequest {
		t.Errorf("unknown setting = %d, want 400", code)
	}
}
