// Command resberryd is the Resberry VPN daemon and its command-line tools.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "parse":
		err = cmdParse(os.Args[2:])
	case "render":
		err = cmdRender(os.Args[2:])
	case "version", "--version", "-v":
		cmdVersion()
	case "serve":
		err = cmdServe(os.Args[2:])
	case "add-link":
		err = cmdAddLink(os.Args[2:])
	case "reset-password":
		err = cmdResetPassword(os.Args[2:])
	case "healthcheck":
		err = cmdHealthcheck(os.Args[2:])
	case "init-config":
		err = cmdInitConfig(os.Args[2:])
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `resberryd — Resberry VPN daemon and CLI

Usage:
  resberryd serve [--config PATH]        Run the daemon and panel
  resberryd init-config --user NAME ...  Write the config file (used by the installer)
  resberryd reset-password --password-stdin [--config PATH]
                                         Set a new admin password and sign out all sessions
  resberryd add-link <share-link> [--config PATH]
                                         Add one server to the database
  resberryd healthcheck [--config PATH]  Exit 0 if the local panel answers
  resberryd parse <share-link>           Parse one share link and print the profile
  resberryd render [--links FILE]        Render engine configs from links (stdin if no file)
  resberryd version                      Print version info

Secrets are read from the environment (RESBERRY_ADMIN_PASS, RESBERRY_WIFI_PASS)
or stdin, never from arguments. Development: RESBERRY_MOCK=1 resberryd serve
runs the panel against a fake device on 127.0.0.1.
`)
}

func cmdVersion() {
	fmt.Printf("resberryd %s (commit %s)\n", version.Version, version.Commit)
	fmt.Printf("  sing-box: %s\n  xray:     %s\n", version.SingboxVersion, version.XrayVersion)
}

func cmdParse(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: resberryd parse <share-link>")
	}
	p, err := subs.ParseLink(args[0])
	if err != nil {
		return err
	}
	out, _ := json.MarshalIndent(p, "", "  ")
	fmt.Println(string(out))
	fmt.Fprintf(os.Stderr, "engine: %s\n", core.EngineFor(p))
	return nil
}

func cmdRender(args []string) error {
	var linksFile string
	for i := 0; i < len(args); i++ {
		if args[i] == "--links" && i+1 < len(args) {
			linksFile = args[i+1]
			i++
		}
	}

	var blob string
	if linksFile != "" {
		b, err := os.ReadFile(linksFile)
		if err != nil {
			return err
		}
		blob = string(b)
	} else {
		b, err := os.ReadFile("/dev/stdin")
		if err != nil {
			return fmt.Errorf("reading links from stdin: %w", err)
		}
		blob = string(b)
	}

	res := subs.ParseBlob(blob)
	fmt.Fprintf(os.Stderr, "parsed %d/%d links\n", res.Imported, res.Total)
	for _, e := range res.Errors {
		fmt.Fprintf(os.Stderr, "  skipped: %s\n", e)
	}
	if len(res.Servers) == 0 {
		return fmt.Errorf("no servers parsed")
	}

	in := &core.RenderInput{
		Servers:     res.Servers,
		Selected:    res.Servers[0].Tag(),
		DNS:         core.DefaultDNSProfile(),
		ClashSecret: "DEMO-SECRET",
	}

	sb, err := core.RenderSingbox(in)
	if err != nil {
		return fmt.Errorf("render sing-box: %w", err)
	}
	xr, err := core.RenderXray(in)
	if err != nil {
		return fmt.Errorf("render xray: %w", err)
	}

	fmt.Println("=== sing-box.json ===")
	fmt.Println(string(sb))
	fmt.Println("\n=== xray.json ===")
	if xr == nil {
		fmt.Println("(no Xray-engine servers)")
	} else {
		fmt.Println(string(xr))
	}

	summarize(res.Servers)
	return nil
}

func summarize(servers []*model.ServerProfile) {
	fmt.Fprintln(os.Stderr, "\nservers:")
	for _, s := range servers {
		fmt.Fprintf(os.Stderr, "  %-24s %-11s %-6s %s:%d\n",
			trunc(s.Name, 24), s.Protocol, core.EngineFor(s), s.Server, s.Port)
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
