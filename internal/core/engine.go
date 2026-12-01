// Package core renders engine configs and supervises the sing-box + Xray
// child processes.
package core

import "github.com/rohamrajabzadeh/raspberry-vpn/internal/model"

// EngineFor decides which core runs a server's outbound.
// The rule is deliberately small: sing-box handles everything it natively
// supports; Xray covers the gaps (currently xhttp). A user override on the
// profile wins only where the chosen renderer can actually express the
// server — otherwise it is ignored rather than rendered into a broken config.
func EngineFor(p *model.ServerProfile) model.Engine {
	switch p.Protocol {
	case model.ProtocolShadowsocks, model.ProtocolHysteria2, model.ProtocolTUIC, model.ProtocolSOCKS:
		// Only the sing-box renderer covers these (and a plain SOCKS5
		// upstream is never worth bridging through a second process).
		return model.EngineSingbox
	}
	if requiresXray(p) {
		return model.EngineXray
	}
	if p.Engine == model.EngineXray {
		return model.EngineXray
	}
	return model.EngineSingbox
}

func requiresXray(p *model.ServerProfile) bool {
	// sing-box has no xhttp transport; route those through Xray.
	return p.Transport.Type == "xhttp"
}
