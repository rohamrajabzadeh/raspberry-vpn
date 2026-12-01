package api

import "sync"

// wsMsg is a message pushed to WebSocket clients.
type wsMsg struct {
	Channel string `json:"channel"`
	Data    any    `json:"data"`
}

type logLine struct {
	Engine string `json:"engine"`
	Line   string `json:"line"`
	TS     int64  `json:"ts"`
}

// hub fans out messages to subscribed WebSocket clients, filtered by channel.
type hub struct {
	mu      sync.RWMutex
	clients map[int]*wsClient
	nextID  int
	open    map[string]int // sockets currently open, by channel
}

type wsClient struct {
	ch      chan wsMsg
	channel string // which channel this client subscribed to
}

func newHub() *hub {
	return &hub{clients: map[int]*wsClient{}, open: map[string]int{}}
}

// admit reserves a socket slot on a channel; false means the channel is at
// its limit. Every successful admit must be paired with release.
func (h *hub) admit(channel string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[channel] >= maxWSClients {
		return false
	}
	h.open[channel]++
	return true
}

func (h *hub) release(channel string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.open[channel]--
}

// register adds a client for a channel and returns its send channel + a
// deregister func.
func (h *hub) register(channel string) (<-chan wsMsg, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	h.nextID++
	c := &wsClient{ch: make(chan wsMsg, 32), channel: channel}
	h.clients[id] = c
	return c.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if cl, ok := h.clients[id]; ok {
			close(cl.ch)
			delete(h.clients, id)
		}
	}
}

// broadcast delivers a message to clients subscribed to its channel. Slow
// clients drop messages rather than block the sender.
func (h *hub) broadcast(msg wsMsg) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, c := range h.clients {
		if c.channel != msg.Channel {
			continue
		}
		select {
		case c.ch <- msg:
		default:
		}
	}
}
