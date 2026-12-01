package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

const (
	testUUID = "11111111-2222-4333-8444-555555555555"
	// base64url of 32 zero bytes, standing in for a Reality public key.
	testPBK = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	realityXHTTPLink = "vless://" + testUUID + "@edge.example.net:443?type=xhttp&mode=auto&path=%2Fx&" +
		"security=reality&sni=decoy.example.com&pbk=" + testPBK + "&sid=00ff&spx=%2Fcrawl#RX"
	realityVisionLink = "vless://" + testUUID + "@edge.example.net:443?type=tcp&flow=xtls-rprx-vision&" +
		"security=reality&sni=decoy.example.com&pbk=" + testPBK + "&sid=00ff#RV"
)

// outboundByTag renders and returns one outbound of the sing-box config.
func outboundByTag(t *testing.T, in *RenderInput, tag string) map[string]any {
	t.Helper()
	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	for _, o := range cfg["outbounds"].([]any) {
		if m := o.(map[string]any); m["tag"] == tag {
			return m
		}
	}
	t.Fatalf("no outbound tagged %q", tag)
	return nil
}

func xrayStreamOf(t *testing.T, s *model.ServerProfile) map[string]any {
	t.Helper()
	raw, err := RenderXray(&RenderInput{Servers: []*model.ServerProfile{s}})
	if err != nil {
		t.Fatalf("RenderXray: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	return cfg["outbounds"].([]any)[0].(map[string]any)["streamSettings"].(map[string]any)
}

func TestTCPCheckLargePort(t *testing.T) {
	// The hand-rolled itoa indexed past its 6-byte buffer for 7+ digits.
	res := TCPCheck(context.Background(), &model.ServerProfile{Server: "127.0.0.1", Port: 12345678}, 1, 200*time.Millisecond)
	if res.OK || res.Err == "" {
		t.Errorf("TCPCheck on an impossible port = %+v, want a dial error", res)
	}
}

func TestRenderRejectsOutOfRangePort(t *testing.T) {
	for _, port := range []int{0, -5, 65536, 10000000} {
		native := mustParse(t, "trojan://pw@h.example.com:443#T")
		native.Port = port
		if _, err := RenderSingbox(&RenderInput{Servers: []*model.ServerProfile{native}}); err == nil {
			t.Errorf("RenderSingbox accepted port %d", port)
		}
		bridged := mustParse(t, xhttpLink)
		bridged.Port = port
		if _, err := RenderXray(&RenderInput{Servers: []*model.ServerProfile{bridged}}); err == nil {
			t.Errorf("RenderXray accepted port %d", port)
		}
	}
}

func TestRenderXrayReality(t *testing.T) {
	s := mustParse(t, realityXHTTPLink)
	stream := xrayStreamOf(t, s)
	if stream["security"] != "reality" {
		t.Fatalf("security = %v, want reality (plain TLS would hand the UUID to the decoy site)", stream["security"])
	}
	if _, ok := stream["tlsSettings"]; ok {
		t.Error("tlsSettings emitted alongside reality")
	}
	want := map[string]any{
		"serverName":  "decoy.example.com",
		"fingerprint": "chrome", // defaulted: the link has no fp=
		"publicKey":   testPBK,
		"shortId":     "00ff",
		"spiderX":     "/crawl",
	}
	got := stream["realitySettings"].(map[string]any)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("realitySettings[%s] = %v, want %v", k, got[k], v)
		}
	}

	s = mustParse(t, strings.Replace(realityXHTTPLink, "&spx=%2Fcrawl", "&fp=firefox", 1))
	got = xrayStreamOf(t, s)["realitySettings"].(map[string]any)
	if got["fingerprint"] != "firefox" {
		t.Errorf("fingerprint = %v, want the link's", got["fingerprint"])
	}
	if _, ok := got["spiderX"]; ok {
		t.Error("empty spiderX emitted")
	}
}

