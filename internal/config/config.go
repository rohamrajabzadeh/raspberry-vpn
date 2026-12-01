// Package config loads and persists the resberryd static configuration
// (/etc/resberry/config.yaml). Dynamic state lives in the SQLite store; this
// file holds only what must exist before the DB is open: listen port, admin
// credentials hash, and the generated secrets.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"
)

// DefaultPath is where the installer writes the config on the Pi.
const DefaultPath = "/etc/resberry/config.yaml"

// Config is the on-disk static configuration.
type Config struct {
	PanelPort     int    `yaml:"panel_port"`
	AdminUser     string `yaml:"admin_user"`
	AdminPassHash string `yaml:"admin_pass_argon2"`
	JWTSecret     string `yaml:"jwt_secret"`
	ClashSecret   string `yaml:"clash_api_secret"`
	PanelTLS      bool   `yaml:"panel_tls"` // serve the panel over self-signed HTTPS
	// PanelHosts lists extra hostnames the panel may be reached by (a DNS name
	// you gave the gateway). IP addresses, localhost and the device hostname
	// are always accepted; anything else is refused to stop DNS rebinding.
	PanelHosts []string `yaml:"panel_hosts,omitempty"`
	// SessionEpoch is embedded in every session token. Bumping it (logout,
	// password change, reset-password) invalidates all issued tokens.
	SessionEpoch int64   `yaml:"session_epoch"`
	Network      Network `yaml:"network"`
	Paths        Paths   `yaml:"paths"`

	// InitialWiFi seeds the WiFi config on first run (before the DB exists).
	// After first boot the DB is authoritative and this is ignored.
	InitialWiFi *InitialWiFi `yaml:"initial_wifi,omitempty"`

	// SourcePath is the file this config was loaded from; not serialized. Used
	// to save changes (e.g. password) back to the same location.
	SourcePath string `yaml:"-"`
}

// Network describes the gateway topology. The installer fills it in after
// checking the chosen subnet does not collide with the upstream network.
type Network struct {
	// APInterface broadcasts the access point (default wlan0).
	APInterface string `yaml:"ap_interface"`
	// APAddress is the gateway's own address on the AP with the client
	// subnet's prefix, e.g. 192.168.50.1/24.
	APAddress string `yaml:"ap_address"`
	// WANInterface is the wired uplink. Empty means "follow the default
	// route", which is right unless the device has several uplinks.
	WANInterface string `yaml:"wan_interface,omitempty"`
}

// Network defaults, shared with the installer templates.
const (
	DefaultAPInterface = "wlan0"
	DefaultAPAddress   = "192.168.50.1/24"
)

var ifaceRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

// APPrefix parses Network.APAddress. Validate guarantees it succeeds on a
// loaded config.
func (c *Config) APPrefix() netip.Prefix {
	p, err := netip.ParsePrefix(c.Network.APAddress)
	if err != nil {
		p = netip.MustParsePrefix(DefaultAPAddress)
	}
	return p
}

// APIP is the gateway's address on the access point (where client DNS is served).
func (c *Config) APIP() string { return c.APPrefix().Addr().String() }

// ClientCIDR is the WiFi client subnet, e.g. 192.168.50.0/24.
func (c *Config) ClientCIDR() string { return c.APPrefix().Masked().String() }

// InitialWiFi holds the AP settings chosen at install time.
type InitialWiFi struct {
	SSID       string `yaml:"ssid"`
	Passphrase string `yaml:"passphrase"`
	Country    string `yaml:"country"`
	Band       string `yaml:"band"`
	Channel    int    `yaml:"channel"`
}

// Paths locates binaries and state directories. Zero values fall back to the
// production defaults; dev/mock runs override them (see Dev).
type Paths struct {
	SingboxBin  string `yaml:"singbox_bin"`
	XrayBin     string `yaml:"xray_bin"`
	DataDir     string `yaml:"data_dir"` // /var/lib/resberry
	SingboxConf string `yaml:"singbox_conf"`
	XrayConf    string `yaml:"xray_conf"`
	DBPath      string `yaml:"db_path"`
}

