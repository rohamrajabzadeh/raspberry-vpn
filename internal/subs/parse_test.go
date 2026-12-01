package subs

import (
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
)

// Well-formed placeholders: a documentation-style UUID and the base64url of
// 32 zero bytes standing in for a Reality public key.
const (
	testUUID = "11111111-2222-4333-8444-555555555555"
	testPBK  = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
)

func TestParseVLESSxhttp(t *testing.T) {
	// A CDN-fronted xhttp link shape.
	raw := "vless://11111111-2222-4333-8444-555555555555@cdn.example.com:2053?" +
		"mode=auto&alpn=h2&host=residential.example.net&encryption=none&" +
		"sni=residential.example.net&security=tls&insecure=0&type=xhttp&fp=chrome&" +
		"allowInsecure=0&path=%2Fv2%2Fclient%2Fsync-config#%F0%9F%87%B3%F0%9F%87%B1%20Netherlands%20(Residential)"

	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "protocol", string(p.Protocol), "vless")
	assertEq(t, "server", p.Server, "cdn.example.com")
	assertEq(t, "port", itoa(p.Port), "2053")
	assertEq(t, "uuid", p.UUID, "11111111-2222-4333-8444-555555555555")
	assertEq(t, "transport", p.Transport.Type, "xhttp")
	assertEq(t, "mode", p.Transport.Mode, "auto")
	assertEq(t, "path", p.Transport.Path, "/v2/client/sync-config")
	assertEq(t, "host", p.Transport.Host, "residential.example.net")
	assertEq(t, "sni", p.TLS.SNI, "residential.example.net")
	assertEq(t, "fp", p.TLS.Fingerprint, "chrome")
	assertEq(t, "name", p.Name, "🇳🇱 Netherlands (Residential)")
	if !p.TLS.Enabled {
		t.Error("expected TLS enabled")
	}
	if len(p.TLS.ALPN) != 1 || p.TLS.ALPN[0] != "h2" {
		t.Errorf("alpn = %v, want [h2]", p.TLS.ALPN)
	}
	if p.ID == "" {
		t.Error("expected non-empty ID")
	}
}

func TestParseVLESSPinnedCert(t *testing.T) {
	// Domain-fronted xhttp link: decoy SNI with insecure=0, verified by the
	// `pcs=` certificate pin. Dropping the pin was why these servers failed to
	// connect (TLS verification against the decoy SNI fails).
	raw := "vless://66666666-7777-4888-9999-aaaaaaaaaaaa@edge.example.net:443?" +
		"mode=packet-up&encryption=none&security=tls&fp=chrome&insecure=0&allowInsecure=0&" +
		"type=xhttp&host=front.example.org&sni=decoy.example.com&" +
		"path=%2Fstatic%2Fchunks%2Fapp-7c1f9e&" +
		"pcs=00112233445566778899AABBCCDDEEFF00112233445566778899AABBCCDDEEFF#Canada1"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "pcs", p.TLS.PinnedPeerCertSha256,
		"00112233445566778899AABBCCDDEEFF00112233445566778899AABBCCDDEEFF")
	assertEq(t, "sni", p.TLS.SNI, "decoy.example.com")
	assertEq(t, "host", p.Transport.Host, "front.example.org")
	if p.TLS.Insecure {
		t.Error("insecure should stay false; the pin does the verification")
	}

	// The pin is part of endpoint identity: two fronts differing only by pin
	// must not collapse to one row.
	other := mustReplacePCS(raw, "FF112233445566778899AABBCCDDEEFF00112233445566778899AABBCCDDEEFF")
	p2, err := ParseLink(other)
	if err != nil {
		t.Fatalf("ParseLink(other): %v", err)
	}
	if p.ID == p2.ID {
		t.Errorf("servers differing only by pin share ID %q", p.ID)
	}
}

func mustReplacePCS(raw, pin string) string {
	i := strings.Index(raw, "pcs=")
	j := strings.IndexByte(raw[i:], '#')
	return raw[:i] + "pcs=" + pin + raw[i+j:]
}

func TestParseVLESSReality(t *testing.T) {
	raw := "vless://" + testUUID + "@example.com:443?type=grpc&security=reality&sni=www.example.org&" +
		"pbk=" + testPBK + "&sid=00ff&fp=chrome&serviceName=grpcsvc&flow=xtls-rprx-vision#Reality%20Node"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "transport", p.Transport.Type, "grpc")
	assertEq(t, "serviceName", p.Transport.ServiceName, "grpcsvc")
	assertEq(t, "flow", p.Flow, "xtls-rprx-vision")
	if p.TLS.Reality == nil {
		t.Fatal("expected reality options")
	}
	assertEq(t, "pbk", p.TLS.Reality.PublicKey, testPBK)
	assertEq(t, "sid", p.TLS.Reality.ShortID, "00ff")
}

func TestParseVMess(t *testing.T) {
	jsonBody := `{"v":"2","ps":"My VMess","add":"1.2.3.4","port":"443","id":"` + testUUID + `",` +
		`"aid":"0","scy":"auto","net":"ws","type":"none","host":"cdn.example.com",` +
		`"path":"/ws","tls":"tls","sni":"cdn.example.com","alpn":"h2,http/1.1","fp":"chrome"}`
	raw := "vmess://" + base64.StdEncoding.EncodeToString([]byte(jsonBody))
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "protocol", string(p.Protocol), "vmess")
	assertEq(t, "server", p.Server, "1.2.3.4")
	assertEq(t, "uuid", p.UUID, testUUID)
	assertEq(t, "transport", p.Transport.Type, "ws")
	assertEq(t, "path", p.Transport.Path, "/ws")
	assertEq(t, "security", p.Security, "auto")
	if !p.TLS.Enabled || len(p.TLS.ALPN) != 2 {
		t.Errorf("tls = %+v", p.TLS)
	}
}

