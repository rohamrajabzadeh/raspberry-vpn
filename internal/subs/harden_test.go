package subs

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

func vmessLink(jsonBody string) string {
	return "vmess://" + base64.StdEncoding.EncodeToString([]byte(jsonBody))
}

func mustParse(t *testing.T, raw string) *model.ServerProfile {
	t.Helper()
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink(%q): %v", raw, err)
	}
	return p
}

func TestPortValidation(t *testing.T) {
	vm := func(port string) string {
		return vmessLink(`{"v":"2","add":"1.2.3.4","port":` + port + `,"id":"` + testUUID + `","net":"tcp"}`)
	}
	bad := []string{
		vm(`"443abc"`), vm(`"-5"`), vm(`-5`), vm(`10000000`), vm(`"65536"`), vm(`0`), vm(`"4 43"`),
		"vless://" + testUUID + "@h.example.com:70000",
		"vless://" + testUUID + "@h.example.com:0",
		"vless://" + testUUID + "@h.example.com:443abc",
		"vless://" + testUUID + "@h.example.com:-5",
		"trojan://pw@h.example.com:65536",
		"hysteria2://pw@h.example.com:443,5000-6000",
		"tuic://" + testUUID + ":pw@h.example.com:99999",
		"socks://h.example.com:100000",
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@h.example.com:65536",
		"ss://" + base64.RawStdEncoding.EncodeToString([]byte("aes-256-gcm:pw@1.2.3.4:70000")),
	}
	for _, raw := range bad {
		if p, err := ParseLink(raw); err == nil {
			t.Errorf("ParseLink(%q) accepted port %d", raw, p.Port)
		}
	}
	for raw, want := range map[string]int{
		vm(`"443"`): 443, vm(`65535`): 65535, vm(`" 8443 "`): 8443,
		"vless://" + testUUID + "@h.example.com:1":    1,
		"vless://" + testUUID + "@[2001:db8::1]:8443": 8443,
		"trojan://pw@h.example.com":                   443,
	} {
		if p := mustParse(t, raw); p.Port != want {
			t.Errorf("ParseLink(%q) port = %d, want %d", raw, p.Port, want)
		}
	}
}

func TestBase64UserinfoWithURLMetacharacters(t *testing.T) {
	// base64("user:???abc") contains '/', which url.Parse took for the path.
	p := mustParse(t, "socks://dXNlcjo/Pz9hYmM=@1.2.3.4:1080#S")
	assertEq(t, "socks server", p.Server, "1.2.3.4")
	assertEq(t, "socks port", itoa(p.Port), "1080")
	assertEq(t, "socks username", p.Username, "user")
	assertEq(t, "socks password", p.Password, "???abc")

	p = mustParse(t, "ss://YWVzLTI1Ni1nY206Pz8/YWJj@h.example.com:8388#SS")
	assertEq(t, "ss server", p.Server, "h.example.com")
	assertEq(t, "ss method", p.Method, "aes-256-gcm")
	assertEq(t, "ss password", p.Password, "???abc")

	// Legacy form: once decoded, the password is raw and may hold anything.
	const pass = "p/a?s#s%w@rd+="
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		p = mustParse(t, "ss://"+enc.EncodeToString([]byte("aes-256-gcm:"+pass+"@1.2.3.4:8388"))+"#Legacy")
		assertEq(t, "legacy server", p.Server, "1.2.3.4")
		assertEq(t, "legacy password", p.Password, pass)
		assertEq(t, "legacy name", p.Name, "Legacy")
	}

	// An '@' inside a query value must not be taken for the userinfo separator.
	p = mustParse(t, "vless://"+testUUID+"@h.example.com:443?type=ws&path=/a@b&security=tls#N")
	assertEq(t, "server", p.Server, "h.example.com")
	assertEq(t, "path", p.Transport.Path, "/a@b")

	// A raw '@' in a plain password still splits at the host.
	p = mustParse(t, "trojan://p@ss@h.example.com:443#N")
	assertEq(t, "trojan password", p.Password, "p@ss")
	assertEq(t, "trojan server", p.Server, "h.example.com")
}

