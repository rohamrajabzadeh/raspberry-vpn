// Package wifi renders hostapd configuration from panel settings and reports
// band/channel capabilities. The actual service control and client
// enumeration go through system.SystemDriver.
package wifi

import (
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Band is the WiFi frequency band.
type Band string

const (
	Band24 Band = "2.4"
	Band5  Band = "5"
)

const (
	// DefaultCountry is the single default regulatory domain for the project
	// (the installer uses the same value).
	DefaultCountry = "US"
	// DefaultInterface is the AP interface used when the config names none.
	DefaultInterface = "wlan0"
	// MaxClientsLimit is hostapd's upper bound for max_num_sta.
	MaxClientsLimit = 2007
)

// Config is the AP configuration the panel edits.
type Config struct {
	Interface  string `json:"interface"`
	SSID       string `json:"ssid"`
	Passphrase string `json:"passphrase"`
	Band       Band   `json:"band"`
	Channel    int    `json:"channel"`
	// Width is the channel width in MHz. 5 GHz: 20, 40, or 80 (wider is
	// faster but shorter-range and, at 80 MHz, sometimes unstable on the Pi's
	// brcmfmac radio). 2.4 GHz: always 20. 0 = default (20).
	Width      int    `json:"width"`
	Hidden     bool   `json:"hidden"`
	Country    string `json:"country"`
	MaxClients int    `json:"max_clients"`
}

// Default returns install-time defaults.
func Default() Config {
	return Config{
		Interface: DefaultInterface, SSID: "ResberryVPN", Band: Band24,
		Channel: 6, Width: 20, Country: DefaultCountry, MaxClients: 32,
	}
}

// Widths5 are the selectable 5 GHz channel widths (MHz).
var Widths5 = []int{20, 40, 80}

// Channels24 is the static 2.4 GHz fallback offered when the regulatory
// domain is unknown: 1–11 are legal for an AP in every country. (12–13 are
// only added when the driver reports them, see ValidateChannels / CapsFor.)
var Channels24 = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}

// Channels5 is the static 5 GHz fallback: UNII-1 (36–48), the only non-DFS
// block allowed nearly everywhere. 149–165 are added only when the driver
// reports them for the current country.
var Channels5 = []int{36, 40, 44, 48}

// supported24 / supported5 are every channel this package knows how to
// configure (what "belongs to the band"). 2.4 GHz channel 14 (Japan, 11b
// only) and the 5 GHz DFS range 52–144 are deliberately absent: DFS needs
// radar detection and is unreliable on the Pi's brcmfmac.
var (
	supported24 = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}
	supported5  = []int{36, 40, 44, 48, 149, 153, 157, 161, 165}
)

// ChannelsFor returns the static fallback channels for a band (the
// conservative list used when the regulatory domain is unknown).
func ChannelsFor(b Band) []int {
	if b == Band5 {
		return Channels5
	}
	return Channels24
}

// SupportedChannels returns every channel of a band this package can
// configure; a regulatory domain can only ever allow a subset of it.
func SupportedChannels(b Band) []int {
	if b == Band5 {
		return append([]int(nil), supported5...)
	}
	return append([]int(nil), supported24...)
}

var ifaceRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

// isCountry reports whether s is two ASCII letters (either case).
func isCountry(s string) bool {
	if len(s) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		if b := s[i] | 0x20; b < 'a' || b > 'z' {
			return false
		}
	}
	return true
}

// Normalize returns the config in canonical form. Call it on user input (and
// on a config loaded from storage) before Validate, and store the result:
//
//   - Country is upper-cased.
//   - An empty Interface becomes DefaultInterface.
//   - Width is made explicit and consistent with the band and channel: 0
//     becomes 20; on 2.4 GHz (where the width is not selectable and the panel
//     may still carry a stale 5 GHz value) it is 20; on 5 GHz a 40/80 MHz
//     request on a channel that cannot do it steps down to the widest width
//     the channel supports (165 has no 40 MHz partner, so it becomes 20).
//
// Nothing else is touched: Normalize never repairs an SSID, passphrase,
// country, interface, band or channel that Validate would reject.
//
// Validate and Render handle a lower-case country and an empty interface
// themselves, so those two keep working without Normalize; the width rules
// do need it.
func (c Config) Normalize() Config {
	if isCountry(c.Country) {
		c.Country = strings.ToUpper(c.Country)
	}
	if c.Interface == "" {
		c.Interface = DefaultInterface
	}
	switch {
	case c.Width == 0 || c.Band == Band24:
		c.Width = 20
	case c.Band == Band5 && (c.Width == 40 || c.Width == 80):
		if _, ok := ht40Direction(c.Channel); !ok {
			c.Width = 20
		} else if _, ok := vht80Center(c.Channel); !ok && c.Width == 80 {
			c.Width = 40
		}
	}
	return c
}