func TestParseTrojan(t *testing.T) {
	raw := "trojan://secretpass@trojan.example.com:443?sni=trojan.example.com#Trojan%20DE"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "password", p.Password, "secretpass")
	assertEq(t, "name", p.Name, "Trojan DE")
	if !p.TLS.Enabled {
		t.Error("trojan should default to TLS enabled")
	}
}

func TestParseShadowsocksSIP002(t *testing.T) {
	// ss://base64(method:pass)@host:port#name
	userinfo := base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:sspassword"))
	raw := "ss://" + userinfo + "@ss.example.com:8388#SS%20Node"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "method", p.Method, "aes-256-gcm")
	assertEq(t, "password", p.Password, "sspassword")
	assertEq(t, "port", itoa(p.Port), "8388")
}

func TestParseShadowsocksLegacy(t *testing.T) {
	// ss://base64(method:pass@host:port)#name
	blob := base64.RawStdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:pw@1.1.1.1:8388"))
	raw := "ss://" + blob + "#Legacy"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "method", p.Method, "chacha20-ietf-poly1305")
	assertEq(t, "server", p.Server, "1.1.1.1")
}

func TestParseShadowsocks2022(t *testing.T) {
	// SS2022 uses plaintext method:pass in userinfo (percent-encoded).
	raw := "ss://2022-blake3-aes-128-gcm:MDEyMzQ1Njc4OWFiY2RlZg%3D%3D@ss.example.com:8388#SS2022"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "method", p.Method, "2022-blake3-aes-128-gcm")
	assertEq(t, "password", p.Password, "MDEyMzQ1Njc4OWFiY2RlZg==")
}

func TestParseHysteria2(t *testing.T) {
	for _, scheme := range []string{"hysteria2", "hy2"} {
		raw := scheme + "://authpass@hy2.example.com:443?sni=hy2.example.com&obfs=salamander&obfs-password=xyz#HY2"
		p, err := ParseLink(raw)
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		assertEq(t, "protocol", string(p.Protocol), "hysteria2")
		assertEq(t, "password", p.Password, "authpass")
		assertEq(t, "obfs", p.ObfsType, "salamander")
	}
}

func TestParseTUIC(t *testing.T) {
	raw := "tuic://" + testUUID + ":passw@tuic.example.com:443?congestion_control=bbr&alpn=h3#TUIC"
	p, err := ParseLink(raw)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "uuid", p.UUID, testUUID)
	assertEq(t, "password", p.Password, "passw")
	assertEq(t, "cc", p.CongestionControl, "bbr")
}

func TestParseErrors(t *testing.T) {
	for _, raw := range []string{
		"",
		"not-a-link",
		"http://example.com",
		"vless://@host:443",  // missing uuid
		"vmess://bm90anNvbg", // base64 of "notjson"
	} {
		if _, err := ParseLink(raw); err == nil {
			t.Errorf("expected error for %q", raw)
		}
	}
}

func TestComputeIDStable(t *testing.T) {
	raw := "trojan://pw@h.example.com:443#A"
	a, _ := ParseLink(raw)
	b, _ := ParseLink("trojan://pw@h.example.com:443#B") // different name, same identity
	if a.ID != b.ID {
		t.Errorf("IDs should match regardless of name: %s vs %s", a.ID, b.ID)
	}
	if a.Tag() != "srv-"+a.ID {
		t.Errorf("Tag = %s", a.Tag())
	}
}

// --- helpers ---

func assertEq(t *testing.T, field, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", field, got, want)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestDedupDistinguishesBySNI(t *testing.T) {
	// CDN subs front many exits behind one uuid+host:port, differing only by
	// SNI. These must get DISTINCT ids (regression: they collapsed to one).
	base := "vless://66666666-7777-4888-9999-aaaaaaaaaaaa@cdn.example.com:443?encryption=none&security=tls&type=xhttp&path=%2Fv2"
	a, _ := ParseLink(base + "&sni=us.example.net#US")
	b, _ := ParseLink(base + "&sni=nl.example.net#NL")
	c, _ := ParseLink(base + "&sni=us.example.net#US-renamed") // same conn, different name
	if a.ID == b.ID {
		t.Errorf("servers differing by SNI must have distinct IDs (got %s == %s)", a.ID, b.ID)
	}
	if a.ID != c.ID {
		t.Errorf("same connection with different name must dedup (got %s != %s)", a.ID, c.ID)
	}
}

func TestParseSOCKS(t *testing.T) {
	// base64(user:pass) userinfo, percent-encoded padding — the common export form.
	p, err := ParseLink("socks://dXNlci1hOnBAc3M9dzByZA%3D%3D@gate.example.com:10001#Residential%20UK")
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	assertEq(t, "protocol", string(p.Protocol), "socks")
	assertEq(t, "server", p.Server, "gate.example.com")
	assertEq(t, "port", itoa(p.Port), "10001")
	assertEq(t, "username", p.Username, "user-a")
	assertEq(t, "password", p.Password, "p@ss=w0rd")
	assertEq(t, "name", p.Name, "Residential UK")

	plain, err := ParseLink("socks5://bob:secret@10.0.0.1:1080#plain")
	if err != nil {
		t.Fatalf("ParseLink(plain): %v", err)
	}
	assertEq(t, "plain username", plain.Username, "bob")
	assertEq(t, "plain password", plain.Password, "secret")

	noauth, err := ParseLink("socks://10.0.0.1#open")
	if err != nil {
		t.Fatalf("ParseLink(noauth): %v", err)
	}
	assertEq(t, "noauth port", itoa(noauth.Port), "1080")
	assertEq(t, "noauth username", noauth.Username, "")
}