func TestFragmentWithLiteralPercent(t *testing.T) {
	const name = "Sale 50% off"
	for _, raw := range []string{
		"vless://" + testUUID + "@h.example.com:443?security=tls#" + name,
		"trojan://pw@h.example.com:443#" + name,
		"hysteria2://pw@h.example.com:443#" + name,
		"tuic://" + testUUID + ":pw@h.example.com:443#" + name,
		"socks://h.example.com:1080#" + name,
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@h.example.com:8388#" + name,
	} {
		assertEq(t, raw, mustParse(t, raw).Name, name)
	}
	// Properly encoded names still decode.
	assertEq(t, "encoded", mustParse(t, "trojan://pw@h.example.com:443#50%25%20off").Name, "50% off")
}

func TestSchemeIsCaseInsensitive(t *testing.T) {
	ss := base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:pw")) + "@h.example.com:8388"
	vm := base64.StdEncoding.EncodeToString([]byte(`{"add":"1.2.3.4","port":443,"id":"` + testUUID + `"}`))
	for raw, want := range map[string]model.Protocol{
		"SS://" + ss:                               model.ProtocolShadowsocks,
		"Ss://" + ss:                               model.ProtocolShadowsocks,
		"VMESS://" + vm:                            model.ProtocolVMess,
		"VLESS://" + testUUID + "@h.example.com":   model.ProtocolVLESS,
		"Trojan://pw@h.example.com":                model.ProtocolTrojan,
		"HY2://pw@h.example.com":                   model.ProtocolHysteria2,
		"TUIC://" + testUUID + ":pw@h.example.com": model.ProtocolTUIC,
		"SOCKS5://h.example.com":                   model.ProtocolSOCKS,
	} {
		if p := mustParse(t, raw); p.Protocol != want {
			t.Errorf("ParseLink(%q) protocol = %q, want %q", raw, p.Protocol, want)
		}
	}
}

func TestQueryParameterVariants(t *testing.T) {
	base := "vless://" + testUUID + "@h.example.com:443?"
	for _, q := range []string{"allow_insecure=1", "allowInsecure=true", "insecure=1"} {
		if !mustParse(t, base+"security=tls&"+q).TLS.Insecure {
			t.Errorf("%s not recognised", q)
		}
	}
	if mustParse(t, base+"security=tls&allow_insecure=0").TLS.Insecure {
		t.Error("allow_insecure=0 enabled insecure")
	}
	if p := mustParse(t, base+"security=xtls"); !p.TLS.Enabled || p.TLS.SNI != "h.example.com" {
		t.Errorf("security=xtls: tls = %+v, want enabled", p.TLS)
	}
	if p := mustParse(t, base+"security=TLS&fp=Chrome"); !p.TLS.Enabled || p.TLS.Fingerprint != "chrome" {
		t.Errorf("uppercase security/fp: tls = %+v", p.TLS)
	}
	if p := mustParse(t, base+"security=reality&pbk="+testPBK+"&sid=ab&spx=%2Fcrawl"); p.TLS.Reality == nil || p.TLS.Reality.SpiderX != "/crawl" {
		t.Errorf("spx not carried: %+v", p.TLS.Reality)
	}

	for _, raw := range []string{
		base + "type=tcp&headerType=http",
		base + "headerType=http&security=tls",
		"trojan://pw@h.example.com:443?type=tcp&headerType=http",
	} {
		_, err := ParseLink(raw)
		if err == nil || !strings.Contains(err.Error(), "tcp+http") {
			t.Errorf("ParseLink(%q) err = %v, want tcp+http rejection", raw, err)
		}
	}
	if p := mustParse(t, base+"type=tcp&headerType=none"); p.Transport.Type != "tcp" {
		t.Errorf("headerType=none transport = %q", p.Transport.Type)
	}

	v6 := mustParse(t, vmessLink(`{"add":"[2001:db8::1]","port":443,"id":"`+testUUID+`"}`))
	assertEq(t, "vmess ipv6 add", v6.Server, "2001:db8::1")

	tuic := mustParse(t, "tuic://"+testUUID+":pw@h.example.com:443?udp_relay_mode=quic&congestion_control=BBR")
	assertEq(t, "udp_relay_mode", tuic.UDPRelayMode, "quic")
	assertEq(t, "congestion_control", tuic.CongestionControl, "bbr")
}

