package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
)

func mustParse(t *testing.T, raw string) *model.ServerProfile {
	t.Helper()
	p, err := subs.ParseLink(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return p
}

const xhttpLink = "vless://11111111-2222-4333-8444-555555555555@cdn.example.com:2053?" +
	"mode=auto&alpn=h2&host=residential.example.net&encryption=none&" +
	"sni=residential.example.net&security=tls&insecure=0&type=xhttp&fp=chrome&" +
	"allowInsecure=0&path=%2Fv2%2Fclient%2Fsync-config#NL"

func TestEngineForXHTTP(t *testing.T) {
	xhttp := mustParse(t, xhttpLink)
	if got := EngineFor(xhttp); got != model.EngineXray {
		t.Errorf("xhttp EngineFor = %q, want xray", got)
	}
	ws := mustParse(t, "vless://11111111-2222-4333-8444-555555555555@h.example.com:443?type=ws&security=tls&path=/x#WS")
	if got := EngineFor(ws); got != model.EngineSingbox {
		t.Errorf("ws EngineFor = %q, want sing-box", got)
	}
	// user override wins where the other renderer can express the server
	ws.Engine = model.EngineXray
	if got := EngineFor(ws); got != model.EngineXray {
		t.Errorf("override EngineFor = %q, want xray", got)
	}
	// …and is ignored where it cannot: sing-box has no xhttp.
	xhttp.Engine = model.EngineSingbox
	if got := EngineFor(xhttp); got != model.EngineXray {
		t.Errorf("xhttp with sing-box override EngineFor = %q, want xray", got)
	}
}

func TestRenderSingboxWithXrayBridge(t *testing.T) {
	xhttp := mustParse(t, xhttpLink)
	in := &RenderInput{
		Servers:     []*model.ServerProfile{xhttp},
		Selected:    xhttp.Tag(),
		ClashSecret: "testsecret",
	}
	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}

	// The xhttp server must appear as a socks bridge, not a native vless outbound.
	outs := cfg["outbounds"].([]any)
	var srv map[string]any
	for _, o := range outs {
		m := o.(map[string]any)
		if m["tag"] == xhttp.Tag() {
			srv = m
		}
	}
	if srv == nil {
		t.Fatal("server outbound not found")
	}
	if srv["type"] != "socks" {
		t.Errorf("xhttp server type = %v, want socks bridge", srv["type"])
	}
	if int(srv["server_port"].(float64)) != xrayBridgeBasePort {
		t.Errorf("bridge port = %v, want %d", srv["server_port"], xrayBridgeBasePort)
	}

	// Selector default must be the server, and PROXY/auto/direct present.
	var selector map[string]any
	for _, o := range outs {
		m := o.(map[string]any)
		if m["tag"] == SelectorTag {
			selector = m
		}
	}
	if selector["default"] != xhttp.Tag() {
		t.Errorf("selector default = %v", selector["default"])
	}

	// Server host must be excluded from the tunnel (direct) in route rules.
	route := cfg["route"].(map[string]any)
	if !hasDirectDomain(route["rules"].([]any), "cdn.example.com") {
		t.Error("server host not routed direct")
	}
}

