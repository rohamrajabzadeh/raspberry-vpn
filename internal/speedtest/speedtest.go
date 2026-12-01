// Package speedtest runs real download/upload/latency measurements, either
// directly (host path, which is not tunnelled — auto_route is off) or through
// the sing-box test-in SOCKS proxy for the tunnel path.
package speedtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/proxy"
)

const (
	downChunk  = 25 * 1024 * 1024 // per-request chunk (under Cloudflare's __down cap)
	uploadSize = 12 * 1024 * 1024 // fixed timed upload payload
)

// Target is a set of speed-test endpoints. DownloadURL either contains a "%d"
// (Cloudflare-style byte-count request) or is a plain large file fetched with
// a Range header. UploadURL may be empty (upload skipped). LatencyURL is a
// tiny response; if empty, a 1-byte Range of the download URL is used.
type Target struct {
	DownloadURL string
	UploadURL   string
	LatencyURL  string
}

// Cloudflare is the default target for both modes: a worldwide anycast
// network, so the direct test reaches a nearby edge and the tunnel test
// measures the real end-to-end VPN throughput.
var Cloudflare = Target{
	DownloadURL: "https://speed.cloudflare.com/__down?bytes=%d",
	UploadURL:   "https://speed.cloudflare.com/__up",
	LatencyURL:  "https://speed.cloudflare.com/__down?bytes=0",
}

// IranArvan is an in-country mirror (ArvanCloud) for the direct test on
// Iranian lines, where international paths are throttled and a foreign
// target would understate the local line speed. It is a plain file mirror,
// so there is nothing to upload to: upload is not measured for this target.
var IranArvan = Target{
	DownloadURL: "https://mirror.arvancloud.ir/ubuntu/dists/jammy/Contents-amd64.gz",
	LatencyURL:  "https://mirror.arvancloud.ir/ubuntu/dists/jammy/InRelease",
}

// ForRegion maps the "speedtest_region" setting to the direct-test target.
func ForRegion(region string) Target {
	if region == "ir" {
		return IranArvan
	}
	return Cloudflare
}

// Result is a completed measurement.
type Result struct {
	DownMbps  float64 `json:"down_mbps"`
	UpMbps    float64 `json:"up_mbps"`
	LatencyMs int     `json:"latency_ms"`
	JitterMs  int     `json:"jitter_ms"`
}

// Progress reports a phase and percent (0..100) for the jobs WebSocket.
type Progress func(step string, pct int)

// Run performs a full measurement against target. When socksAddr is non-empty
// the transfers go through that SOCKS5 proxy (the tunnel path); otherwise they
// use the direct host path.
func Run(ctx context.Context, socksAddr string, target Target, progress Progress) (*Result, error) {
	client, err := httpClient(socksAddr)
	if err != nil {
		return nil, err
	}
	if progress == nil {
		progress = func(string, int) {}
	}

	res := &Result{}

	progress("latency", 5)
	var reachable bool
	res.LatencyMs, res.JitterMs, reachable = measureLatency(ctx, client, target)

	progress("download", 20)
	res.DownMbps = measureDownload(ctx, client, target, func(pct int) {
		progress("download", 20+pct*45/100)
	})

	// Nothing answered at all: report the failure instead of a row of zeros
	// that would read as "0 Mbps".
	if !reachable && res.DownMbps == 0 {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("speed test did not complete: %w", err)
		}
		return nil, errors.New("could not reach the speed-test server")
	}

	if target.UploadURL != "" {
		progress("upload", 70)
		res.UpMbps = measureUpload(ctx, client, target, func(pct int) {
			progress("upload", 70+pct*28/100)
		})
	}

	progress("done", 100)
	return res, nil
}

// latencyURL returns the endpoint used for latency probes.
func (t Target) latencyURL() string {
	if t.LatencyURL != "" {
		return t.LatencyURL
	}
	return t.DownloadURL // a Range 0-0 request works on any large file
}