func TestFieldValidation(t *testing.T) {
	ssLink := func(method, pass string) string {
		return "ss://" + base64.RawURLEncoding.EncodeToString([]byte(method+":"+pass)) + "@h.example.com:8388"
	}
	vm := func(extra string) string {
		return vmessLink(`{"add":"1.2.3.4","port":443,"id":"` + testUUID + `"` + extra + `}`)
	}
	key16 := base64.StdEncoding.EncodeToString(make([]byte, 16))
	key32 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	reality := "vless://" + testUUID + "@h.example.com:443?security=reality&fp=chrome"

	bad := map[string]string{
		"vless non-uuid":         "vless://not-a-uuid@h.example.com:443",
		"vless short uuid":       "vless://11111111-2222-4333-8444-55555555555@h.example.com:443",
		"vmess non-uuid":         vmessLink(`{"add":"1.2.3.4","port":443,"id":"nope"}`),
		"tuic non-uuid":          "tuic://nope:pw@h.example.com:443",
		"ss unknown method":      ssLink("rc4", "pw"),
		"ss xray-only method":    ssLink("chacha20-poly1305", "pw"),
		"ss empty password":      ssLink("aes-256-gcm", ""),
		"ss2022 short key":       ssLink("2022-blake3-aes-128-gcm", "c2hvcnRrZXk="),
		"ss2022 wrong key size":  ssLink("2022-blake3-aes-256-gcm", key16),
		"vmess unknown scy":      vm(`,"scy":"aes-128-ctr"`),
		"vmess huge aid":         vm(`,"aid":70000`),
		"vless unknown flow":     "vless://" + testUUID + "@h.example.com:443?security=tls&flow=xtls-rprx-direct",
		"vless udp443 flow":      "vless://" + testUUID + "@h.example.com:443?security=tls&flow=xtls-rprx-vision-udp443",
		"hy2 unknown obfs":       "hysteria2://pw@h.example.com:443?obfs=xplus&obfs-password=x",
		"hy2 obfs no password":   "hysteria2://pw@h.example.com:443?obfs=salamander",
		"tuic unknown cc":        "tuic://" + testUUID + ":pw@h.example.com:443?congestion_control=reno",
		"tuic unknown udp mode":  "tuic://" + testUUID + ":pw@h.example.com:443?udp_relay_mode=stream",
		"reality no pbk":         reality,
		"reality short pbk":      reality + "&pbk=abc123",
		"reality 31-byte pbk":    reality + "&pbk=" + base64.RawURLEncoding.EncodeToString(make([]byte, 31)),
		"reality non-hex sid":    reality + "&pbk=" + testPBK + "&sid=zz",
		"reality odd sid":        reality + "&pbk=" + testPBK + "&sid=abc",
		"reality long sid":       reality + "&pbk=" + testPBK + "&sid=00112233445566778899",
		"unknown fingerprint":    "vless://" + testUUID + "@h.example.com:443?security=tls&fp=netscape",
		"unknown xhttp mode":     "vless://" + testUUID + "@h.example.com:443?security=tls&type=xhttp&mode=turbo",
		"trojan empty password":  "trojan://@h.example.com:443",
		"missing host":           "vless://" + testUUID + "@:443",
		"host with space":        "vless://" + testUUID + "@h example.com:443",
		"unterminated ipv6 host": "vless://" + testUUID + "@[2001:db8::1:443",
	}
	for name, raw := range bad {
		if p, err := ParseLink(raw); err == nil {
			t.Errorf("%s: ParseLink(%q) = %+v, want error", name, raw, p)
		}
	}

	good := map[string]string{
		"dashless uuid":    "vless://11111111222243338444555555555555@h.example.com:443",
		"uppercase uuid":   "vless://" + strings.ToUpper(testUUID) + "@h.example.com:443",
		"vision flow":      "vless://" + testUUID + "@h.example.com:443?security=tls&flow=xtls-rprx-vision",
		"ss none":          ssLink("none", ""),
		"ss stream cipher": ssLink("aes-256-cfb", "pw"),
		"ss upper method":  ssLink("AES-256-GCM", "pw"),
		"ss2022":           ssLink("2022-blake3-aes-128-gcm", key16),
		"ss2022 multi-key": ssLink("2022-blake3-aes-256-gcm", key32+":"+key32),
		"vmess scy":        vm(`,"scy":"chacha20-poly1305"`),
		"hy2 salamander":   "hysteria2://pw@h.example.com:443?obfs=salamander&obfs-password=x",
		"tuic":             "tuic://" + testUUID + ":pw@h.example.com:443?congestion_control=new_reno&udp_relay_mode=native",
		"reality":          reality + "&pbk=" + testPBK + "&sid=0011223344556677",
		"reality no sid":   reality + "&pbk=" + testPBK,
	}
	for name, raw := range good {
		if _, err := ParseLink(raw); err != nil {
			t.Errorf("%s: ParseLink(%q): %v", name, raw, err)
		}
	}

	// A padded, standard-alphabet key is normalized to what the engines take.
	std := base64.StdEncoding.EncodeToString([]byte("\xfb\xff 0123456789abcdefghijklmnopqrs"))
	p := mustParse(t, reality+"&pbk="+url.QueryEscape(std))
	if want := "-_8gMDEyMzQ1Njc4OWFiY2RlZmdoaWprbG1ub3BxcnM"; p.TLS.Reality.PublicKey != want {
		t.Errorf("normalized pbk = %q, want %q", p.TLS.Reality.PublicKey, want)
	}
	assertEq(t, "ss method lowercased", mustParse(t, ssLink("AES-256-GCM", "pw")).Method, "aes-256-gcm")
}

