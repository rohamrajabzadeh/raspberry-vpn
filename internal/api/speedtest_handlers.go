package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/speedtest"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
)

func (s *Server) handleSpeedtest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"` // direct | tunnel
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if req.Mode != "direct" && req.Mode != "tunnel" {
		writeErr(w, http.StatusBadRequest, "bad_mode", "mode must be direct or tunnel")
		return
	}
	if req.Mode == "tunnel" && s.core.Status().State != core.ConnConnected {
		writeErr(w, http.StatusConflict, "not_connected", "the tunnel speed test needs an active VPN route")
		return
	}

	// One at a time: two tests share the line and halve each other's result.
	jobID, ok := s.jobs.start("speedtest", req.Mode)
	if !ok {
		writeErr(w, http.StatusConflict, "busy", "a speed test is already running")
		return
	}
	go s.runSpeedtest(s.base, jobID, req.Mode, s.actor(r))
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "mode": req.Mode})
}

// runSpeedtest performs a real measurement and streams progress. Direct mode
// uses the host's own path (the gateway's traffic is not tunnelled); tunnel
// mode goes through sing-box's local SOCKS inbound, i.e. the active route.
func (s *Server) runSpeedtest(ctx context.Context, jobID int64, mode, actor string) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	fail := func(msg string) {
		s.logEvent(actor, "speedtest", false, map[string]any{"mode": mode, "error": msg})
		s.publishJob(jobProgress{JobID: jobID, Kind: "speedtest", Step: "error", Pct: 100, Done: true, Error: msg})
	}
	// Whatever happens below, the single-flight slot must be released.
	defer func() {
		if r := recover(); r != nil {
			fail(fmt.Sprint("internal error: ", r))
		}
	}()

	// The tunnel test always measures against Cloudflare (it exits wherever
	// the VPN does). The direct test target is a setting, because on some
	// national networks only an in-country server shows the real line speed.
	socks, target := "", speedtest.Cloudflare
	if mode == "tunnel" {
		socks = fmt.Sprintf("%s:%d", core.TestInAddress, core.TestInPort)
	} else {
		region, _ := s.store.GetSettingOr(store.KeySpeedtestRegion, "global")
		target = speedtest.ForRegion(region)
	}

	res, err := speedtest.Run(ctx, socks, target, func(step string, pct int) {
		s.publishJob(jobProgress{JobID: jobID, Kind: "speedtest", Step: step, Pct: pct})
	})
	if err != nil {
		fail(err.Error())
		return
	}

	rec := &store.SpeedTest{
		Mode:      mode,
		DownMbps:  round1(res.DownMbps),
		UpMbps:    round1(res.UpMbps),
		LatencyMs: res.LatencyMs,
		JitterMs:  res.JitterMs,
	}
	if mode == "tunnel" {
		rec.ServerID = keepIDFromTag(s.core.Status().ActiveTag)
	}
	if err := s.store.InsertSpeedTest(rec); err != nil {
		fail("could not store the result: " + err.Error())
		return
	}
	s.logEvent(actor, "speedtest", true, map[string]any{"mode": mode, "down": rec.DownMbps, "up": rec.UpMbps})
	s.publishJob(jobProgress{JobID: jobID, Kind: "speedtest", Step: "done", Pct: 100, Done: true, Result: rec})
}

func (s *Server) handleSpeedtestHistory(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.ListSpeedTests(100)
	if err != nil {
		internalErr(w, "read speed-test history", err)
		return
	}
	writeJSON(w, http.StatusOK, orEmpty(list))
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }
