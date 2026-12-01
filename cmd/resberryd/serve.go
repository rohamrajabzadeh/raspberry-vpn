package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/api"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/config"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/netmgr"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/sysmon"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/system"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/version"
)

// cmdServe runs the daemon: HTTP panel/API + engine supervision + workers.
func cmdServe(args []string) error {
	configPath := config.DefaultPath
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
			i++
		}
	}
	// systemd's journal adds timestamps; keep the lines clean.
	log.SetFlags(0)

	mock := os.Getenv("RESBERRY_MOCK") == "1"
	cfg, devFallback, err := loadOrDevConfig(configPath, mock)
	if err != nil {
		return err
	}
	if mock && !devFallback && runtime.GOOS == "linux" {
		log.Print("WARNING: RESBERRY_MOCK=1 with a real config: the mock driver is in use, so NO firewall, routing or kill switch is applied")
	}

	// State holds server credentials and the WiFi passphrase: owner-only.
	if err := os.MkdirAll(cfg.Paths.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	st, err := store.Open(cfg.Paths.DBPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	drv := system.New()
	ctrl := chooseController(cfg, drv)

	// The uplink is whatever carries the default route unless pinned in the
	// config; interface names differ between boards and OS releases.
	wan := cfg.Network.WANInterface
	if wan == "" {
		if detected, err := drv.DefaultRouteInterface(); err == nil {
			wan = detected
		} else {
			log.Printf("net: could not detect the uplink interface (%v); using %s", err, netmgr.DefaultWAN)
			wan = netmgr.DefaultWAN
		}
	}
	if wan == cfg.Network.APInterface {
		return fmt.Errorf("the uplink and the access point are both %s; the gateway needs a wired uplink", wan)
	}

	// netmgr owns gateway forwarding/routing/firewall. On the mock driver
	// (dev on macOS) all its operations are no-ops.
	nm, err := netmgr.NewChecked(drv, netmgr.Config{
		ClientCIDR: cfg.ClientCIDR(),
		APIface:    cfg.Network.APInterface,
		WANIface:   wan,
		KillSwitch: true, // until the stored setting is applied
	})
	if err != nil {
		return fmt.Errorf("network config: %w", err)
	}

	mon := sysmon.New(drv, st)
	mon.SetInterfaces(wan, netmgr.DefaultTun)
	srv := api.New(cfg, st, ctrl, mon, drv, nm)
	srv.SetWANInterface(wan)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv.SetBaseContext(ctx)

	// Firewall and kill switch first, then the engines: there must be no
	// moment where the access point forwards traffic unfiltered.
	srv.StartNetworking(ctx)
	if err := srv.ApplyInitial(); err != nil {
		// In mock mode this always succeeds; on the Pi a bad or empty config
		// must not stop the panel from coming up so it can be fixed there.
		log.Printf("engine: initial apply failed: %v", err)
	}

	go mon.Run(ctx)
	srv.StartWorkers(ctx)

	// The dev fallback has throwaway credentials; never expose it to the LAN.
	host := ""
	if devFallback {
		host = "127.0.0.1"
	}
	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(host, strconv.Itoa(cfg.PanelPort)),
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		// Bounds a slow request body. There is deliberately no WriteTimeout:
		// it would cut the WebSockets and the long-running apply responses.
		ReadTimeout:    30 * time.Second,
		IdleTimeout:    90 * time.Second,
		MaxHeaderBytes: 32 << 10,
		TLSConfig:      &tls.Config{MinVersion: tls.VersionTLS12},
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		ctrl.Stop()
	}()

	scheme := "http"
	certFile, keyFile := "", ""
	if cfg.PanelTLS {
		certFile = filepath.Join(cfg.Paths.DataDir, "panel.crt")
		keyFile = filepath.Join(cfg.Paths.DataDir, "panel.key")
		if _, err := config.EnsureSelfSignedCert(certFile, keyFile, localIPs()); err != nil {
			return fmt.Errorf("generate panel TLS cert: %w", err)
		}
		scheme = "https"
	}

	log.Printf("resberryd %s listening on %s://%s (driver=%s, ap=%s, uplink=%s, admin=%s)",
		version.Version, scheme, httpSrv.Addr, drv.Kind(), cfg.Network.APInterface, wan, cfg.AdminUser)
	if devFallback {
		log.Printf("dev mode: state in %s, sign in with admin / %s", cfg.Paths.DataDir, devPassword)
	}

	var serveErr error
	if cfg.PanelTLS {
		serveErr = httpSrv.ListenAndServeTLS(certFile, keyFile)
	} else {
		serveErr = httpSrv.ListenAndServe()
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

// localIPs returns this host's non-loopback IPv4 addresses, so the panel's
// self-signed cert is valid when reached by LAN IP.
func localIPs() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil && !ipnet.IP.IsLoopback() {
			out = append(out, ipnet.IP.String())
		}
	}
	return out
}