func TestErrorsDoNotLeakCredentials(t *testing.T) {
	const secret = "s3cr3t-Passw0rd-do-not-log"
	for _, raw := range []string{
		"trojan://" + secret + "@h.example.com:99999#x",
		"trojan://" + secret + "@h.example.com:443?type=quic",
		"vless://" + secret + "@h.example.com:443",
		"vless://" + testUUID + ":" + secret + "@h.exa mple.com:443",
		"tuic://" + testUUID + ":" + secret + "@h.example.com:443?congestion_control=x",
		"hysteria2://" + secret + "@h.example.com:443?obfs=x",
		"socks://user:" + secret + "@h.example.com:0",
		"ss://aes-256-gcm:" + secret + "@h.example.com",
		"trojan://" + secret + "%zz@h.example.com:44x3/%zz?%zz#%zz",
		secret + "://h.example.com",
	} {
		_, err := ParseLink(raw)
		if err == nil {
			t.Errorf("ParseLink(%q) unexpectedly succeeded", raw)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks the credential: %v", err)
		}
	}

	res := ParseBlob("trojan://" + secret + "@h.example.com:99999\nvless://" + secret + "@h.example.com:443\n")
	if res.Skipped != 2 || len(res.Errors) != 2 {
		t.Fatalf("skipped = %d, errors = %v", res.Skipped, res.Errors)
	}
	for _, e := range res.Errors {
		if strings.Contains(e, secret) || !strings.HasPrefix(e, "line ") {
			t.Errorf("blob error %q leaks or is not line-numbered", e)
		}
	}

	// url.Error embeds the full URL; only its cause may surface.
	wrapped := &url.Error{Op: "Get", URL: "https://sub.example.com/" + secret, Err: context.DeadlineExceeded}
	if got := scrubError(fmt.Errorf("outer: %w", wrapped)); got != context.DeadlineExceeded {
		t.Errorf("scrubError = %v, want the bare cause", got)
	}
}

