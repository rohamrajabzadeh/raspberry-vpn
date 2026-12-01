package subs

import (
	"fmt"
	"strings"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// parseShadowsocks handles both share forms in the wild:
//
//	A (SIP002):  ss://base64(method:pass)@host:port#name
//	             ss://method:pass@host:port#name   (SS2022, percent-encoded userinfo)
//	B (legacy):  ss://base64(method:pass@host:port)#name
func parseShadowsocks(rest string) (*model.ServerProfile, error) {
	body, name := cutFragment(rest)

	var (
		l   *link
		err error
	)
	if strings.Contains(body, "@") {
		l, err = splitLink(rest, false)
	} else {
		// Legacy form B: everything before an optional query is base64. Once
		// decoded the password is raw (it may hold '@', '/', '?', '#' or '%'),
		// so the last '@' is the separator and nothing is percent-decoded.
		blob, query, _ := strings.Cut(body, "?")
		if strings.Contains(query, "plugin=") {
			return nil, fmt.Errorf("obfs plugins are not supported")
		}
		decoded, derr := decodeBase64Loose(blob)
		if derr != nil {
			return nil, fmt.Errorf("legacy form is not base64: %w", derr)
		}
		return legacyShadowsocks(string(decoded), name)
	}
	if err != nil {
		return nil, err
	}
	if l.query.Get("plugin") != "" {
		return nil, fmt.Errorf("obfs plugins are not supported")
	}
	if l.port == 0 {
		return nil, fmt.Errorf("missing port")
	}

	method, pass, ok := strings.Cut(l.user, ":")
	if ok {
		method, pass = unescape(method), unescape(pass)
	} else {
		// SIP002 form A with base64 userinfo.
		decoded, derr := decodeBase64Loose(unescape(l.user))
		if derr != nil {
			return nil, fmt.Errorf("userinfo is neither method:pass nor base64: %w", derr)
		}
		method, pass, ok = strings.Cut(string(decoded), ":")
		if !ok {
			return nil, fmt.Errorf("decoded userinfo missing method:pass")
		}
	}
	return shadowsocksProfile(l.host, l.port, method, pass, name), nil
}

func legacyShadowsocks(decoded, name string) (*model.ServerProfile, error) {
	at := strings.LastIndexByte(decoded, '@')
	if at < 0 {
		return nil, fmt.Errorf("decoded legacy form missing @host:port")
	}
	host, port, err := parseHostPort(decoded[at+1:])
	if err != nil {
		return nil, err
	}
	if port == 0 {
		return nil, fmt.Errorf("missing port")
	}
	method, pass, ok := strings.Cut(decoded[:at], ":")
	if !ok {
		return nil, fmt.Errorf("decoded userinfo missing method:pass")
	}
	return shadowsocksProfile(host, port, method, pass, name), nil
}

func shadowsocksProfile(host string, port int, method, pass, name string) *model.ServerProfile {
	return &model.ServerProfile{
		Protocol:  model.ProtocolShadowsocks,
		Server:    host,
		Port:      port,
		Method:    strings.ToLower(method),
		Password:  pass,
		Name:      name,
		Transport: model.Transport{Type: "tcp"},
	}
}