func TestRenderSingboxUTLS(t *testing.T) {
	utlsOf := func(raw string) any {
		s := mustParse(t, raw)
		o := outboundByTag(t, &RenderInput{Servers: []*model.ServerProfile{s}}, s.Tag())
		return o["tls"].(map[string]any)["utls"]
	}
	// Reality without fp=: sing-box refuses the outbound unless utls is on.
	utls, _ := utlsOf(realityVisionLink).(map[string]any)
	if utls["enabled"] != true || utls["fingerprint"] != "chrome" {
		t.Errorf("reality utls = %v, want chrome by default", utls)
	}
	utls, _ = utlsOf(realityVisionLink[:len(realityVisionLink)-3] + "&fp=safari#RV").(map[string]any)
	if utls["fingerprint"] != "safari" {
		t.Errorf("reality utls = %v, want the link's fingerprint", utls)
	}
	if got := utlsOf("trojan://pw@h.example.com:443#T"); got != nil {
		t.Errorf("plain TLS without fp got utls %v", got)
	}
	// QUIC protocols never take utls, whatever the link says.
	for _, raw := range []string{
		"hysteria2://pw@h.example.com:443?fp=chrome#H",
		"tuic://" + testUUID + ":pw@h.example.com:443?fp=chrome#U",
	} {
		if got := utlsOf(raw); got != nil {
			t.Errorf("%s: utls = %v, want none", raw, got)
		}
	}
}

func TestRenderSingboxTUICUDPRelayMode(t *testing.T) {
	s := mustParse(t, "tuic://"+testUUID+":pw@h.example.com:443?udp_relay_mode=quic&congestion_control=bbr#U")
	o := outboundByTag(t, &RenderInput{Servers: []*model.ServerProfile{s}}, s.Tag())
	if o["udp_relay_mode"] != "quic" || o["congestion_control"] != "bbr" {
		t.Errorf("tuic outbound = %v", o)
	}
	s = mustParse(t, "tuic://"+testUUID+":pw@h.example.com:443#U")
	o = outboundByTag(t, &RenderInput{Servers: []*model.ServerProfile{s}}, s.Tag())
	if _, ok := o["udp_relay_mode"]; ok {
		t.Error("udp_relay_mode emitted when the link has none")
	}
}

func TestEngineForIgnoresInexpressibleOverride(t *testing.T) {
	links := map[string]struct {
		raw      string
		override model.Engine
		want     model.Engine
	}{
		"xhttp forced to sing-box":       {xhttpLink, model.EngineSingbox, model.EngineXray},
		"shadowsocks forced to xray":     {"ss://YWVzLTI1Ni1nY206cHc@h.example.com:8388#S", model.EngineXray, model.EngineSingbox},
		"hysteria2 forced to xray":       {"hysteria2://pw@h.example.com:443#H", model.EngineXray, model.EngineSingbox},
		"tuic forced to xray":            {"tuic://" + testUUID + ":pw@h.example.com:443#U", model.EngineXray, model.EngineSingbox},
		"socks forced to xray":           {"socks5://h.example.com:1080#K", model.EngineXray, model.EngineSingbox},
		"ws vless forced to xray":        {"vless://" + testUUID + "@h.example.com:443?type=ws&security=tls#W", model.EngineXray, model.EngineXray},
		"httpupgrade forced to xray":     {"vless://" + testUUID + "@h.example.com:443?type=httpupgrade&security=tls#W", model.EngineXray, model.EngineXray},
		"trojan forced to xray":          {"trojan://pw@h.example.com:443#T", model.EngineXray, model.EngineXray},
		"ws vless forced to sing-box":    {"vless://" + testUUID + "@h.example.com:443?type=ws&security=tls#W", model.EngineSingbox, model.EngineSingbox},
		"ws vless, unknown engine value": {"vless://" + testUUID + "@h.example.com:443?type=ws&security=tls#W", model.Engine("v2ray"), model.EngineSingbox},
	}
	for name, tc := range links {
		s := mustParse(t, tc.raw)
		s.Engine = tc.override
		if got := EngineFor(s); got != tc.want {
			t.Errorf("%s: EngineFor = %q, want %q", name, got, tc.want)
		}
		// Whatever the answer, both renderers must agree and succeed.
		in := &RenderInput{Servers: []*model.ServerProfile{s}}
		if _, err := RenderSingbox(in); err != nil {
			t.Errorf("%s: RenderSingbox: %v", name, err)
		}
		if _, err := RenderXray(in); err != nil {
			t.Errorf("%s: RenderXray: %v", name, err)
		}
	}
}