// Validate checks every field that reaches hostapd.conf. It is the guard
// against directive injection: hostapd.conf is line-oriented `key=value`, so
// a line break (or any control character) inside a value would start a new
// directive — a passphrase of "aaaaaaaa\nwpa=0" would open the network.
//
//   - SSID: 1–32 bytes, valid UTF-8, no control characters (< 0x20, 0x7f).
//   - Passphrase: 8–63 printable ASCII characters (0x20–0x7e), per WPA2-PSK.
//   - Country: two letters (compared upper-cased; Render writes upper case).
//   - Interface: ^[a-zA-Z0-9_.-]{1,15}$, or empty for DefaultInterface.
//   - MaxClients: 0 (no limit line) or 1–2007.
//   - Band 2.4 or 5; the channel must belong to the band (2.4 GHz 1–13;
//     5 GHz 36–48 and 149–165); the width must fit the band and channel
//     (2.4 GHz: 20; 5 GHz: 20, 40 if the channel has a 40 MHz partner, 80 if
//     it lies in an 80 MHz block). 0 means 20.
//
// Validate does not know the regulatory domain. Whether the channel is legal
// for the country is ValidateChannels' job; callers accepting user input
// should run both.
func (c Config) Validate() error {
	if n := len(c.SSID); n < 1 || n > 32 {
		return errors.New("SSID must be 1–32 bytes")
	}
	if !utf8.ValidString(c.SSID) {
		return errors.New("SSID must be valid UTF-8")
	}
	if hasControl(c.SSID) {
		return errors.New("SSID must not contain control characters")
	}
	if n := len(c.Passphrase); n < 8 || n > 63 {
		return errors.New("passphrase must be 8–63 characters")
	}
	for i := 0; i < len(c.Passphrase); i++ {
		if b := c.Passphrase[i]; b < 0x20 || b > 0x7e {
			return errors.New("passphrase must contain only printable ASCII characters")
		}
	}
	if !isCountry(c.Country) {
		return errors.New("country must be a 2-letter code")
	}
	if c.Interface != "" && !ifaceRE.MatchString(c.Interface) {
		return errors.New("interface name is invalid")
	}
	if c.MaxClients < 0 || c.MaxClients > MaxClientsLimit {
		return fmt.Errorf("max clients must be between 1 and %d", MaxClientsLimit)
	}
	if c.Band != Band24 && c.Band != Band5 {
		return errors.New("band must be 2.4 or 5")
	}
	if !contains(SupportedChannels(c.Band), c.Channel) {
		return fmt.Errorf("channel %d is not valid for the %s GHz band", c.Channel, c.Band)
	}
	return c.validateWidth()
}

func (c Config) validateWidth() error {
	if c.Band == Band24 {
		if c.Width != 0 && c.Width != 20 {
			return errors.New("width must be 20 MHz on the 2.4 GHz band")
		}
		return nil
	}
	switch c.Width {
	case 0, 20:
		return nil
	case 40:
		if _, ok := ht40Direction(c.Channel); !ok {
			return fmt.Errorf("channel %d does not support 40 MHz width", c.Channel)
		}
		return nil
	case 80:
		if _, ok := ht40Direction(c.Channel); !ok {
			return fmt.Errorf("channel %d does not support 80 MHz width", c.Channel)
		}
		if _, ok := vht80Center(c.Channel); !ok {
			return fmt.Errorf("channel %d does not support 80 MHz width", c.Channel)
		}
		return nil
	}
	return errors.New("width must be 20, 40, or 80 MHz")
}

