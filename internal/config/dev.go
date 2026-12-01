package config

import (
	"os"
	"path/filepath"
)

// Dev returns a config suitable for running resberryd on the dev machine
// (macOS) in mock mode: state under a local directory, engine binaries from
// .tools if present, and throwaway credentials. Used by `resberryd serve`
// when RESBERRY_MOCK=1 and no config file exists.
func Dev(dataDir string) *Config {
	c := &Config{
		PanelPort:   4000,
		AdminUser:   "admin",
		JWTSecret:   MustRandomSecret(),
		ClashSecret: MustRandomSecret(),
		Network:     Network{APInterface: DefaultAPInterface, APAddress: DefaultAPAddress},
		Paths: Paths{
			DataDir:     dataDir,
			SingboxConf: filepath.Join(dataDir, "sing-box.json"),
			XrayConf:    filepath.Join(dataDir, "xray.json"),
			DBPath:      filepath.Join(dataDir, "resberry.db"),
		},
	}
	// Prefer engine binaries from the repo .tools dir if they exist.
	if tools := findToolsDir(); tools != "" {
		c.Paths.SingboxBin = filepath.Join(tools, "sing-box")
		c.Paths.XrayBin = filepath.Join(tools, "xray")
	}
	return c
}

// findToolsDir walks up from the working directory looking for a `.tools`
// directory containing the engine binaries.
func findToolsDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for i := 0; i < 6; i++ {
		cand := filepath.Join(dir, ".tools")
		if fi, err := os.Stat(filepath.Join(cand, "sing-box")); err == nil && !fi.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}