func TestRenderXrayHTTPUpgradeAndUnsupported(t *testing.T) {
	s := mustParse(t, "vless://"+testUUID+"@h.example.com:443?type=httpupgrade&path=%2Fup&host=front.example.org&security=tls#HU")
	s.Engine = model.EngineXray
	stream := xrayStreamOf(t, s)
	hu, _ := stream["httpupgradeSettings"].(map[string]any)
	if stream["network"] != "httpupgrade" || hu["path"] != "/up" || hu["host"] != "front.example.org" {
		t.Errorf("stream = %v", stream)
	}

	// An empty transport type means TCP; Xray rejects an empty network.
	tcp := mustParse(t, "trojan://pw@h.example.com:443#T")
	tcp.Engine, tcp.Transport.Type = model.EngineXray, ""
	if got := xrayStreamOf(t, tcp)["network"]; got != "tcp" {
		t.Errorf("network = %v, want tcp", got)
	}

	// EngineFor never routes these to Xray; if one arrives anyway the
	// renderer must say so instead of emitting an outbound with no settings.
	for _, raw := range []string{
		"ss://YWVzLTI1Ni1nY206cHc@h.example.com:8388#S",
		"hysteria2://pw@h.example.com:443#H",
		"tuic://" + testUUID + ":pw@h.example.com:443#U",
		"socks5://h.example.com:1080#K",
	} {
		if _, err := xrayOutbound(mustParse(t, raw), "out"); err == nil {
			t.Errorf("xrayOutbound(%s) rendered an unsupported protocol", raw)
		}
	}
	odd := mustParse(t, xhttpLink)
	odd.Transport.Type = "quic"
	odd.Engine = model.EngineXray
	if _, err := RenderXray(&RenderInput{Servers: []*model.ServerProfile{odd}}); err == nil {
		t.Error("RenderXray rendered an unsupported transport")
	}
	unknown := &model.ServerProfile{ID: "x", Name: "x", Protocol: "wireguard", Server: "h.example.com", Port: 443}
	if _, err := RenderSingbox(&RenderInput{Servers: []*model.ServerProfile{unknown}}); err == nil {
		t.Error("RenderSingbox rendered an unknown protocol")
	}
}

func TestEffectiveSelected(t *testing.T) {
	a := mustParse(t, "trojan://pw@a.example.com:443#A")
	x := mustParse(t, xhttpLink)
	exit := mustParse(t, "socks5://h.example.com:1080#Exit")
	servers := []*model.ServerProfile{a, x, exit}
	chain := &Chain{EntryID: a.ID, ExitID: exit.ID}

	for name, tc := range map[string]struct {
		in   RenderInput
		want string
	}{
		"empty":                {RenderInput{Servers: servers}, DirectTag},
		"direct":               {RenderInput{Servers: servers, Selected: DirectTag}, DirectTag},
		"auto":                 {RenderInput{Servers: servers, Selected: AutoTag}, AutoTag},
		"auto without servers": {RenderInput{Selected: AutoTag}, AutoTag},
		"enabled server":       {RenderInput{Servers: servers, Selected: x.Tag()}, x.Tag()},
		"deleted server":       {RenderInput{Servers: servers, Selected: "srv-0123456789ab"}, DirectTag},
		"disabled server":      {RenderInput{Servers: []*model.ServerProfile{a}, Selected: x.Tag()}, DirectTag},
		"renderable chain":     {RenderInput{Servers: servers, Selected: ChainTag, Chain: chain}, ChainTag},
		"chain not configured": {RenderInput{Servers: servers, Selected: ChainTag}, DirectTag},
		"chain exit missing":   {RenderInput{Servers: []*model.ServerProfile{a}, Selected: ChainTag, Chain: chain}, DirectTag},
		"internal tag":         {RenderInput{Servers: servers, Selected: SelectorTag}, DirectTag},
	} {
		in := tc.in
		if got := in.EffectiveSelected(); got != tc.want {
			t.Errorf("%s: EffectiveSelected = %q, want %q", name, got, tc.want)
		}
		// The rendered default must always name an outbound that exists.
		sel := outboundByTag(t, &in, SelectorTag)
		if sel["default"] != tc.want {
			t.Errorf("%s: selector default = %v, want %q", name, sel["default"], tc.want)
		}
		member := false
		for _, m := range sel["outbounds"].([]any) {
			member = member || m == sel["default"]
		}
		if !member {
			t.Errorf("%s: default %v is not a selector member", name, sel["default"])
		}
	}
}