// ValidateChannels checks the channel against what the regulatory domain
// allows. `allowed` is the driver's AllowedChannels result, keyed "2.4"/"5".
//
//   - allowed nil or empty: the domain is unknown, so the regulatory check is
//     skipped and the conservative static fallback applies instead
//     (ChannelsFor: 2.4 GHz 1–11, 5 GHz 36–48).
//   - allowed non-empty: the channel must be listed for its band. This is
//     what widens the choice to 12–13 or 149–165 where the country permits
//     them, and what narrows it where the country (or the radio: a band with
//     no entry is not available at all) permits less.
//
// It checks only the channel; run Validate as well.
func (c Config) ValidateChannels(allowed map[string][]int) error {
	if !hasChannels(allowed) {
		if !contains(ChannelsFor(c.Band), c.Channel) {
			return fmt.Errorf("channel %d is not available on the %s GHz band (regulatory domain unknown)", c.Channel, c.Band)
		}
		return nil
	}
	if !contains(allowed[string(c.Band)], c.Channel) {
		return fmt.Errorf("channel %d is not allowed on the %s GHz band in the current regulatory domain", c.Channel, c.Band)
	}
	return nil
}

func hasChannels(allowed map[string][]int) bool {
	for _, chs := range allowed {
		if len(chs) > 0 {
			return true
		}
	}
	return false
}

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// Render produces a hostapd.conf from the config.
//
// Render REFUSES an invalid config: if Validate fails it returns the empty
// string and writes nothing of the input. Callers must not write an empty
// result to disk; RenderChecked returns the reason as an error and is the
// better call for new code. (This is defence in depth — handlers validate
// first — so that no path can put an unvalidated value into hostapd.conf.)
func (c Config) Render() string {
	out, err := c.RenderChecked()
	if err != nil {
		return ""
	}
	return out
}

