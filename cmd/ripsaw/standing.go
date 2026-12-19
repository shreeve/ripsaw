package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// The pool's standing state outlives the pool: set --project weights,
// --max-weight, --solo-gap and what each label's tasks used. It lives
// beside the socket, so each RIPSAW_HOME keeps its own, and the pool
// writes it itself: it needs no HOME. A handover carries it in the
// handover state instead. A file that cannot be read means the defaults:
// it must never prevent work.
const standingFile = "state.json"

// standingEvery bounds how often learning rewrites the file.
const standingEvery = 10 * time.Second

// standingStore writes the latest state on its own goroutine. The
// scheduler only queues a copy and never waits for the disk.
type standingStore struct {
	path  string
	queue chan pool.Standing
	done  chan struct{}
	last  time.Time // when the loop last queued a copy
}

func openStanding(path string) *standingStore {
	w := &standingStore{path: path, queue: make(chan pool.Standing, 1), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		for st := range w.queue {
			if err := writeStanding(w.path, st); err != nil {
				fmt.Fprintln(os.Stderr, "ripsaw: standing state not saved:", err)
			}
		}
	}()
	return w
}

// save queues st, replacing a copy not yet written.
func (w *standingStore) save(st pool.Standing) {
	w.last = time.Now()
	for {
		select {
		case w.queue <- st:
			return
		default:
			select {
			case <-w.queue:
			default:
			}
		}
	}
}

// close writes what is queued, waiting at most a second.
func (w *standingStore) close() {
	close(w.queue)
	select {
	case <-w.done:
	case <-time.After(time.Second):
	}
}

func writeStanding(path string, st pool.Standing) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readStanding(path string) (pool.Standing, error) {
	var st pool.Standing
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&st)
	return st, err
}

// loadStanding reads the state file into a new pool, or keeps the defaults.
func (s *server) loadStanding() {
	st, err := readStanding(s.standing.path)
	if err == nil {
		err = s.pool.SetStanding(st)
	}
	if err != nil {
		s.pool.SetStanding(pool.Standing{})
		fmt.Fprintf(os.Stderr, "ripsaw: ignoring %s: %v\n", s.standing.path, err)
	}
}

// saveStanding queues the state at once, after a setting changed.
func (s *server) saveStanding() {
	if s.standing != nil {
		s.standing.save(s.pool.Standing())
	}
}

// learned queues the state when tasks taught the pool something, at most
// every standingEvery.
func (s *server) learned(now time.Time) {
	if s.standing != nil && s.pool.Changed() && now.Sub(s.standing.last) >= standingEvery {
		s.saveStanding()
	}
}

func standingPath(l interface{ Addr() net.Addr }) string {
	return filepath.Join(filepath.Dir(l.Addr().String()), standingFile)
}
