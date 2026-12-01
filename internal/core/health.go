package core

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/model"
)

// TCPResult holds a TCP reachability probe outcome.
type TCPResult struct {
	OK    bool
	RTTms int
	Err   string
}

// TCPCheck dials server:port up to `attempts` times and returns the best
// (minimum) RTT. It measures reachability + TCP handshake latency; it does
// not exercise the tunnel (that is the Clash Delay test).
func TCPCheck(ctx context.Context, p *model.ServerProfile, attempts int, timeout time.Duration) TCPResult {
	if attempts <= 0 {
		attempts = 3
	}
	addr := net.JoinHostPort(p.Server, strconv.Itoa(p.Port))
	best := TCPResult{RTTms: 1 << 30}
	var lastErr string
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		d := net.Dialer{Timeout: timeout}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		rtt := int(time.Since(start).Milliseconds())
		_ = conn.Close()
		best.OK = true
		if rtt < best.RTTms {
			best.RTTms = rtt
		}
	}
	if !best.OK {
		return TCPResult{Err: lastErr}
	}
	return best
}