func TestTruncateIsRuneSafe(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"},
		{"abcdef", 3, "abc…"},
		{"ééééé", 2, "éé…"},
		{"🇳🇱🇳🇱", 1, "🇳…"},
		{"日本語", 3, "日本語"},
	} {
		got := truncate(tc.in, tc.n)
		if got != tc.want || !utf8.ValidString(got) {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestDedupeNames(t *testing.T) {
	for _, names := range [][]string{
		{"A", "A", "A (2)"},
		{"A (2)", "A", "A"},
		{"A", "A", "A", "A (2)", "A (2)", "A (3)"},
		{"A", "B", "A", "B", "A"},
	} {
		var servers []*model.ServerProfile
		for _, n := range names {
			servers = append(servers, &model.ServerProfile{Name: n})
		}
		dedupeNames(servers)
		seen := map[string]bool{}
		var got []string
		for _, s := range servers {
			got = append(got, s.Name)
			if seen[s.Name] {
				t.Errorf("%v -> %v: duplicate %q", names, got, s.Name)
			}
			seen[s.Name] = true
		}
		if servers[0].Name != names[0] {
			t.Errorf("%v: first occurrence renamed to %q", names, servers[0].Name)
		}
	}
}

func TestParseBlobLimits(t *testing.T) {
	var b strings.Builder
	for i := 0; i < maxServers+100; i++ {
		fmt.Fprintf(&b, "trojan://pw%d@h.example.com:443#n%d\n", i, i)
	}
	res := ParseBlob(b.String())
	if res.Imported != maxServers || len(res.Servers) != maxServers {
		t.Errorf("imported = %d (%d servers), want %d", res.Imported, len(res.Servers), maxServers)
	}
	if res.Total != maxServers+100 || res.Skipped != 100 {
		t.Errorf("total = %d, skipped = %d", res.Total, res.Skipped)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "limit") {
		t.Errorf("errors = %v, want one limit notice", res.Errors)
	}

	b.Reset()
	for i := 0; i < 80; i++ {
		b.WriteString("bogus://x\n")
	}
	b.WriteString("trojan://pw@h.example.com:443#" + strings.Repeat("x", maxLineBytes) + "\n")
	b.WriteString("trojan://pw@h.example.com:443#ok\n")
	res = ParseBlob(b.String())
	if res.Imported != 1 || res.Skipped != 81 || res.Total != 82 {
		t.Errorf("imported = %d, skipped = %d, total = %d", res.Imported, res.Skipped, res.Total)
	}
	if len(res.Errors) != maxErrors {
		t.Errorf("len(errors) = %d, want capped at %d", len(res.Errors), maxErrors)
	}
}

func TestFetchValidatesURL(t *testing.T) {
	for _, raw := range []string{
		"file:///etc/passwd", "ftp://h.example.com/sub", "h.example.com/sub", "http:///sub", "https://", "",
	} {
		if _, err := Fetch(context.Background(), &http.Client{}, raw); err == nil {
			t.Errorf("Fetch(%q) accepted", raw)
		}
	}
}

func TestFetchBodyLimitAndRedirectCap(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("subscription-userinfo", "upload=1; download=2; total=3; expire=4")
		fmt.Fprintln(w, "trojan://pw@h.example.com:443#ok")
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		chunk := []byte(strings.Repeat("#", 64<<10) + "\n")
		for n := 0; n <= maxBodyBytes; n += len(chunk) {
			w.Write(chunk)
		}
		fmt.Fprintln(w, "trojan://pw@h.example.com:443#late")
	})
	mux.HandleFunc("/hop/", func(w http.ResponseWriter, r *http.Request) {
		var n int
		fmt.Sscanf(r.URL.Path, "/hop/%d", &n)
		if n == 0 {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/hop/%d", n-1), http.StatusFound)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	client := &http.Client{} // a plain client: Fetch must bring its own redirect policy

	res, err := Fetch(context.Background(), client, ts.URL+"/ok")
	if err != nil || res.Imported != 1 || res.UserInfo == nil || res.UserInfo.Expire != 4 {
		t.Fatalf("Fetch(/ok) = %+v, %v", res, err)
	}
	if _, err := Fetch(context.Background(), client, ts.URL+"/big"); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("oversized body: err = %v, want a size error", err)
	}
	// /hop/2 is three redirects (2 -> 1 -> 0 -> /ok); /hop/3 is four.
	if _, err := Fetch(context.Background(), client, ts.URL+"/hop/2"); err != nil {
		t.Errorf("three redirects refused: %v", err)
	}
	_, err = Fetch(context.Background(), client, ts.URL+"/hop/3")
	if err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Errorf("four redirects: err = %v, want too many redirects", err)
	}
	if err != nil && strings.Contains(err.Error(), ts.URL) {
		t.Errorf("fetch error embeds the subscription URL: %v", err)
	}
	if client.CheckRedirect != nil {
		t.Error("Fetch modified the caller's client")
	}
}

func TestRedirectPolicy(t *testing.T) {
	orig := lookupIP
	defer func() { lookupIP = orig }()
	lookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "rebind.example.com":
			return []net.IPAddr{{IP: net.ParseIP("203.0.113.7")}, {IP: net.ParseIP("192.168.1.1")}}, nil
		case "public.example.com":
			return []net.IPAddr{{IP: net.ParseIP("203.0.113.7")}}, nil
		}
		return nil, fmt.Errorf("no such host")
	}
	req := func(raw string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	internal := []string{
		"http://127.0.0.1:9090/", "http://[::1]/", "http://localhost/", "http://panel.localhost/",
		"http://0.0.0.0/", "http://169.254.169.254/latest/meta-data", "http://[fe80::1]/",
		"http://10.0.0.5/", "http://172.16.3.4/", "http://192.168.1.1/", "http://[fd00::1]/",
		"http://[::ffff:127.0.0.1]/",
	}
	public := redirectPolicy(false, true)
	for _, raw := range append(internal, "http://rebind.example.com/") {
		if err := public(req(raw), nil); err == nil {
			t.Errorf("redirect from a public origin to %s allowed", raw)
		}
	}
	for _, raw := range []string{"https://public.example.com/x", "http://203.0.113.7/", "http://unresolvable.example.com/"} {
		if err := public(req(raw), nil); err != nil {
			t.Errorf("redirect to %s refused: %v", raw, err)
		}
	}
	if err := public(req("ftp://public.example.com/x"), nil); err == nil {
		t.Error("redirect to a non-http scheme allowed")
	}
	if err := public(req("https://public.example.com/x"), make([]*http.Request, maxRedirects+1)); err == nil {
		t.Error("redirect chain not capped")
	}

	// An origin the user put on a private address may redirect within it.
	private := redirectPolicy(true, true)
	for _, raw := range internal {
		if err := private(req(raw), nil); err != nil {
			t.Errorf("redirect from an internal origin to %s refused: %v", raw, err)
		}
	}

	// Through a proxy names are not resolved locally; literals still count.
	proxied := redirectPolicy(false, false)
	if err := proxied(req("http://rebind.example.com/"), nil); err != nil {
		t.Errorf("proxied redirect resolved a hostname locally: %v", err)
	}
	if err := proxied(req("http://192.168.1.1/"), nil); err == nil {
		t.Error("proxied redirect to a private literal allowed")
	}
}