// httpClient builds an HTTP client, optionally dialing via a SOCKS5 proxy.
func httpClient(socksAddr string) (*http.Client, error) {
	tr := &http.Transport{
		DisableKeepAlives:   false,
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if socksAddr != "" {
		dialer, err := proxy.SOCKS5("tcp", socksAddr, nil, proxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("socks5 dialer: %w", err)
		}
		cd := dialer.(proxy.ContextDialer)
		tr.DialContext = cd.DialContext
	} else {
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	return &http.Client{Transport: tr}, nil
}

// measureLatency does several tiny transfers and returns min RTT + jitter.
// One warm-up request is discarded so the TLS handshake / connection setup of
// the first call doesn't inflate the numbers.
func measureLatency(ctx context.Context, client *http.Client, target Target) (latencyMs, jitterMs int, ok bool) {
	probe := func() (float64, bool) {
		start := time.Now()
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(rctx, http.MethodGet, target.latencyURL(), nil)
		req.Header.Set("Range", "bytes=0-0") // keep it tiny even on a big file
		resp, err := client.Do(req)
		if err != nil {
			return 0, false
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return float64(time.Since(start).Milliseconds()), true
	}

	probe() // warm-up, discarded

	var samples []float64
	for i := 0; i < 5; i++ {
		if ctx.Err() != nil {
			break
		}
		if ms, ok := probe(); ok {
			samples = append(samples, ms)
		}
	}
	if len(samples) == 0 {
		return 0, 0, false
	}
	min := samples[0]
	var sum float64
	for _, s := range samples {
		if s < min {
			min = s
		}
		sum += s
	}
	mean := sum / float64(len(samples))
	var varSum float64
	for _, s := range samples {
		varSum += (s - mean) * (s - mean)
	}
	jitter := 0.0
	if len(samples) > 1 {
		jitter = sqrt(varSum / float64(len(samples)))
	}
	return int(min), int(jitter), true
}

// measureDownload downloads capped chunks in a loop until an ~8s budget is
// spent, returning aggregate throughput. Chunking avoids Cloudflare's __down
// size cap and adapts to any link speed; a plain large file is fetched with a
// Range header instead.
func measureDownload(ctx context.Context, client *http.Client, target Target, onPct func(int)) float64 {
	const budget = 8 * time.Second
	octx, cancel := context.WithTimeout(ctx, budget+8*time.Second)
	defer cancel()

	start := time.Now()
	deadline := start.Add(budget)
	var total int64
	for time.Now().Before(deadline) {
		req := downloadReq(octx, target.DownloadURL, downChunk)
		resp, err := client.Do(req)
		if err != nil {
			break
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			break
		}
		total += drainUntil(resp.Body, deadline)
		resp.Body.Close()
		if onPct != nil {
			pct := int(time.Since(start) * 100 / budget)
			if pct > 100 {
				pct = 100
			}
			onPct(pct)
		}
	}
	return mbps(total, time.Since(start))
}

// downloadReq builds a chunk request: a "%d" URL is a Cloudflare-style
// byte-count request; otherwise a Range header pulls `chunk` bytes.
func downloadReq(ctx context.Context, url string, chunk int) *http.Request {
	if strings.Contains(url, "%d") {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(url, chunk), nil)
		return req
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", chunk-1))
	return req
}

// drainUntil reads r until the deadline (or EOF), returning bytes read.
func drainUntil(r io.Reader, deadline time.Time) int64 {
	buf := make([]byte, 64*1024)
	var total int64
	for time.Now().Before(deadline) {
		n, err := r.Read(buf)
		total += int64(n)
		if err != nil {
			break
		}
	}
	return total
}

// countingReader counts the bytes the HTTP transport has taken from the
// payload, and when the first and last of them were taken.
type countingReader struct {
	r     io.Reader
	n     atomic.Int64
	first atomic.Int64 // unix nanos of the first read
	last  atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		now := time.Now().UnixNano()
		c.first.CompareAndSwap(0, now)
		c.last.Store(now)
		c.n.Add(int64(n))
	}
	return n, err
}

// minUploadSample is the least data that gives a meaningful rate. A server
// that answers before reading the body (an early 4xx) leaves only the first
// socket buffer's worth "sent", which says nothing about the line.
const minUploadSample = 1 << 20

// measureUpload POSTs a fixed payload and reports the rate at which it was
// actually sent. The figure is bytes handed to the network over the time
// that took, so a slow line that hits the timeout still yields its real rate
// and a server that rejects the request early yields no figure rather than
// an absurd one.
func measureUpload(ctx context.Context, client *http.Client, target Target, onPct func(int)) float64 {
	uctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if onPct != nil {
		onPct(10)
	}

	body := &countingReader{r: bytes.NewReader(make([]byte, uploadSize))}
	req, _ := http.NewRequestWithContext(uctx, http.MethodPost, target.UploadURL, body)
	req.ContentLength = uploadSize
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := client.Do(req)
	end := time.Now().UnixNano()
	if onPct != nil {
		onPct(100)
	}
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	sent, first := body.n.Load(), body.first.Load()
	if sent < minUploadSample || first == 0 {
		return 0
	}
	if sent < uploadSize {
		// Cut short (timeout): the rate is over the span data was flowing.
		end = body.last.Load()
	}
	return mbps(sent, time.Duration(end-first))
}

func mbps(nbytes int64, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return float64(nbytes) * 8 / d.Seconds() / 1e6
}

// sqrt is a tiny Newton's-method sqrt to avoid importing math for one call.
func sqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 20; i++ {
		z -= (z*z - x) / (2 * z)
	}
	return z
}
