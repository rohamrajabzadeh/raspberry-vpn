package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sampleProfile(id, name string) *model.ServerProfile {
	return &model.ServerProfile{
		ID: id, Name: name, Protocol: model.ProtocolVLESS,
		Server: name + ".example.com", Port: 443, UUID: "uuid-" + id,
	}
}

func TestMigrateIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()
	// Re-open: migrations already applied, must be a no-op.
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	var v int
	s2.db.QueryRow("PRAGMA user_version").Scan(&v)
	if v != 2 {
		t.Errorf("user_version = %d, want 2", v)
	}
}

func TestServerUpsertPreservesEnableAndHealth(t *testing.T) {
	s := openTest(t)
	srv := &Server{Profile: sampleProfile("a1", "Node A"), Enabled: true}
	if err := s.UpsertServer(srv); err != nil {
		t.Fatal(err)
	}

	// Record health + disable.
	tcp := 42
	if err := s.UpdateServerHealth("a1", ServerHealth{TCPms: &tcp, TestedAt: 1000, SuccessRate: 0.9}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetServerEnabled("a1", false); err != nil {
		t.Fatal(err)
	}

	// Re-upsert (simulating a subscription refresh) with the same ID.
	srv2 := &Server{Profile: sampleProfile("a1", "Node A renamed upstream"), Enabled: true}
	if err := s.UpsertServer(srv2); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetServer("a1")
	if err != nil || got == nil {
		t.Fatalf("get: %v", err)
	}
	if got.Enabled {
		t.Error("re-upsert must not re-enable a user-disabled server")
	}
	if got.TCPms == nil || *got.TCPms != 42 {
		t.Errorf("health lost on re-upsert: %+v", got.TCPms)
	}
	if got.Profile.Name != "Node A renamed upstream" {
		t.Errorf("name not updated: %q", got.Profile.Name)
	}
}

func TestEnabledServersFilter(t *testing.T) {
	s := openTest(t)
	s.UpsertServer(&Server{Profile: sampleProfile("e1", "on"), Enabled: true})
	s.UpsertServer(&Server{Profile: sampleProfile("e2", "off"), Enabled: true})
	s.SetServerEnabled("e2", false)

	enabled, err := s.EnabledServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(enabled) != 1 || enabled[0].Profile.ID != "e1" {
		t.Errorf("enabled = %d servers, want 1 (e1)", len(enabled))
	}
}

func TestStaleRefreshCycle(t *testing.T) {
	s := openTest(t)
	sub := &Subscription{ID: "sub1", Name: "Sub", URL: "https://x"}
	if err := s.CreateSubscription(sub); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s1", "s2", "s3"} {
		p := sampleProfile(id, id)
		p.SubscriptionID = "sub1"
		s.UpsertServer(&Server{Profile: p, Enabled: true})
	}

	// The user turned s2 off, forced an engine on s1 and renamed it. None of
	// that may be reset by a refresh.
	s.SetServerEnabled("s2", false)
	s.SetServerEngine("s1", "xray")
	s.RenameServer("s1", "My name")

	// Refresh: upstream now lists s1, s2 and a new s4; s3 is gone.
	fresh := []*model.ServerProfile{sampleProfile("s1", "s1"), sampleProfile("s2", "s2"), sampleProfile("s4", "s4")}
	removed, err := s.ReplaceSubscriptionServers("sub1", fresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (s3)", removed)
	}
	all, _ := s.ListServers()
	if len(all) != 3 {
		t.Errorf("after refresh want 3 servers, got %d", len(all))
	}
	if g, _ := s.GetServer("s3"); g != nil {
		t.Error("s3 should have been pruned")
	}
	if g, _ := s.GetServer("s2"); g == nil || g.Enabled {
		t.Error("s2 must stay disabled across a refresh")
	}
	if g, _ := s.GetServer("s1"); g == nil || g.Profile.Engine != "xray" || g.Profile.Name != "My name" {
		t.Errorf("s1 overrides lost across refresh: %+v", g.Profile)
	}
	if g, _ := s.GetServer("s4"); g == nil || !g.Enabled || g.Profile.SubscriptionID != "sub1" {
		t.Error("new server s4 should be added enabled under the subscription")
	}

	// A server in keep survives even though upstream dropped it.
	removed, err = s.ReplaceSubscriptionServers("sub1", []*model.ServerProfile{sampleProfile("s1", "s1")}, []string{"s4"})
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (s2; s4 kept)", removed)
	}
	if g, _ := s.GetServer("s4"); g == nil {
		t.Error("kept server s4 was deleted")
	}

	counts, _ := s.SubscriptionServerCounts()
	if counts["sub1"] != 2 {
		t.Errorf("server count = %d, want 2", counts["sub1"])
	}
}

func TestUpdateUnknownServer(t *testing.T) {
	s := openTest(t)
	for name, err := range map[string]error{
		"enable": s.SetServerEnabled("nope", true),
		"rename": s.RenameServer("nope", "x"),
		"engine": s.SetServerEngine("nope", "xray"),
		"delete": s.DeleteServer("nope"),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s on a missing id = %v, want ErrNotFound", name, err)
		}
	}
}

func TestSettingsJSON(t *testing.T) {
	s := openTest(t)
	type cfg struct {
		SSID string `json:"ssid"`
		Band int    `json:"band"`
	}
	if err := s.SetJSON("wifi", cfg{SSID: "Resberry", Band: 5}); err != nil {
		t.Fatal(err)
	}
	var got cfg
	ok, err := s.GetJSON("wifi", &got)
	if err != nil || !ok || got.SSID != "Resberry" || got.Band != 5 {
		t.Errorf("GetJSON = (%+v, %v, %v)", got, ok, err)
	}

	v, err := s.GetSettingOr("missing", "def")
	if err != nil || v != "def" {
		t.Errorf("GetSettingOr default = (%q, %v)", v, err)
	}
}

func TestEventsAndMetrics(t *testing.T) {
	s := openTest(t)
	s.LogEvent("admin", "server.select", true, map[string]any{"tag": "srv-x"})
	s.LogEvent("system", "core.restart", false, nil)
	events, err := s.ListEvents(10, 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %d (%v)", len(events), err)
	}
	if events[0].Kind != "core.restart" { // newest first
		t.Errorf("order wrong: %s", events[0].Kind)
	}

	s.InsertMetric(&Metric{TS: 60, CPU: 12.5, Mem: 40})
	s.InsertMetric(&Metric{TS: 60, CPU: 15}) // same ts → upsert
	s.InsertMetric(&Metric{TS: 120, CPU: 20})
	ms, err := s.MetricsSince(0)
	if err != nil || len(ms) != 2 {
		t.Fatalf("metrics = %d (%v)", len(ms), err)
	}
	if ms[0].CPU != 15 {
		t.Errorf("upsert failed, cpu = %v want 15", ms[0].CPU)
	}
}

func TestSpeedTests(t *testing.T) {
	s := openTest(t)
	s.InsertSpeedTest(&SpeedTest{Mode: "direct", DownMbps: 95.2, UpMbps: 20.1, LatencyMs: 12})
	s.InsertSpeedTest(&SpeedTest{Mode: "tunnel", ServerID: "srv-x", DownMbps: 60})
	list, err := s.ListSpeedTests(10)
	if err != nil || len(list) != 2 {
		t.Fatalf("speedtests = %d (%v)", len(list), err)
	}
}
