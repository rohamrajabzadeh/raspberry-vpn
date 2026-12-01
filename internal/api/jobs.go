package api

import (
	"net/http"
	"sync"
	"sync/atomic"
)

// jobManager tracks the long-running jobs (test-all, speed test) whose
// progress streams over /ws/jobs. At most one job of each kind runs at a
// time: a second speed test would halve the first one's result, and stacked
// test-all runs just multiply probe traffic.
type jobManager struct {
	seq atomic.Int64

	mu     sync.Mutex
	active map[string]*activeJob // by kind
}

func newJobManager() *jobManager { return &jobManager{active: map[string]*activeJob{}} }

// jobProgress is one progress event.
type jobProgress struct {
	JobID  int64  `json:"job_id"`
	Kind   string `json:"kind"` // test-all | speedtest
	Step   string `json:"step"` // current step, for display
	Pct    int    `json:"pct"`  // 0..100
	Done   bool   `json:"done"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// activeJob is a running job as GET /jobs/active reports it.
type activeJob struct {
	JobID int64  `json:"job_id"`
	Kind  string `json:"kind"`
	Step  string `json:"step"`
	Pct   int    `json:"pct"`
	Mode  string `json:"mode,omitempty"` // speed test: direct | tunnel
}

// start claims the single slot for kind. ok is false when a job of that kind
// is already running; its id is returned so the caller can point at it.
func (jm *jobManager) start(kind, mode string) (id int64, ok bool) {
	jm.mu.Lock()
	defer jm.mu.Unlock()
	if cur := jm.active[kind]; cur != nil {
		return cur.JobID, false
	}
	id = jm.seq.Add(1)
	jm.active[kind] = &activeJob{JobID: id, Kind: kind, Step: "starting", Mode: mode}
	return id, true
}

func (jm *jobManager) list() []activeJob {
	jm.mu.Lock()
	defer jm.mu.Unlock()
	out := make([]activeJob, 0, len(jm.active))
	for _, j := range jm.active {
		out = append(out, *j)
	}
	return out
}

// note records progress for /jobs/active and releases the slot on Done.
func (jm *jobManager) note(p jobProgress) {
	jm.mu.Lock()
	defer jm.mu.Unlock()
	cur := jm.active[p.Kind]
	if cur == nil || cur.JobID != p.JobID {
		return
	}
	if p.Done {
		delete(jm.active, p.Kind)
		return
	}
	cur.Step, cur.Pct = p.Step, p.Pct
}

// publishJob records a job's progress and sends it to /ws/jobs subscribers.
func (s *Server) publishJob(p jobProgress) {
	s.jobs.note(p)
	s.hub.broadcast(wsMsg{Channel: "jobs", Data: p})
}

func (s *Server) handleActiveJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.jobs.list())
}
