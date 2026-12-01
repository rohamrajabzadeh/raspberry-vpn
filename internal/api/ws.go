package api

import (
	"context"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// maxWSClients bounds concurrent sockets per channel; the panel opens three
// per tab, so this is generous while keeping a leak or a flood finite.
const maxWSClients = 48

// acceptWS upgrades a request to a WebSocket after verifying the session
// cookie. Browsers send cookies on cross-site WebSocket handshakes, so the
// origin check matters: with no OriginPatterns the library requires the
// Origin header's host to equal the request's Host, i.e. same-origin only.
func (s *Server) acceptWS(w http.ResponseWriter, r *http.Request) (*websocket.Conn, bool) {
	if _, ok := s.authUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return nil, false
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, false // Accept already wrote the error response
	}
	return c, true
}

// serveWS pushes messages from ch to the socket until the client goes away.
// The server never expects data from the client, but it must still read:
// CloseRead processes close and pong frames and cancels the context when the
// peer disconnects, and the periodic ping notices peers that vanished without
// closing (a phone that left WiFi range).
func serveWS(ctx context.Context, c *websocket.Conn, ch <-chan wsMsg) {
	ctx = c.CloseRead(ctx)
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case msg, ok := <-ch:
			if !ok {
				return
			}
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := wsjson.Write(wctx, c, msg)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// handleWSMetrics streams live system snapshots at ~1 Hz.
func (s *Server) handleWSMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.hub.admit("metrics") {
		writeErr(w, http.StatusServiceUnavailable, "busy", "too many live connections")
		return
	}
	defer s.hub.release("metrics")
	c, ok := s.acceptWS(w, r)
	if !ok {
		return
	}
	defer c.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	snapshots, unsub := s.mon.Subscribe()
	defer unsub()

	out := make(chan wsMsg, 8)
	go func() {
		// Push the latest immediately so the UI isn't blank for a second.
		out <- wsMsg{Channel: "metrics", Data: s.metricsFrame()}
		for {
			select {
			case <-ctx.Done():
				return
			case <-snapshots:
				select {
				case out <- wsMsg{Channel: "metrics", Data: s.metricsFrame()}:
				default: // slow client: drop this frame, the next one supersedes it
				}
			}
		}
	}()
	serveWS(ctx, c, out)
}

// handleWSLogs streams engine log lines as they arrive.
func (s *Server) handleWSLogs(w http.ResponseWriter, r *http.Request) {
	s.serveHubChannel(w, r, "logs")
}

// handleWSJobs streams job progress events.
func (s *Server) handleWSJobs(w http.ResponseWriter, r *http.Request) {
	s.serveHubChannel(w, r, "jobs")
}

func (s *Server) serveHubChannel(w http.ResponseWriter, r *http.Request, channel string) {
	if !s.hub.admit(channel) {
		writeErr(w, http.StatusServiceUnavailable, "busy", "too many live connections")
		return
	}
	defer s.hub.release(channel)
	c, ok := s.acceptWS(w, r)
	if !ok {
		return
	}
	defer c.CloseNow()
	ch, dereg := s.hub.register(channel)
	defer dereg()
	serveWS(r.Context(), c, ch)
}
