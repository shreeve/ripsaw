package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// The pool's standing state outlives the pool: set --project weights,
// --max-weight, --solo-gap, --idle and what each label's tasks used. It lives
// beside the socket, so each RIPSAW_HOME keeps its own, and the pool
// writes it itself: it needs no HOME. A handover carries it in the
// handover state instead. A file that cannot be read means the defaults:
// it must never prevent work. A file with an invalid value keeps its valid
// ones, and is set aside as state.json.bad before the pool writes a good
// one, so the owner can still see what was lost.
const standingFile = "state.json"

// stateFile is state.json: the pool's standing state and set --idle.
type stateFile struct {
	pool.Standing
	// set --idle in milliseconds, 0 for never; absent until set. A pool
	// that a client starts on demand exits after it, 1m if absent. An
	// explicit serve --idle wins.
	IdleMS *int64 `json:"idle_ms,omitempty"`
}

// standingEvery bounds how often learning rewrites the file.
const standingEvery = 10 * time.Second

// standingStore writes the latest state on its own goroutine. The
// scheduler only queues a copy and never waits for the disk.
type standingStore struct {
	path  string
	queue chan stateFile
	done  chan struct{}
	last  time.Time // when the loop last queued a copy
}

func openStanding(path string) *standingStore {
	w := &standingStore{path: path, queue: make(chan stateFile, 1), done: make(chan struct{})}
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
func (w *standingStore) save(st stateFile) {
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

// writeStanding replaces the file whole: the new contents reach the disk
// before the rename, and the rename before it returns, so a power loss
// leaves the old file or the new one, never an empty one.
func writeStanding(path string, st stateFile) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// readStanding decodes the file. A value of the wrong type leaves that
// field at its default and is reported with the rest decoded; broken JSON
// gives nothing.
func readStanding(path string) (stateFile, error) {
	var st stateFile
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&st)
	var typed *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &typed) {
		return stateFile{}, err
	}
	return st, err
}

// savedIdle is the set --idle kept in the state file, if any. A file that
// cannot be read, or a negative value, gives none.
func savedIdle(path string) *time.Duration {
	st, _ := readStanding(path)
	if st.IdleMS == nil || *st.IdleMS < 0 {
		return nil
	}
	d := time.Duration(*st.IdleMS) * time.Millisecond
	return &d
}

// loadStanding reads the state file into a new pool. What is valid
// applies and the rest keeps its default. A file with anything invalid is
// moved to state.json.bad, and the one line returned says so.
func loadStanding(p *pool.Pool, path string) string {
	st, err := readStanding(path)
	// set --job would refuse these names, so nobody could remove the limit.
	for _, name := range slices.Sorted(maps.Keys(st.Limits)) {
		if !validJob(name) {
			delete(st.Limits, name)
			err = errors.Join(err, fmt.Errorf("invalid job name %q", name))
		}
	}
	if err = errors.Join(err, p.SetStanding(st.Standing)); err == nil {
		return ""
	}
	var why []string
	for _, e := range unjoin(err) {
		why = append(why, e.Error())
	}
	text := fmt.Sprintf("ripsaw: %s: %s; kept the valid settings", path, strings.Join(why, "; "))
	if moved := os.Rename(path, path+".bad"); moved == nil {
		text += ", moved the file to " + filepath.Base(path) + ".bad"
	}
	return text
}

// unjoin lists the errors errors.Join combined.
func unjoin(err error) []error {
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		var out []error
		for _, e := range many.Unwrap() {
			out = append(out, unjoin(e)...)
		}
		return out
	}
	return []error{err}
}

func (s *server) loadStanding() {
	if text := loadStanding(s.pool, s.standing.path); text != "" {
		fmt.Fprintln(os.Stderr, text)
		s.saveStanding() // the file was set aside: keep what was valid, even through a crash
	}
}

// saveStanding queues the state at once, after a setting changed.
func (s *server) saveStanding() {
	if s.standing != nil {
		st := stateFile{Standing: s.pool.Standing()}
		if d := s.idleSet; d != nil {
			ms := d.Milliseconds()
			st.IdleMS = &ms
		}
		s.standing.save(st)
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