func TestRenderXrayPairing(t *testing.T) {
	xhttp := mustParse(t, xhttpLink)
	in := &RenderInput{Servers: []*model.ServerProfile{xhttp}, Selected: xhttp.Tag()}

	if !NeedXray(in) {
		t.Fatal("NeedXray = false, want true")
	}
	raw, err := RenderXray(in)
	if err != nil {
		t.Fatalf("RenderXray: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("xray output invalid JSON: %v", err)
	}

	// Exactly one inbound on the bridge port, routed to the matching outbound.
	inbounds := cfg["inbounds"].([]any)
	if len(inbounds) != 1 {
		t.Fatalf("inbounds = %d, want 1", len(inbounds))
	}
	inb := inbounds[0].(map[string]any)
	if int(inb["port"].(float64)) != xrayBridgeBasePort {
		t.Errorf("xray inbound port = %v, want %d", inb["port"], xrayBridgeBasePort)
	}

	out := cfg["outbounds"].([]any)[0].(map[string]any)
	if out["protocol"] != "vless" {
		t.Errorf("outbound protocol = %v", out["protocol"])
	}
	stream := out["streamSettings"].(map[string]any)
	if stream["network"] != "xhttp" {
		t.Errorf("network = %v, want xhttp", stream["network"])
	}
	xh := stream["xhttpSettings"].(map[string]any)
	if xh["path"] != "/v2/client/sync-config" || xh["host"] != "residential.example.net" {
		t.Errorf("xhttpSettings = %v", xh)
	}
	tls := stream["tlsSettings"].(map[string]any)
	if tls["serverName"] != "residential.example.net" || tls["fingerprint"] != "chrome" {
		t.Errorf("tlsSettings = %v", tls)
	}

	// Routing must pair the inbound and outbound tags.
	rule := cfg["routing"].(map[string]any)["rules"].([]any)[0].(map[string]any)
	if rule["inboundTag"].([]any)[0] != "in-"+xhttp.ID || rule["outboundTag"] != "out-"+xhttp.ID {
		t.Errorf("routing rule mismatch: %v", rule)
	}
}

func TestRenderPinnedCertForcesInsecure(t *testing.T) {
	// A domain-fronted xhttp server carries a `pcs=` pin and a decoy SNI the
	// certificate never covers. Xray 24.12.31 can't do reliable pin-only
	// verification against the load-balanced decoy edge (see render_xray.go),
	// so rendering must skip hostname verification (allowInsecure) and must NOT
	// emit the mismatching pin, while keeping the decoy SNI for routing/SNI.
	const pinHex = "00112233445566778899AABBCCDDEEFF00112233445566778899AABBCCDDEEFF"
	link := "vless://66666666-7777-4888-9999-aaaaaaaaaaaa@edge.example.net:443?" +
		"mode=packet-up&encryption=none&security=tls&fp=chrome&insecure=0&allowInsecure=0&" +
		"type=xhttp&host=front.example.org&sni=decoy.example.com&" +
		"path=%2Fx&pcs=" + pinHex + "#Canada1"
	s := mustParse(t, link)

	in := &RenderInput{Servers: []*model.ServerProfile{s}, Selected: s.Tag()}
	raw, err := RenderXray(in)
	if err != nil {
		t.Fatalf("RenderXray: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	tls := cfg["outbounds"].([]any)[0].(map[string]any)["streamSettings"].(map[string]any)["tlsSettings"].(map[string]any)
	if tls["allowInsecure"] != true {
		t.Errorf("allowInsecure = %v, want true (pin implies decoy SNI)", tls["allowInsecure"])
	}
	if _, emitted := tls["pinnedPeerCertificateChainSha256"]; emitted {
		t.Error("pin must not be emitted; it rejects the load-balanced decoy certs")
	}
	if tls["serverName"] != "decoy.example.com" {
		t.Errorf("serverName = %v, want decoy SNI preserved", tls["serverName"])
	}

	// sing-box path: a pinned server must likewise get insecure=true.
	sb := singboxTLS(s)
	if sb["insecure"] != true {
		t.Errorf("sing-box insecure = %v, want true", sb["insecure"])
	}
}

func TestRenderNativeServerNoXray(t *testing.T) {
	ws := mustParse(t, "vless://11111111-2222-4333-8444-555555555555@h.example.com:443?type=ws&security=tls&path=/x&host=h.example.com#WS")
	in := &RenderInput{Servers: []*model.ServerProfile{ws}, Selected: ws.Tag()}
	if NeedXray(in) {
		t.Error("native ws server should not need Xray")
	}
	raw, err := RenderXray(in)
	if err != nil || raw != nil {
		t.Errorf("RenderXray for native-only = (%v, %v), want (nil, nil)", raw, err)
	}

	sb, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	json.Unmarshal(sb, &cfg)
	for _, o := range cfg["outbounds"].([]any) {
		m := o.(map[string]any)
		if m["tag"] == ws.Tag() {
			if m["type"] != "vless" {
				t.Errorf("native ws type = %v, want vless", m["type"])
			}
			tp := m["transport"].(map[string]any)
			if tp["type"] != "ws" {
				t.Errorf("transport = %v", tp)
			}
		}
	}
}

func TestRenderMultipleMixedEngines(t *testing.T) {
	xhttp := mustParse(t, xhttpLink)
	ws := mustParse(t, "vless://11111111-2222-4333-8444-555555555555@ws.example.com:443?type=ws&security=tls&path=/x#WS")
	xhttp2 := mustParse(t, "vless://66666666-7777-4888-9999-aaaaaaaaaaaa@cdn2.example.com:2053?type=xhttp&mode=auto&security=tls&sni=a.example.com&path=/p#X2")
	in := &RenderInput{
		Servers:  []*model.ServerProfile{xhttp, ws, xhttp2},
		Selected: AutoTag,
	}
	xr := XrayServers(in)
	if len(xr) != 2 {
		t.Fatalf("XrayServers = %d, want 2", len(xr))
	}
	// Bridge ports must be distinct and deterministic.
	raw, _ := RenderXray(in)
	var cfg map[string]any
	json.Unmarshal(raw, &cfg)
	ports := map[int]bool{}
	for _, ib := range cfg["inbounds"].([]any) {
		ports[int(ib.(map[string]any)["port"].(float64))] = true
	}
	if len(ports) != 2 || !ports[xrayBridgeBasePort] || !ports[xrayBridgeBasePort+1] {
		t.Errorf("bridge ports = %v", ports)
	}
}

func TestRenderDNSDefaults(t *testing.T) {
	in := &RenderInput{DNS: DefaultDNSProfile()}
	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	json.Unmarshal(raw, &cfg)
	dns := cfg["dns"].(map[string]any)
	if dns["strategy"] != "ipv4_only" {
		t.Errorf("strategy = %v, want ipv4_only", dns["strategy"])
	}
	servers := dns["servers"].([]any)
	var remote map[string]any
	for _, s := range servers {
		m := s.(map[string]any)
		if m["tag"] == "remote" {
			remote = m
		}
	}
	if remote["type"] != "tls" || remote["detour"] != SelectorTag {
		t.Errorf("remote DNS = %v, want DoT through PROXY", remote)
	}
}

func hasDirectDomain(rules []any, host string) bool {
	for _, r := range rules {
		m := r.(map[string]any)
		if m["outbound"] != DirectTag {
			continue
		}
		domains, ok := m["domain"].([]any)
		if !ok {
			continue
		}
		for _, d := range domains {
			if d == host {
				return true
			}
		}
	}
	return false
}

func TestRenderSingboxSOCKS(t *testing.T) {
	s := mustParse(t, "socks5://bob:secret@gate.example.com:10001#S")
	s.Engine = model.EngineXray // an override must not bridge plain SOCKS via Xray
	if got := EngineFor(s); got != model.EngineSingbox {
		t.Fatalf("EngineFor = %q, want sing-box", got)
	}
	o, err := singboxOutbound(s)
	if err != nil {
		t.Fatalf("singboxOutbound: %v", err)
	}
	if o["type"] != "socks" || o["version"] != "5" || o["server"] != "gate.example.com" ||
		o["username"] != "bob" || o["password"] != "secret" {
		t.Errorf("socks outbound = %v", o)
	}
	if _, ok := o["tls"]; ok {
		t.Error("socks outbound must not carry tls")
	}
}

func TestRenderSingboxChain(t *testing.T) {
	entry := mustParse(t, xhttpLink) // Xray-engine entry (socks bridge)
	exit := mustParse(t, "socks5://bob:secret@gate.example.com:10001#Exit")
	in := &RenderInput{
		Servers:  []*model.ServerProfile{entry, exit},
		Selected: ChainTag,
		Chain:    &Chain{EntryID: entry.ID, ExitID: exit.ID},
	}
	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	var chain, selector map[string]any
	for _, o := range cfg["outbounds"].([]any) {
		m := o.(map[string]any)
		switch m["tag"] {
		case ChainTag:
			chain = m
		case SelectorTag:
			selector = m
		}
	}
	if chain == nil {
		t.Fatal("no chain outbound rendered")
	}
	if chain["type"] != "socks" || chain["server"] != "gate.example.com" || chain["detour"] != entry.Tag() {
		t.Errorf("chain outbound = %v", chain)
	}
	if selector["default"] != ChainTag {
		t.Errorf("selector default = %v, want chain", selector["default"])
	}
	found := false
	for _, m := range selector["outbounds"].([]any) {
		found = found || m == ChainTag
	}
	if !found {
		t.Error("chain is not a selector member")
	}

	// Unrenderable chains (exit missing, or an Xray-only exit) must not leave
	// the selector pointing at a nonexistent outbound.
	for name, c := range map[string]*Chain{
		"missing exit": {EntryID: entry.ID, ExitID: "nope"},
		"xray exit":    {EntryID: exit.ID, ExitID: entry.ID},
	} {
		in.Chain = c
		if got := in.EffectiveSelected(); got != DirectTag {
			t.Errorf("%s: selected = %q, want direct", name, got)
		}
		raw, _ := RenderSingbox(in)
		if strings.Contains(string(raw), `"tag": "chain"`) {
			t.Errorf("%s: chain outbound rendered", name)
		}
	}
}

func TestRenderChainUsesDoH(t *testing.T) {
	entry := mustParse(t, xhttpLink)
	exit := mustParse(t, "socks5://bob:secret@gate.example.com:10001#Exit")
	in := &RenderInput{Servers: []*model.ServerProfile{entry, exit}, Selected: entry.Tag()}
	remoteType := func() any {
		raw, err := RenderSingbox(in)
		if err != nil {
			t.Fatalf("RenderSingbox: %v", err)
		}
		var cfg map[string]any
		_ = json.Unmarshal(raw, &cfg)
		for _, s := range cfg["dns"].(map[string]any)["servers"].([]any) {
			if m := s.(map[string]any); m["tag"] == "remote" {
				return m["type"]
			}
		}
		return nil
	}
	if got := remoteType(); got != "tls" {
		t.Errorf("no chain: remote DNS type = %v, want tls", got)
	}
	in.Chain = &Chain{EntryID: entry.ID, ExitID: exit.ID}
	if got := remoteType(); got != "https" {
		t.Errorf("with chain: remote DNS type = %v, want https (exit proxies refuse 853)", got)
	}
}
