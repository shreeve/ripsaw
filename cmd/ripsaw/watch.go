package main

import (
	"crypto/rand"
	"time"

	"github.com/shreeve/ripsaw/internal/meter"
	"github.com/shreeve/ripsaw/internal/pool"
)

const (
	watchOp      = "watch-v1"
	watchClients = 8
	watchBacklog = 64
	watchFast    = 250 * time.Millisecond
	watchSlow    = time.Second
)

type watchHello struct {
	Version      string   `json:"version"`
	Release      string   `json:"release,omitempty"`
	Started      int64    `json:"pool_started_ms,omitempty"` // when the pool started; in-place updates keep it
	Hostname     string   `json:"hostname"`
	OS           string   `json:"os"`
	Interval     int64    `json:"interval_ms"`
	Capabilities []string `json:"capabilities"`
	// The kinds of core, fastest first, where the host has more than one.
	CoreClasses []meter.CoreClass `json:"core_classes,omitempty"`
}

type watchSolo struct {
	Solo *soloView `json:"solo"` // explicit null means shared
}

type watchTimes struct {
	SubmittedMS  int64 `json:"submitted_ms,omitempty"`
	FirstStartMS int64 `json:"first_start_ms,omitempty"`
}

func (b *batch) watchTimes() watchTimes {
	if b == nil {
		return watchTimes{}
	}
	return watchTimes{SubmittedMS: b.submittedMS, FirstStartMS: b.firstStartMS}
}

type watchJob struct {
	watchTimes
	ID     int    `json:"id"`
	Label  string `json:"label"`
	Name   string `json:"name,omitempty"` // run --name
	Total  int    `json:"total"`
	Done   int    `json:"done"`
	Failed int    `json:"failed"`
	// Inputs that never started: cancel --waiting, or a whole-job cancel.
	Cancelled int    `json:"cancelled,omitempty"`
	Result    string `json:"result"`
	Code      int    `json:"code"`
}

type watchEvent struct {
	Type string `json:"type"`
	Time int64  `json:"ts_ms"`
	*watchHello
	*watchOverview
	*watchSolo
	Job    *watchJob `json:"job,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

type watchHub struct {
	rates   *rateFeed
	ticks   *tickFeed
	id      string
	clients map[*watcher]bool
	labels  map[string]int // outstanding submissions by exact label, only while observed
	ticker  *time.Ticker
	tick    <-chan time.Time
	phase   int
	last    *soloView
}

type watcher struct {
	interval time.Duration
	initial  chan watchEvent
	queue    chan []watchEvent
	lost     bool // only the scheduler touches this flag
	// memory: hello may offer host_memory. The scheduler sets it before
	// sending the initial snapshot, which the connection reads first.
	memory bool
}

type watchGone struct{ w *watcher }

func newWatcher(interval time.Duration) *watcher {
	return &watcher{interval: interval, initial: make(chan watchEvent, 1), queue: make(chan []watchEvent, 1)}
}

// The scheduler is the only sender. Each batch belongs either to the
// channel, the writer, or the scheduler. The writer never shares its slice.
// Replace adjacent samples, but never move a transition across a snapshot.
func (w *watcher) offer(e watchEvent) {
	if w.lost && e.Type != "overview" {
		return
	}
	var batch []watchEvent
	select {
	case batch = <-w.queue:
	default:
	}
	if n := len(batch); n > 0 && batch[n-1].Type == "overview" && e.Type == "overview" {
		batch = batch[:n-1]
	}
	if len(batch) >= watchBacklog {
		batch = nil
		w.lost = true
	}
	if w.lost {
		if e.Type != "overview" {
			return
		}
		batch = append(batch, watchEvent{Type: "gap", Time: e.Time, Reason: "overflow"})
		w.lost = false
	}
	w.queue <- append(batch, e)
}

func (s *server) subscribe(w *watcher) {
	h := &s.watch
	if len(h.clients) >= watchClients {
		close(w.initial)
		return
	}
	if h.id == "" {
		h.id = rand.Text()
	}
	if len(h.clients) == 0 {
		h.clients = make(map[*watcher]bool)
		h.labels = make(map[string]int)
		for _, j := range s.pool.Jobs {
			h.labels[j.Label]++
		}
		h.ticker = time.NewTicker(watchFast)
		if hostRates {
			h.rates = startRates()
		}
		h.ticks = startTicks()
		h.tick = h.ticker.C
		h.phase = 0
		h.last = s.soloStatus()
	}
	h.clients[w] = true
	w.memory = h.rates.offersMemory()
	w.initial <- s.watchSnapshot(time.Now())
}

func (h *watchHub) leave(w *watcher) {
	delete(h.clients, w)
	if len(h.clients) == 0 {
		h.stop()
	}
}

func (h *watchHub) stop() {
	if h.ticker != nil {
		h.ticker.Stop()
		h.ticker, h.tick, h.last = nil, nil, nil
		h.labels = nil
	}
	if h.rates != nil {
		close(h.rates.stop)
		h.rates = nil
	}
	if h.ticks != nil {
		close(h.ticks.stop)
		h.ticks = nil
	}
}

func (s *server) watchSnapshot(now time.Time) watchEvent {
	return watchEvent{Type: "overview", Time: now.UnixMilli(), watchSolo: &watchSolo{s.soloStatus()}, watchOverview: s.overview(now)}
}

func (s *server) publish() {
	h := &s.watch
	h.phase = (h.phase + 1) % int(watchSlow/watchFast)
	var snap watchEvent
	for w := range h.clients {
		if w.interval == watchSlow && h.phase != 0 {
			continue
		}
		if snap.Type == "" {
			snap = s.watchSnapshot(time.Now())
		}
		w.offer(snap)
	}
}

func (h *watchHub) solo(next *soloView) {
	if len(h.clients) == 0 || (h.last == nil && next == nil) ||
		(h.last != nil && next != nil && *h.last == *next) {
		return
	}
	h.last = next
	e := watchEvent{Type: "solo", Time: time.Now().UnixMilli(), watchSolo: &watchSolo{next}}
	for w := range h.clients {
		w.offer(e)
	}
}

func (h *watchHub) finished(j *pool.Job, b *batch) {
	if len(h.clients) == 0 {
		return
	}
	h.labels[j.Label]--
	if h.labels[j.Label] == 0 {
		delete(h.labels, j.Label)
	}
	status := "success"
	result := b.result
	if (j.Cancelled || j.Dropped > 0) && result.Code == 130 {
		status = "cancelled"
	} else if b.failed() || result.Error != "" || j.Failed != 0 {
		status = "failure"
	}
	e := watchEvent{Type: "job_finished", Time: time.Now().UnixMilli(), Job: &watchJob{
		watchTimes: b.watchTimes(),
		ID:         j.ID, Label: j.Label, Name: j.Name, Total: j.Count, Done: j.Done, Failed: j.Failed, Cancelled: withdrawn(j), Result: status, Code: result.Code,
	}}
	for w := range h.clients {
		w.offer(e)
	}
}