// Default returns a config with production paths and a random set of secrets.
// The caller must still set PanelPort, AdminUser and AdminPassHash.
func Default() *Config {
	return &Config{
		PanelPort:   4000,
		JWTSecret:   MustRandomSecret(),
		ClashSecret: MustRandomSecret(),
		Network:     Network{APInterface: DefaultAPInterface, APAddress: DefaultAPAddress},
		Paths: Paths{
			SingboxBin:  "/usr/local/bin/sing-box",
			XrayBin:     "/usr/local/bin/xray",
			DataDir:     "/var/lib/resberry",
			SingboxConf: "/var/lib/resberry/sing-box.json",
			XrayConf:    "/var/lib/resberry/xray.json",
			DBPath:      "/var/lib/resberry/resberry.db",
		},
	}
}

// Load reads and validates the config at path.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	c.SourcePath = path
	return &c, nil
}

// Save validates the config and writes it atomically with 0600 permissions
// (it contains secrets and the password hash). Refusing an invalid config
// here keeps a bad flag from producing a file the daemon cannot load.
func (c *Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	// A unique temp name: two saves (password change + logout) may overlap.
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) applyDefaults() {
	d := Default().Paths
	p := &c.Paths
	if p.SingboxBin == "" {
		p.SingboxBin = d.SingboxBin
	}
	if p.XrayBin == "" {
		p.XrayBin = d.XrayBin
	}
	if p.DataDir == "" {
		p.DataDir = d.DataDir
	}
	if p.SingboxConf == "" {
		p.SingboxConf = filepath.Join(p.DataDir, "sing-box.json")
	}
	if p.XrayConf == "" {
		p.XrayConf = filepath.Join(p.DataDir, "xray.json")
	}
	if p.DBPath == "" {
		p.DBPath = filepath.Join(p.DataDir, "resberry.db")
	}
	if c.PanelPort == 0 {
		c.PanelPort = 4000
	}
	if c.Network.APInterface == "" {
		c.Network.APInterface = DefaultAPInterface
	}
	if c.Network.APAddress == "" {
		c.Network.APAddress = DefaultAPAddress
	}
}

// Validate checks that required fields are present and sane.
func (c *Config) Validate() error {
	if c.PanelPort < 1 || c.PanelPort > 65535 {
		return fmt.Errorf("panel_port %d out of range", c.PanelPort)
	}
	if c.AdminUser == "" {
		return fmt.Errorf("admin_user is empty")
	}
	if c.AdminPassHash == "" {
		return fmt.Errorf("admin_pass_argon2 is empty")
	}
	if len(c.JWTSecret) < 16 {
		return fmt.Errorf("jwt_secret too short")
	}
	if len(c.ClashSecret) < 16 {
		return fmt.Errorf("clash_api_secret too short")
	}
	if !ifaceRe.MatchString(c.Network.APInterface) {
		return fmt.Errorf("network.ap_interface %q is not a valid interface name", c.Network.APInterface)
	}
	if c.Network.WANInterface != "" && !ifaceRe.MatchString(c.Network.WANInterface) {
		return fmt.Errorf("network.wan_interface %q is not a valid interface name", c.Network.WANInterface)
	}
	ap, err := netip.ParsePrefix(c.Network.APAddress)
	if err != nil || !ap.Addr().Is4() {
		return fmt.Errorf("network.ap_address %q must be an IPv4 address with a prefix, e.g. %s", c.Network.APAddress, DefaultAPAddress)
	}
	if ap.Bits() < 16 || ap.Bits() > 29 {
		return fmt.Errorf("network.ap_address prefix /%d must be between /16 and /29", ap.Bits())
	}
	if ap.Addr() == ap.Masked().Addr() {
		return fmt.Errorf("network.ap_address %q is the network address; give the gateway's own address", c.Network.APAddress)
	}
	return nil
}

// MustRandomSecret returns a 32-byte hex secret, panicking only if the OS
// RNG fails (which is unrecoverable).
func MustRandomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("resberry: system RNG unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