// RenderChecked is Render with the validation error reported.
func (c Config) RenderChecked() (string, error) {
	if err := c.Validate(); err != nil {
		return "", fmt.Errorf("refusing to render hostapd.conf: %w", err)
	}
	c = c.Normalize()

	var b strings.Builder
	fmt.Fprintf(&b, "interface=%s\n", c.Interface)
	b.WriteString("driver=nl80211\n")
	fmt.Fprintf(&b, "country_code=%s\n", c.Country)
	b.WriteString("ieee80211d=1\n")
	// ssid2 with a hex string instead of ssid=<raw>: hostapd decodes the hex
	// itself, so no byte of the SSID is ever interpreted by the config
	// parser (no line breaks, no leading/trailing-space ambiguity).
	fmt.Fprintf(&b, "ssid2=%s\n", hex.EncodeToString([]byte(c.SSID)))
	if !isASCII(c.SSID) {
		b.WriteString("utf8_ssid=1\n")
	}

	if c.Band == Band5 {
		b.WriteString("hw_mode=a\n")
		fmt.Fprintf(&b, "channel=%d\n", c.Channel)
		b.WriteString("ieee80211n=1\nieee80211ac=1\n")
		renderWidth5(&b, c.Channel, c.Width)
	} else {
		// 2.4 GHz stays at 20 MHz — 40 MHz there is discouraged (co-channel
		// interference) and the throughput gain is marginal.
		b.WriteString("hw_mode=g\n")
		fmt.Fprintf(&b, "channel=%d\n", c.Channel)
		b.WriteString("ieee80211n=1\n")
	}
	b.WriteString("wmm_enabled=1\n")
	b.WriteString("macaddr_acl=0\nauth_algs=1\n")
	fmt.Fprintf(&b, "ignore_broadcast_ssid=%d\n", boolInt(c.Hidden))
	b.WriteString("wpa=2\nwpa_key_mgmt=WPA-PSK\nrsn_pairwise=CCMP\n")
	fmt.Fprintf(&b, "wpa_passphrase=%s\n", c.Passphrase)
	if c.MaxClients > 0 {
		fmt.Fprintf(&b, "max_num_sta=%d\n", c.MaxClients)
	}
	// Stability on the Pi's brcmfmac radio (verified on-device): the driver
	// enables radio power-save which makes the AP miss client ACKs; hostapd
	// then disassociates the client after a few seconds. disassoc_low_ack=0
	// stops that, and a long inactivity window + skipped polls avoid the same
	// churn. (Power-save itself is turned off out-of-band via `iw`, see the
	// hostapd power-save drop-in — hostapd.conf can't set it.)
	b.WriteString("disassoc_low_ack=0\n")
	b.WriteString("ap_max_inactivity=3600\n")
	b.WriteString("skip_inactivity_poll=1\n")
	return b.String(), nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// renderWidth5 emits the hostapd HT/VHT directives for the requested 5 GHz
// channel width, computing the HT40 secondary-channel direction and the VHT80
// center from the primary channel. Validate has already rejected widths the
// channel cannot do; the fallbacks below (no 40 MHz partner -> 20, no 80 MHz
// block -> 40) remain only as a safety net.
func renderWidth5(b *strings.Builder, channel, width int) {
	if width == 0 {
		width = 20
	}
	if width < 40 {
		b.WriteString("vht_oper_chwidth=0\n")
		return
	}
	ht, ok := ht40Direction(channel)
	if !ok {
		// no 40 MHz partner → stay at 20
		b.WriteString("vht_oper_chwidth=0\n")
		return
	}
	fmt.Fprintf(b, "ht_capab=%s[SHORT-GI-20][SHORT-GI-40]\n", ht)
	if width >= 80 {
		if center, ok := vht80Center(channel); ok {
			b.WriteString("vht_oper_chwidth=1\n")
			fmt.Fprintf(b, "vht_oper_centr_freq_seg0_idx=%d\n", center)
			return
		}
		// no 80 MHz block → fall back to 40
	}
	b.WriteString("vht_oper_chwidth=0\n") // 40 MHz (HT40, VHT chwidth 0)
}

// ht40Direction returns the HT40 capability string for a primary channel:
// "+" when the 40 MHz secondary sits above it, "-" when below.
func ht40Direction(channel int) (string, bool) {
	plus := map[int]bool{36: true, 44: true, 52: true, 60: true, 100: true, 108: true, 116: true, 124: true, 132: true, 140: true, 149: true, 157: true}
	minus := map[int]bool{40: true, 48: true, 56: true, 64: true, 104: true, 112: true, 120: true, 128: true, 136: true, 144: true, 153: true, 161: true}
	switch {
	case plus[channel]:
		return "[HT40+]", true
	case minus[channel]:
		return "[HT40-]", true
	}
	return "", false
}

// vht80Center returns the VHT80 center-frequency segment index for a primary
// channel (the middle of its four-channel 80 MHz block).
func vht80Center(channel int) (int, bool) {
	blocks := [][]int{
		{36, 40, 44, 48}, {52, 56, 60, 64}, {100, 104, 108, 112},
		{116, 120, 124, 128}, {132, 136, 140, 144}, {149, 153, 157, 161},
	}
	for _, blk := range blocks {
		for _, ch := range blk {
			if ch == channel {
				return blk[0] + 6, true // 36→42, 52→58, 149→155
			}
		}
	}
	return 0, false
}

// Capabilities describes what the current interface + country allow, for the
// panel's band/channel selectors.
type Capabilities struct {
	Interfaces []string         `json:"interfaces"`
	Channels   map[string][]int `json:"channels"` // "2.4" -> [...], "5" -> [...]
	Widths5    []int            `json:"widths_5"` // selectable 5 GHz widths (MHz)
}

// Caps builds a Capabilities from the list of AP-capable interface names,
// offering the conservative static channel lists (regulatory domain unknown).
func Caps(apInterfaces []string) Capabilities {
	return CapsFor(apInterfaces, nil)
}

// CapsFor is Caps with the driver's AllowedChannels result: when `allowed`
// is non-empty the channel lists are the allowed channels this package can
// configure (so they agree with ValidateChannels); otherwise the static
// fallback. Both band keys are always present; a band the radio lacks gets
// an empty list.
func CapsFor(apInterfaces []string, allowed map[string][]int) Capabilities {
	ifs := append([]string{}, apInterfaces...)
	sort.Strings(ifs)
	chans := map[string][]int{}
	for _, b := range []Band{Band24, Band5} {
		list := []int{}
		if hasChannels(allowed) {
			for _, ch := range SupportedChannels(b) {
				if contains(allowed[string(b)], ch) {
					list = append(list, ch)
				}
			}
		} else {
			list = append(list, ChannelsFor(b)...)
		}
		chans[string(b)] = list
	}
	return Capabilities{Interfaces: ifs, Channels: chans, Widths5: append([]int{}, Widths5...)}
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