func TestRefuseLocalDial(t *testing.T) {
	for addr, refused := range map[string]bool{
		"127.0.0.1:80":          true,
		"127.8.9.10:80":         true,
		"[::1]:443":             true,
		"0.0.0.0:80":            true,
		"[::]:80":               true,
		"169.254.169.254:80":    true,
		"[fe80::1%en0]:80":      true,
		"[::ffff:127.0.0.1]:80": true,
		"203.0.113.7:443":       false,
		"192.168.1.10:8080":     false, // a subscription self-hosted on the LAN is legitimate
		"[2001:db8::1]:443":     false,
	} {
		if err := refuseLocalDial("tcp", addr, nil); (err != nil) != refused {
			t.Errorf("refuseLocalDial(%s) = %v, want refused=%v", addr, err, refused)
		}
	}
}

func TestNewHTTPClient(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "trojan://pw@h.example.com:443#direct")
	}))
	defer origin.Close()

	// Direct: the test server is on loopback, which the dialer must refuse.
	_, err := Fetch(context.Background(), NewHTTPClient(nil), origin.URL)
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("direct fetch of a loopback URL: err = %v, want refusal", err)
	}
	if _, err := Fetch(context.Background(), nil, origin.URL); err == nil {
		t.Error("nil client fetched a loopback URL")
	}

	// Proxied: the proxy itself is on loopback and must stay reachable, while
	// loopback targets are refused before they are handed to it.
	var proxied []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = append(proxied, r.URL.String())
		fmt.Fprintln(w, "trojan://pw@h.example.com:443#via-proxy")
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	client := NewHTTPClient(proxyURL)

	res, err := Fetch(context.Background(), client, "http://sub.example.com/list")
	if err != nil || res.Imported != 1 || res.Servers[0].Name != "via-proxy" {
		t.Fatalf("proxied fetch = %+v, %v", res, err)
	}
	if len(proxied) != 1 || proxied[0] != "http://sub.example.com/list" {
		t.Errorf("proxy saw %v", proxied)
	}
	for _, target := range []string{origin.URL, "http://localhost:9090/", "http://[::1]:9090/", "http://169.254.169.254/"} {
		if _, err := Fetch(context.Background(), client, target); err == nil {
			t.Errorf("proxied fetch of %s allowed", target)
		}
	}
	if len(proxied) != 1 {
		t.Errorf("a refused target reached the proxy: %v", proxied)
	}
}