// devPassword is the dev-fallback login. It is only ever reachable on
// 127.0.0.1 (see cmdServe).
const devPassword = "admin-dev-only"

// loadOrDevConfig loads the config file, or synthesizes a dev config in mock
// mode when none exists (so `RESBERRY_MOCK=1 resberryd serve` just works).
// devFallback reports that the synthesized config is in use.
func loadOrDevConfig(path string, mock bool) (cfg *config.Config, devFallback bool, err error) {
	cfg, err = config.Load(path)
	if err == nil {
		return cfg, false, nil
	}
	if !mock || !os.IsNotExist(err) {
		return nil, false, fmt.Errorf("load config %s: %w", path, err)
	}
	// Dev fallback: throwaway state under ./.dev. Secrets are regenerated on
	// each start, so sessions do not survive a restart.
	dev := config.Dev(filepath.Join(".dev"))
	hash, herr := auth.HashPassword(devPassword)
	if herr != nil {
		return nil, false, herr
	}
	dev.AdminPassHash = hash
	dev.SourcePath = filepath.Join(dev.Paths.DataDir, "config.yaml")
	return dev, true, nil
}

// chooseController returns the real engine Manager on Linux hardware, or a
// MockController elsewhere / in mock mode.
func chooseController(cfg *config.Config, drv system.SystemDriver) core.Controller {
	if drv.Kind() == "mock" {
		return core.NewMockController()
	}
	return core.NewManager(core.Paths{
		SingboxBin:  cfg.Paths.SingboxBin,
		XrayBin:     cfg.Paths.XrayBin,
		SingboxConf: cfg.Paths.SingboxConf,
		XrayConf:    cfg.Paths.XrayConf,
	}, cfg.ClashSecret)
}

// readSecret returns a secret from, in order: the named environment
// variable, or the first line of stdin when fromStdin is set. Secrets are
// not accepted as command-line arguments, which any local user can read
// from the process list.
func readSecret(env string, fromStdin bool) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	if !fromStdin {
		return "", nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read secret from stdin: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// cmdResetPassword sets a new admin password in the config file and revokes
// every existing session. The running daemon holds the old values in memory,
// so it must be restarted for the change to take effect.
func cmdResetPassword(args []string) error {
	configPath := config.DefaultPath
	stdin := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--config":
			if i+1 < len(args) {
				configPath = args[i+1]
				i++
			}
		case "--password-stdin":
			stdin = true
		}
	}
	newPass, err := readSecret("RESBERRY_ADMIN_PASS", stdin)
	if err != nil {
		return err
	}
	if len(newPass) < auth.MinPasswordLen || len(newPass) > auth.MaxPasswordLen {
		return fmt.Errorf("usage: resberryd reset-password --password-stdin [--config path]\n"+
			"  the password (%d to %d characters) is read from stdin or the RESBERRY_ADMIN_PASS variable",
			auth.MinPasswordLen, auth.MaxPasswordLen)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(newPass)
	if err != nil {
		return err
	}
	cfg.AdminPassHash = hash
	cfg.SessionEpoch = time.Now().UnixNano() // sign out every session
	if err := cfg.Save(configPath); err != nil {
		return err
	}
	fmt.Println("admin password updated; restart the service to apply it: systemctl restart resberryd")
	return nil
}

// cmdHealthcheck asks the local daemon whether it is serving. Exit status 0
// means healthy; the installer uses it instead of depending on curl.
func cmdHealthcheck(args []string) error {
	configPath := config.DefaultPath
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
			i++
		}
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	scheme := "http"
	if cfg.PanelTLS {
		scheme = "https"
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		// The panel's certificate is self-signed; this only talks to localhost.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	resp, err := client.Get(fmt.Sprintf("%s://127.0.0.1:%d/api/v1/healthz", scheme, cfg.PanelPort))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("panel answered HTTP %d", resp.StatusCode)
	}
	fmt.Println("ok")
	return nil
}

// cmdAddLink parses one share link and stores it as an enabled server. The
// running daemon picks it up on its next restart.
func cmdAddLink(args []string) error {
	configPath := config.DefaultPath
	var link string
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			configPath = args[i+1]
			i++
			continue
		}
		link = args[i]
	}
	if link == "" {
		return errors.New("usage: resberryd add-link <share-link> [--config path]")
	}
	p, err := subs.ParseLink(link)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Paths.DBPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()
	if err := st.UpsertServer(&store.Server{Profile: p, Enabled: true}); err != nil {
		return err
	}
	fmt.Printf("added %s (%s %s:%d) id=%s\nrestart the service to load it: systemctl restart resberryd\n", p.Name, p.Protocol, p.Server, p.Port, p.ID)
	return nil
}
