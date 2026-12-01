package core

import "sync"

// ringBuffer keeps the last N log lines from an engine's stdout/stderr for
// the panel Logs page. Safe for concurrent writers/readers.
type ringBuffer struct {
	mu    sync.RWMutex
	lines []string
	size  int
	next  int
	full  bool
}

func newRingBuffer(size int) *ringBuffer {
	if size <= 0 {
		size = 2000
	}
	return &ringBuffer{lines: make([]string, size), size: size}
}

func (r *ringBuffer) add(line string) {
	r.mu.Lock()
	r.lines[r.next] = line
	r.next = (r.next + 1) % r.size
	if r.next == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

// snapshot returns up to the last n lines in chronological order.
func (r *ringBuffer) snapshot(n int) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var ordered []string
	if r.full {
		ordered = append(ordered, r.lines[r.next:]...)
	}
	ordered = append(ordered, r.lines[:r.next]...)
	if n > 0 && len(ordered) > n {
		ordered = ordered[len(ordered)-n:]
	}
	return ordered
}
