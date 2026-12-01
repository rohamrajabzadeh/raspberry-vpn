//go:build integration

package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
)

// These tests validate that rendered configs are accepted by the real
// engine binaries — the check that actually catches schema drift. They require sing-box + xray in $RESBERRY_TOOLS (run `make tools`).
//
//	go test -tags=integration ./internal/core/ -run Integration -v

func toolsDir(t *testing.T) string {
	dir := os.Getenv("RESBERRY_TOOLS")
	if dir == "" {
		t.Skip("set RESBERRY_TOOLS to a dir containing sing-box + xray")
	}
	return dir
}

func writeCfg(t *testing.T, cfg []byte, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIntegrationSingboxCheck(t *testing.T) {
	dir := toolsDir(t)
	sb := mustParseI(t, "vless://11112222-3333-4444-5555-666677778888@ws.example.com:443?type=ws&security=tls&path=/vpn&host=ws.example.com&sni=ws.example.com#WS")
	tr := mustParseI(t, "trojan://mypassword@trojan.example.net:443?sni=trojan.example.net#TR")
	xh := mustParseI(t, xhttpLink)

	in := &RenderInput{
		Servers:     []*model.ServerProfile{xh, sb, tr},
		Selected:    AutoTag,
		DNS:         DefaultDNSProfile(),
		ClashSecret: "s",
	}
	cfg, err := RenderSingbox(in)
	if err != nil {
		t.Fatal(err)
	}
	path := writeCfg(t, cfg, "sing-box.json")

	out, err := exec.CommandContext(context.Background(),
		filepath.Join(dir, "sing-box"), "check", "-c", path).CombinedOutput()
	if err != nil {
		t.Fatalf("sing-box rejected rendered config: %v\n%s", err, out)
	}
}

func TestIntegrationXrayCheck(t *testing.T) {
	dir := toolsDir(t)
	xh := mustParseI(t, xhttpLink)
	in := &RenderInput{Servers: []*model.ServerProfile{xh}, Selected: xh.Tag()}

	cfg, err := RenderXray(in)
	if err != nil {
		t.Fatal(err)
	}
	path := writeCfg(t, cfg, "xray.json")

	out, err := exec.CommandContext(context.Background(),
		filepath.Join(dir, "xray"), "run", "-test", "-c", path).CombinedOutput()
	if err != nil {
		t.Fatalf("xray rejected rendered config: %v\n%s", err, out)
	}
}

func mustParseI(t *testing.T, raw string) *model.ServerProfile {
	t.Helper()
	p, err := subs.ParseLink(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return p
}

// TestIntegrationSingboxStarts actually STARTS sing-box (not just `check`) and
// waits for its Clash API to answer. This catches start-time errors that
// `sing-box check` does not — e.g. the 1.12 "detour to an empty direct
// outbound makes no sense" DNS bug. The tun + dns-in inbounds are stripped
// (they need root/TUN and the AP IP); the DNS engine — where the bug lived —
// is exercised unchanged.
func TestIntegrationSingboxStarts(t *testing.T) {
	dir := toolsDir(t)
	ws := mustParseI(t, "vless://11111111-2222-4333-8444-555555555555@ws.example.com:443?type=ws&security=tls&path=/x&host=ws.example.com#WS")
	in := &RenderInput{Servers: []*model.ServerProfile{ws}, Selected: DirectTag, DNS: DefaultDNSProfile(), ClashSecret: "teststart", CachePath: filepath.Join(t.TempDir(), "cache.db")}

	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	// Keep only the localhost test-in inbound (drop tun + dns-in).
	var kept []any
	for _, ib := range cfg["inbounds"].([]any) {
		if ib.(map[string]any)["tag"] == "test-in" {
			kept = append(kept, ib)
		}
	}
	cfg["inbounds"] = kept
	patched, _ := json.MarshalIndent(cfg, "", "  ")
	path := writeCfg(t, patched, "sing-box-start.json")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "sing-box"), "run", "-c", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }()

	// Poll the Clash API; if sing-box died on a start error it never answers.
	clash := NewClashClient(ClashAddress, "teststart")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(ctx, time.Second)
		v, err := clash.Version(pctx)
		pcancel()
		if err == nil && v != "" {
			return // started cleanly
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("sing-box did not become ready — a start-time config error (check the run output)")
}

func engineCheck(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s rejected the rendered config: %v\n%s", filepath.Base(args[0]), err, out)
	}
}

