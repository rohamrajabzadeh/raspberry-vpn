package subs

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// vmessJSON is the v2rayN share format: vmess://base64({...}).
// Numeric fields arrive as either strings or numbers depending on the
// generator, hence flexInt/flexString.
type vmessJSON struct {
	V    flexString `json:"v"`
	PS   string     `json:"ps"`
	Add  string     `json:"add"`
	Port flexInt    `json:"port"`
	ID   string     `json:"id"`
	Aid  flexInt    `json:"aid"`
	Scy  string     `json:"scy"`
	Net  string     `json:"net"`
	Type string     `json:"type"` // header obfuscation type; "none" or "http"
	Host string     `json:"host"`
	Path string     `json:"path"`
	TLS  string     `json:"tls"`
	SNI  string     `json:"sni"`
	ALPN string     `json:"alpn"`
	FP   string     `json:"fp"`
}

func parseVMess(payload string) (*model.ServerProfile, error) {
	decoded, err := decodeBase64Loose(payload)
	if err != nil {
		return nil, fmt.Errorf("payload is not base64: %w", err)
	}
	var v vmessJSON
	if err := json.Unmarshal(decoded, &v); err != nil {
		return nil, fmt.Errorf("payload is not v2rayN JSON: %w", err)
	}
	if v.Add == "" || int(v.Port) == 0 || v.ID == "" {
		return nil, fmt.Errorf("missing add/port/id")
	}
	// Some generators bracket an IPv6 `add` as they would in a URI; the
	// engines want the bare address.
	if strings.HasPrefix(v.Add, "[") && strings.HasSuffix(v.Add, "]") {
		v.Add = v.Add[1 : len(v.Add)-1]
	}

	p := &model.ServerProfile{
		Protocol: model.ProtocolVMess,
		Server:   v.Add,
		Port:     int(v.Port), // range-checked with every other field in checkProfile
		UUID:     v.ID,
		AlterID:  int(v.Aid),
		Security: strings.ToLower(firstNonEmpty(v.Scy, "auto")),
		Name:     v.PS,
	}

	switch strings.ToLower(firstNonEmpty(v.Net, "tcp")) {
	case "tcp", "raw":
		if strings.EqualFold(v.Type, "http") {
			return nil, fmt.Errorf("unsupported transport: tcp+http obfuscation")
		}
		p.Transport = model.Transport{Type: "tcp"}
	case "ws":
		p.Transport = model.Transport{Type: "ws", Path: v.Path, Host: v.Host}
	case "grpc":
		p.Transport = model.Transport{Type: "grpc", ServiceName: firstNonEmpty(v.Path, v.Host)}
	case "httpupgrade":
		p.Transport = model.Transport{Type: "httpupgrade", Path: v.Path, Host: v.Host}
	case "xhttp", "splithttp":
		p.Transport = model.Transport{Type: "xhttp", Path: v.Path, Host: v.Host, Mode: "auto"}
	default:
		return nil, fmt.Errorf("unsupported transport %q", v.Net)
	}

	if strings.EqualFold(v.TLS, "tls") {
		p.TLS = model.TLSOptions{
			Enabled:     true,
			SNI:         firstNonEmpty(v.SNI, v.Host, v.Add),
			Fingerprint: strings.ToLower(v.FP),
		}
		if v.ALPN != "" {
			p.TLS.ALPN = strings.Split(v.ALPN, ",")
		}
	}
	return p, nil
}

// flexInt tolerates 443, "443" and "".
type flexInt int

func (f *flexInt) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(strings.Trim(string(data), `"`))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	// Atoi, not Sscanf: "443abc" must be an error, not 443.
	n, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("not an int: %s", truncate(s, 16))
	}
	*f = flexInt(n)
	return nil
}

// flexString tolerates "2" and 2.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	*f = flexString(strings.Trim(string(data), `"`))
	return nil
}
