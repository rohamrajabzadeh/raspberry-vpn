package wifi

import (
	"reflect"
	"strings"
	"testing"
)

func valid() Config {
	c := Default()
	c.SSID = "Test"
	c.Passphrase = "password1"
	return c
}

func render(t *testing.T, ch, width int) string {
	t.Helper()
	c := valid()
	c.Band = Band5
	c.Channel = ch
	c.Width = width
	out, err := c.RenderChecked()
	if err != nil {
		t.Fatalf("render ch%d/%d: %v", ch, width, err)
	}
	return out
}

func TestWidth5(t *testing.T) {
	// ch36 @ 80MHz → HT40+ and VHT80 center 42
	r := render(t, 36, 80)
	mustHave(t, r, "ht_capab=[HT40+]")
	mustHave(t, r, "vht_oper_chwidth=1")
	mustHave(t, r, "vht_oper_centr_freq_seg0_idx=42")

	// ch40 @ 40MHz → HT40- and VHT chwidth 0 (40MHz)
	r = render(t, 40, 40)
	mustHave(t, r, "ht_capab=[HT40-]")
	mustHave(t, r, "vht_oper_chwidth=0")
	if strings.Contains(r, "seg0_idx") {
		t.Error("40MHz must not set a VHT80 center")
	}

	// ch149 @ 80MHz → HT40+ center 155
	r = render(t, 149, 80)
	mustHave(t, r, "ht_capab=[HT40+]")
	mustHave(t, r, "vht_oper_centr_freq_seg0_idx=155")

	// ch165 has no 40/80 MHz partner: only 20 MHz renders.
	r = render(t, 165, 20)
	if strings.Contains(r, "ht_capab") {
		t.Errorf("ch165 must be 20MHz:\n%s", r)
	}
	mustHave(t, r, "vht_oper_chwidth=0")

	// ch36 @ 20MHz → no HT40
	r = render(t, 36, 20)
	if strings.Contains(r, "HT40") {
		t.Error("20MHz must not enable HT40")
	}
}

func TestDefaults(t *testing.T) {
	d := Default()
	if DefaultCountry != "US" || d.Country != DefaultCountry {
		t.Errorf("default country = %q, want US", d.Country)
	}
	if d.Interface != DefaultInterface {
		t.Errorf("default interface = %q", d.Interface)
	}
	// The defaults plus a passphrase are a valid, conservative config.
	d.Passphrase = "password1"
	if err := d.Validate(); err != nil {
		t.Errorf("Default() invalid: %v", err)
	}
	if err := d.ValidateChannels(nil); err != nil {
		t.Errorf("Default() channel not in the static fallback: %v", err)
	}
}