// TestIntegrationEveryProtocol renders one server of every protocol,
// transport and TLS flavour the parsers accept and has both engines validate
// the result, so a field either renderer gets wrong fails here rather than
// on the device.
func TestIntegrationEveryProtocol(t *testing.T) {
	dir := toolsDir(t)
	const uuid = "11111111-2222-4333-8444-555555555555"
	const pbk = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	reality := "security=reality&sni=decoy.example.com&pbk=" + pbk + "&sid=00ff"
	links := []string{
		"vless://" + uuid + "@a.example.com:443?type=tcp&flow=xtls-rprx-vision&" + reality + "#reality-vision-no-fp",
		"vless://" + uuid + "@b.example.com:443?type=grpc&serviceName=g&fp=firefox&" + reality + "#reality-grpc",
		"vless://" + uuid + "@c.example.com:443?type=xhttp&path=%2Fx&spx=%2Fs&" + reality + "#reality-xhttp",
		"vless://" + uuid + "@d.example.com:443?type=xhttp&mode=packet-up&security=tls&fp=chrome&alpn=h2#tls-xhttp",
		"vless://" + uuid + "@e.example.com:443?type=httpupgrade&path=%2Fu&host=e.example.com&security=tls#httpupgrade",
		"vless://" + uuid + "@f.example.com:80?type=ws&path=%2Fw#ws-plain",
		"trojan://pw@g.example.com:443?type=grpc&serviceName=g#trojan-grpc",
		"ss://YWVzLTI1Ni1nY206cHc@h.example.com:8388#ss",
		"ss://2022-blake3-aes-128-gcm:MDEyMzQ1Njc4OWFiY2RlZg%3D%3D@i.example.com:8388#ss2022",
		"hysteria2://pw@j.example.com:443?obfs=salamander&obfs-password=o&fp=chrome#hy2",
		"tuic://" + uuid + ":pw@k.example.com:443?congestion_control=bbr&udp_relay_mode=quic&alpn=h3&fp=chrome#tuic",
		"socks5://user:pw@l.example.com:1080#socks",
	}
	in := &RenderInput{Selected: AutoTag, DNS: DefaultDNSProfile(), ClashSecret: "s", MgmtLAN: "10.20.0.0/16"}
	for _, l := range links {
		in.Servers = append(in.Servers, mustParseI(t, l))
	}
	// Exercise the Xray renderer beyond xhttp via the engine override.
	for _, l := range []string{
		"vless://" + uuid + "@m.example.com:443?type=tcp&flow=xtls-rprx-vision&" + reality + "#x-reality-vision",
		"vless://" + uuid + "@n.example.com:443?type=httpupgrade&path=%2Fu&security=tls#x-httpupgrade",
		"vless://" + uuid + "@o.example.com:443?type=ws&path=%2Fw&host=o.example.com&security=tls#x-ws",
		"trojan://pw@p.example.com:443?type=grpc&serviceName=g#x-trojan-grpc",
		"trojan://pw@q.example.com:443#x-trojan-tcp",
	} {
		s := mustParseI(t, l)
		s.Engine = model.EngineXray
		in.Servers = append(in.Servers, s)
	}
	in.Chain = &Chain{EntryID: in.Servers[2].ID, ExitID: in.Servers[11].ID}

	sb, err := RenderSingbox(in)
	if err != nil {
		t.Fatal(err)
	}
	engineCheck(t, filepath.Join(dir, "sing-box"), "check", "-c", writeCfg(t, sb, "sing-box.json"))

	xr, err := RenderXray(in)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(XrayServers(in)); n != 7 {
		t.Fatalf("Xray servers = %d, want 7 (2 xhttp + 5 overridden)", n)
	}
	engineCheck(t, filepath.Join(dir, "xray"), "run", "-test", "-c", writeCfg(t, xr, "xray.json"))
}

// TestIntegrationStaleSelection: a selection naming a server that is no
// longer rendered used to produce a config sing-box refuses to load.
func TestIntegrationStaleSelection(t *testing.T) {
	dir := toolsDir(t)
	in := &RenderInput{
		Servers:  []*model.ServerProfile{mustParseI(t, "trojan://pw@a.example.com:443#A")},
		Selected: "srv-0123456789ab",
		DNS:      DefaultDNSProfile(),
	}
	sb, err := RenderSingbox(in)
	if err != nil {
		t.Fatal(err)
	}
	engineCheck(t, filepath.Join(dir, "sing-box"), "check", "-c", writeCfg(t, sb, "sing-box.json"))
}