// routeRules renders and returns sing-box's route rules.
func routeRules(t *testing.T, in *RenderInput) []map[string]any {
	t.Helper()
	raw, err := RenderSingbox(in)
	if err != nil {
		t.Fatalf("RenderSingbox: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	var rules []map[string]any
	for _, r := range cfg["route"].(map[string]any)["rules"].([]any) {
		rules = append(rules, r.(map[string]any))
	}
	return rules
}

func TestRenderMgmtLAN(t *testing.T) {
	cidrRules := func(in *RenderInput) (cidrs []string) {
		for _, r := range routeRules(t, in) {
			for _, c := range anySlice(r["ip_cidr"]) {
				if r["outbound"] != DirectTag {
					t.Errorf("ip_cidr rule %v does not go direct", r)
				}
				cidrs = append(cidrs, c.(string))
			}
		}
		return cidrs
	}
	// No management LAN configured: no rule at all, not a guessed subnet.
	if got := cidrRules(&RenderInput{DNS: DefaultDNSProfile()}); len(got) != 0 {
		t.Errorf("ip_cidr rules without MgmtLAN = %v, want none", got)
	}
	if got := cidrRules(&RenderInput{MgmtLAN: "10.20.0.0/16"}); len(got) != 1 || got[0] != "10.20.0.0/16" {
		t.Errorf("ip_cidr rules = %v, want the configured LAN only", got)
	}
	if got := cidrRules(&RenderInput{MgmtLAN: "fd00:1234::/64"}); len(got) != 1 {
		t.Errorf("IPv6 MgmtLAN: ip_cidr rules = %v", got)
	}
	for _, bad := range []string{"10.20.0.0", "lan", "10.20.0.0/33", "10.20.0.0/16,10.30.0.0/16", " "} {
		if _, err := RenderSingbox(&RenderInput{MgmtLAN: bad}); err == nil {
			t.Errorf("RenderSingbox accepted MgmtLAN %q", bad)
		}
	}
}

func TestRenderNoDirectRuleForDNSResolvers(t *testing.T) {
	// A route rule sending the resolver IP direct also matched the TUN
	// inbound, so every client connection to 1.1.1.1 bypassed the VPN.
	for name, dns := range map[string]DNSProfile{
		"default":            DefaultDNSProfile(),
		"zero value":         {},
		"direct udp":         {Upstream: "9.9.9.9", Mode: DNSModeUDP, Bootstrap: "8.8.8.8"},
		"tunnelled DoH name": {Upstream: "dns.example.org", Mode: DNSModeDoH, ThroughTunnel: true, Bootstrap: "1.1.1.1"},
	} {
		s := mustParse(t, "trojan://pw@h.example.com:443#T")
		in := &RenderInput{Servers: []*model.ServerProfile{s}, Selected: s.Tag(), DNS: dns}
		for _, r := range routeRules(t, in) {
			if cidrs := anySlice(r["ip_cidr"]); len(cidrs) > 0 {
				t.Errorf("%s: route rule %v matches resolver IPs on every inbound", name, r)
			}
		}
		// The resolvers themselves still take the direct path: no detour.
		raw, _ := RenderSingbox(in)
		var cfg map[string]any
		_ = json.Unmarshal(raw, &cfg)
		for _, srv := range cfg["dns"].(map[string]any)["servers"].([]any) {
			m := srv.(map[string]any)
			if m["tag"] == "bootstrap" && m["detour"] != nil {
				t.Errorf("%s: bootstrap resolver has a detour: %v", name, m)
			}
		}
	}
}

func anySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func TestClashDelayOutlivesBaseTimeout(t *testing.T) {
	// The delay endpoint answers only when the test is done, which for a slow
	// server is right at the test's own timeout — past the base deadline.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/delay") {
			time.Sleep(300 * time.Millisecond)
			w.Write([]byte(`{"delay": 290}`))
			return
		}
		time.Sleep(300 * time.Millisecond)
		w.Write([]byte(`{"version": "test"}`))
	}))
	defer ts.Close()
	c := NewClashClient(strings.TrimPrefix(ts.URL, "http://"), "")
	c.timeout = 100 * time.Millisecond

	ms, err := c.Delay(context.Background(), "srv-x", "https://probe.example.com", 300*time.Millisecond)
	if err != nil || ms != 290 {
		t.Errorf("Delay = %d, %v; want 290 (the request must outlive the test timeout)", ms, err)
	}
	// Ordinary calls keep the short deadline.
	if _, err := c.Version(context.Background()); err == nil {
		t.Error("Version ignored the base timeout")
	}
	// And the caller's own context still wins.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Delay(ctx, "srv-x", "https://probe.example.com", 300*time.Millisecond); err == nil {
		t.Error("Delay ignored the caller's context")
	}
}

func TestMockControllerCopiesInput(t *testing.T) {
	s := mustParse(t, "trojan://pw@h.example.com:443#T")
	in := &RenderInput{Servers: []*model.ServerProfile{s}, Selected: "srv-gone"}
	c := NewMockController()
	if err := c.Apply(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := c.Status().ActiveTag; got != DirectTag {
		t.Errorf("mock active tag = %q, want direct for a missing server", got)
	}
	in.Servers[0].Transport.Type = "xhttp"
	if c.Status().XrayActive {
		t.Error("mutating the caller's input changed the applied state")
	}
}