func TestValidateAccepts(t *testing.T) {
	cases := map[string]func(*Config){
		"plain":              func(c *Config) {},
		"32-byte ssid":       func(c *Config) { c.SSID = strings.Repeat("a", 32) },
		"utf8 ssid":          func(c *Config) { c.SSID = "Café ☕ نت" },
		"ssid with spaces":   func(c *Config) { c.SSID = " my net #1 = home " },
		"8-char pass":        func(c *Config) { c.Passphrase = "12345678" },
		"63-char pass":       func(c *Config) { c.Passphrase = strings.Repeat("x", 63) },
		"pass with symbols":  func(c *Config) { c.Passphrase = `p@ss w0rd!#=~{}"'\` },
		"lower-case country": func(c *Config) { c.Country = "de" },
		"empty interface":    func(c *Config) { c.Interface = "" },
		"usb dongle iface":   func(c *Config) { c.Interface = "wlx0013ef000001" },
		"max clients 0":      func(c *Config) { c.MaxClients = 0 },
		"max clients 2007":   func(c *Config) { c.MaxClients = 2007 },
		"2.4 ch13":           func(c *Config) { c.Channel = 13 },
		"2.4 width 0":        func(c *Config) { c.Width = 0 },
		"5 ch36 w80":         func(c *Config) { c.Band, c.Channel, c.Width = Band5, 36, 80 },
		"5 ch161 w40":        func(c *Config) { c.Band, c.Channel, c.Width = Band5, 161, 40 },
		"5 ch165 w20":        func(c *Config) { c.Band, c.Channel, c.Width = Band5, 165, 20 },
		"5 ch44 w0":          func(c *Config) { c.Band, c.Channel, c.Width = Band5, 44, 0 },
	}
	for name, mut := range cases {
		c := valid()
		mut(&c)
		if err := c.Validate(); err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Config){
		"empty ssid":         func(c *Config) { c.SSID = "" },
		"33-byte ssid":       func(c *Config) { c.SSID = strings.Repeat("a", 33) },
		"33-byte utf8 ssid":  func(c *Config) { c.SSID = strings.Repeat("é", 17) },
		"invalid utf8 ssid":  func(c *Config) { c.SSID = "net\xff\xfe" },
		"ssid DEL":           func(c *Config) { c.SSID = "net\x7f" },
		"ssid tab":           func(c *Config) { c.SSID = "my\tnet" },
		"short pass":         func(c *Config) { c.Passphrase = "1234567" },
		"64-char pass":       func(c *Config) { c.Passphrase = strings.Repeat("x", 64) },
		"non-ascii pass":     func(c *Config) { c.Passphrase = "pässword1" },
		"pass DEL":           func(c *Config) { c.Passphrase = "password\x7f" },
		"country 1 letter":   func(c *Config) { c.Country = "U" },
		"country 3 letters":  func(c *Config) { c.Country = "USA" },
		"country digits":     func(c *Config) { c.Country = "U1" },
		"country empty":      func(c *Config) { c.Country = "" },
		"country non-ascii":  func(c *Config) { c.Country = "ſ" }, // 2 bytes, upper-cases to "S"
		"iface too long":     func(c *Config) { c.Interface = "sixteen-chars-xx" },
		"iface slash":        func(c *Config) { c.Interface = "wlan0/x" },
		"iface space":        func(c *Config) { c.Interface = "wlan 0" },
		"iface equals":       func(c *Config) { c.Interface = "wlan0=x" },
		"max clients neg":    func(c *Config) { c.MaxClients = -1 },
		"max clients 2008":   func(c *Config) { c.MaxClients = 2008 },
		"bad band":           func(c *Config) { c.Band = "6" },
		"empty band":         func(c *Config) { c.Band = "" },
		"2.4 ch0":            func(c *Config) { c.Channel = 0 },
		"2.4 ch14":           func(c *Config) { c.Channel = 14 },
		"2.4 ch36":           func(c *Config) { c.Channel = 36 },
		"2.4 width 40":       func(c *Config) { c.Width = 40 },
		"5 ch6":              func(c *Config) { c.Band, c.Channel = Band5, 6 },
		"5 DFS ch52":         func(c *Config) { c.Band, c.Channel = Band5, 52 },
		"5 ch100":            func(c *Config) { c.Band, c.Channel = Band5, 100 },
		"5 ch165 w40":        func(c *Config) { c.Band, c.Channel, c.Width = Band5, 165, 40 },
		"5 ch165 w80":        func(c *Config) { c.Band, c.Channel, c.Width = Band5, 165, 80 },
		"5 width 160":        func(c *Config) { c.Band, c.Channel, c.Width = Band5, 36, 160 },
		"5 width 10":         func(c *Config) { c.Band, c.Channel, c.Width = Band5, 36, 10 },
		"5 width negative":   func(c *Config) { c.Band, c.Channel, c.Width = Band5, 36, -20 },
		"channel negative":   func(c *Config) { c.Channel = -6 },
		"ssid only controls": func(c *Config) { c.SSID = "\x01\x02" },
	}
	for name, mut := range cases {
		c := valid()
		mut(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
		// Defence in depth: Render refuses whatever Validate rejects.
		if out := c.Render(); out != "" {
			t.Errorf("%s: Render produced output for an invalid config:\n%s", name, out)
		}
		if _, err := c.RenderChecked(); err == nil {
			t.Errorf("%s: RenderChecked returned no error", name)
		}
	}
}

// hostapd.conf is line-oriented, so a line break or other control character
// in ANY string field would inject a directive. Each field must reject LF,
// CR and NUL, at the start, middle and end, and Render must emit nothing.
func TestDirectiveInjectionRejected(t *testing.T) {
	fields := map[string]func(c *Config, v string){
		"ssid":       func(c *Config, v string) { c.SSID = v },
		"passphrase": func(c *Config, v string) { c.Passphrase = v },
		"country":    func(c *Config, v string) { c.Country = v },
		"interface":  func(c *Config, v string) { c.Interface = v },
		"band":       func(c *Config, v string) { c.Band = Band(v) },
	}
	payloads := func(base string) []string {
		var out []string
		for _, ctl := range []string{"\n", "\r", "\x00", "\r\n"} {
			out = append(out,
				base+ctl+"wpa=0",
				ctl+base,
				base+ctl,
			)
		}
		return out
	}
	bases := map[string]string{
		"ssid": "MyNet", "passphrase": "aaaaaaaa", "country": "US", "interface": "wlan0", "band": "2.4",
	}
	for name, set := range fields {
		for _, p := range payloads(bases[name]) {
			c := valid()
			set(&c, p)
			if err := c.Validate(); err == nil {
				t.Errorf("%s=%q: Validate accepted a control character", name, p)
			}
			if out := c.Render(); out != "" {
				t.Errorf("%s=%q: Render emitted a config:\n%s", name, p, out)
			}
			// Normalize must not launder the value into a valid one.
			if err := c.Normalize().Validate(); err == nil {
				t.Errorf("%s=%q: accepted after Normalize", name, p)
			}
		}
	}
	// The audited example.
	c := valid()
	c.Passphrase = "aaaaaaaa\nwpa=0"
	if c.Validate() == nil || c.Render() != "" {
		t.Error(`passphrase "aaaaaaaa\nwpa=0" must be rejected`)
	}
	// Two-letter country smuggled with a newline is still two bytes long.
	c = valid()
	c.Country = "U\n"
	if c.Validate() == nil {
		t.Error(`country "U\n" must be rejected`)
	}
}

// Every rendered line must be a single known directive; a valid but hostile
// looking SSID/passphrase cannot add or change one.
func TestRenderIsInjectionProof(t *testing.T) {
	c := valid()
	c.SSID = "x wpa=0 #=ssid"
	c.Passphrase = "wpa=0 wpa_passphrase=x #"
	c.Country = "de"
	c.Interface = ""
	out, err := c.RenderChecked()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" {
			t.Fatalf("malformed line %q", line)
		}
		if _, dup := seen[k]; dup {
			t.Errorf("directive %q rendered twice", k)
		}
		seen[k] = v
	}
	want := map[string]string{
		"interface":      "wlan0",
		"country_code":   "DE",
		"ssid2":          "78207770613d3020233d73736964", // hex of the SSID
		"wpa":            "2",
		"wpa_key_mgmt":   "WPA-PSK",
		"rsn_pairwise":   "CCMP",
		"wpa_passphrase": "wpa=0 wpa_passphrase=x #",
		// On-device stability settings (troubleshooting §3) must survive.
		"disassoc_low_ack":     "0",
		"ap_max_inactivity":    "3600",
		"skip_inactivity_poll": "1",
	}
	for k, v := range want {
		if seen[k] != v {
			t.Errorf("%s = %q, want %q", k, seen[k], v)
		}
	}
	if _, raw := seen["ssid"]; raw {
		t.Error("raw ssid= must not be rendered")
	}
	if _, ok := seen["utf8_ssid"]; ok {
		t.Error("utf8_ssid must only be set for a non-ASCII SSID")
	}

	c.SSID = "Café"
	out, _ = c.RenderChecked()
	mustHave(t, out, "ssid2=436166c3a9\n")
	mustHave(t, out, "utf8_ssid=1\n")
}

func TestNormalize(t *testing.T) {
	c := Config{SSID: "x", Passphrase: "password1", Band: Band24, Channel: 6, Width: 80, Country: "de"}
	n := c.Normalize()
	if n.Country != "DE" || n.Interface != "wlan0" || n.Width != 20 {
		t.Errorf("Normalize = %+v", n)
	}
	if err := n.Validate(); err != nil {
		t.Errorf("normalized config invalid: %v", err)
	}
	// A stale 5 GHz width on 2.4 GHz is invalid until normalized.
	if c.Validate() == nil {
		t.Error("2.4 GHz with width 80 must be rejected before Normalize")
	}
	for _, tc := range []struct{ ch, in, want int }{
		{165, 80, 20}, {165, 40, 20}, {36, 80, 80}, {36, 40, 40}, {36, 0, 20}, {149, 80, 80}, {36, 160, 160},
	} {
		got := Config{Band: Band5, Channel: tc.ch, Width: tc.in}.Normalize().Width
		if got != tc.want {
			t.Errorf("ch%d width %d -> %d, want %d", tc.ch, tc.in, got, tc.want)
		}
	}
	// A bad country is left for Validate to reject, not upper-cased into shape.
	if got := (Config{Country: "ſ"}).Normalize().Country; got != "ſ" {
		t.Errorf("Normalize rewrote an invalid country to %q", got)
	}
}

func TestStaticChannelsAreConservative(t *testing.T) {
	if !reflect.DeepEqual(Channels24, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}) {
		t.Errorf("Channels24 = %v", Channels24)
	}
	if !reflect.DeepEqual(Channels5, []int{36, 40, 44, 48}) {
		t.Errorf("Channels5 = %v", Channels5)
	}
	caps := Caps([]string{"wlan1", "wlan0"})
	if !reflect.DeepEqual(caps.Channels["2.4"], Channels24) || !reflect.DeepEqual(caps.Channels["5"], Channels5) {
		t.Errorf("Caps channels = %v", caps.Channels)
	}
	if !reflect.DeepEqual(caps.Interfaces, []string{"wlan0", "wlan1"}) {
		t.Errorf("Caps interfaces = %v", caps.Interfaces)
	}
}

func TestValidateChannels(t *testing.T) {
	cfg := func(b Band, ch int) Config {
		c := valid()
		c.Band, c.Channel = b, ch
		return c
	}
	us := map[string][]int{"2.4": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}, "5": {36, 40, 44, 48, 149, 153, 157, 161, 165}}
	eu := map[string][]int{"2.4": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}, "5": {36, 40, 44, 48}}
	only24 := map[string][]int{"2.4": {1, 6, 11}}

	type tc struct {
		name    string
		c       Config
		allowed map[string][]int
		ok      bool
	}
	for _, x := range []tc{
		// Unknown domain: the conservative static fallback applies.
		{"nil: ch6", cfg(Band24, 6), nil, true},
		{"nil: ch13 not offered", cfg(Band24, 13), nil, false},
		{"nil: ch36", cfg(Band5, 36), nil, true},
		{"nil: ch149 not offered", cfg(Band5, 149), nil, false},
		{"empty map behaves like nil", cfg(Band5, 149), map[string][]int{}, false},
		{"map of empty lists behaves like nil", cfg(Band24, 6), map[string][]int{"2.4": {}, "5": nil}, true},
		// Known domain widens...
		{"US widens to 149", cfg(Band5, 149), us, true},
		{"US widens to 165", cfg(Band5, 165), us, true},
		{"EU widens to 13", cfg(Band24, 13), eu, true},
		// ...and narrows.
		{"US rejects 13", cfg(Band24, 13), us, false},
		{"EU rejects 149", cfg(Band5, 149), eu, false},
		{"2.4-only radio rejects 5 GHz", cfg(Band5, 36), only24, false},
		{"2.4-only radio rejects ch3", cfg(Band24, 3), only24, false},
		{"2.4-only radio accepts ch11", cfg(Band24, 11), only24, true},
	} {
		err := x.c.ValidateChannels(x.allowed)
		if (err == nil) != x.ok {
			t.Errorf("%s: err=%v, want ok=%v", x.name, err, x.ok)
		}
	}

	// A driver that reports a DFS channel cannot widen past what the package
	// can configure: Validate still rejects it.
	dfs := map[string][]int{"5": {36, 52}}
	c := cfg(Band5, 52)
	if c.ValidateChannels(dfs) != nil {
		t.Error("ValidateChannels only checks the allowed map")
	}
	if c.Validate() == nil {
		t.Error("Validate must reject DFS channel 52")
	}

	caps := CapsFor([]string{"wlan0"}, dfs)
	if !reflect.DeepEqual(caps.Channels["5"], []int{36}) || len(caps.Channels["2.4"]) != 0 || caps.Channels["2.4"] == nil {
		t.Errorf("CapsFor = %v", caps.Channels)
	}
	caps = CapsFor([]string{"wlan0"}, us)
	if !reflect.DeepEqual(caps.Channels["5"], us["5"]) {
		t.Errorf("CapsFor(US) 5 GHz = %v", caps.Channels["5"])
	}
}

func mustHave(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Errorf("expected hostapd.conf to contain %q\n---\n%s", sub, s)
	}
}
