package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/config"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/wifi"
)

// cmdInitConfig writes /etc/resberry/config.yaml at install time: it hashes
// the admin password and generates the session and engine secrets. It refuses
// to overwrite an existing file unless --force is given, so re-running the
// installer never resets a working gateway.
//
// Secrets come from the environment (RESBERRY_ADMIN_PASS, RESBERRY_WIFI_PASS),
// not from flags: command-line arguments are visible in the process list.
func cmdInitConfig(args []string) error {
	fs := map[string]string{}
	force, tls := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--force":
			force = true
			continue
		case "--tls":
			tls = true
			continue
		}
		if len(a) > 2 && a[:2] == "--" && i+1 < len(args) {
			fs[a[2:]] = args[i+1]
			i++
			continue
		}
		return fmt.Errorf("unexpected argument %q", a)
	}

	path := orElse(fs["config"], config.DefaultPath)
	if _, err := os.Stat(path); err == nil && !force {
		return fmt.Errorf("%s already exists (use --force to overwrite)", path)
	}
	user := fs["user"]
	pass := os.Getenv("RESBERRY_ADMIN_PASS")
	if user == "" || len(user) > 64 {
		return errors.New("--user is required (at most 64 characters)")
	}
	if len(pass) < auth.MinPasswordLen || len(pass) > auth.MaxPasswordLen {
		return fmt.Errorf("RESBERRY_ADMIN_PASS must be set to a password of %d to %d characters",
			auth.MinPasswordLen, auth.MaxPasswordLen)
	}

	hash, err := auth.HashPassword(pass)
	if err != nil {
		return err
	}

	c := config.Default()
	c.AdminUser = user
	c.AdminPassHash = hash
	c.PanelTLS = tls
	if p := fs["port"]; p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return fmt.Errorf("--port %q is not a number", p)
		}
		c.PanelPort = n
	}
	if v := fs["ap-interface"]; v != "" {
		c.Network.APInterface = v
	}
	if v := fs["ap-address"]; v != "" {
		c.Network.APAddress = v
	}
	if v := fs["wan-interface"]; v != "" {
		c.Network.WANInterface = v
	}
	if d := fs["data-dir"]; d != "" {
		// Re-derive the state-file paths from the chosen data dir (Default()
		// points them at /var/lib/resberry).
		c.Paths.DataDir = d
		c.Paths.DBPath = filepath.Join(d, "resberry.db")
		c.Paths.SingboxConf = filepath.Join(d, "sing-box.json")
		c.Paths.XrayConf = filepath.Join(d, "xray.json")
	}
	if b := fs["singbox-bin"]; b != "" {
		c.Paths.SingboxBin = b
	}
	if b := fs["xray-bin"]; b != "" {
		c.Paths.XrayBin = b
	}

	// Initial WiFi seed (optional). Validated with the same rules the panel
	// uses, so the access point cannot be left with settings hostapd rejects.
	if fs["ssid"] != "" {
		w := wifi.Default()
		w.Interface = c.Network.APInterface
		w.SSID = fs["ssid"]
		w.Passphrase = os.Getenv("RESBERRY_WIFI_PASS")
		w.Country = orElse(fs["country"], wifi.DefaultCountry)
		w.Band = wifi.Band(orElse(fs["band"], string(w.Band)))
		if ch := fs["channel"]; ch != "" {
			n, err := strconv.Atoi(ch)
			if err != nil {
				return fmt.Errorf("--channel %q is not a number", ch)
			}
			w.Channel = n
		} else if w.Band == wifi.Band("5") {
			w.Channel = 36
		}
		w = w.Normalize()
		if err := w.Validate(); err != nil {
			return fmt.Errorf("WiFi settings: %w", err)
		}
		c.InitialWiFi = &config.InitialWiFi{
			SSID:       w.SSID,
			Passphrase: w.Passphrase,
			Country:    w.Country,
			Band:       string(w.Band),
			Channel:    w.Channel,
		}
	}

	if err := c.Save(path); err != nil { // Save validates
		return err
	}
	fmt.Printf("wrote %s (admin=%s, port=%d, ap=%s %s)\n", path, c.AdminUser, c.PanelPort,
		c.Network.APInterface, c.Network.APAddress)
	return nil
}

func orElse(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
