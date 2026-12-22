package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// The pool forgets a job as it ends. A durable record of recent jobs says
// afterwards who submitted what, where, how it ended and who cancelled it,
// even after an idle pool has exited. It lives beside the pool's socket, so
// each RIPSAW_HOME keeps its own.

// jobRecord is one line of jobs.jsonl. It never holds the environment.
type jobRecord struct {
	ID int `json:"id"` // the run ID
	// The same run ID under its v0.5 name. Records before v0.5 lack it;
	// history --json fills it in.
	Run       int       `json:"run,omitempty"`
	Label     string    `json:"label"`
	Name      string    `json:"name,omitempty"` // run --name
	Args      []string  `json:"argv"`
	Dir       string    `json:"dir"`
	Submitted time.Time `json:"submitted"`
	// The first task's start; none for a job cancelled before it started.
	// With Ended, it bounds when the job ran, to check overlap afterwards.
	Started *time.Time `json:"started,omitempty"`
	Ended   time.Time  `json:"ended"`
	Count   int        `json:"count"`
	Done    int        `json:"done"`
	Failed  int        `json:"failed"`
	// Tasks set --run --last left out, and tasks that ended with a run
	// --ok-exit code, by code (Done counts them).
	HandedOff int         `json:"handed_off,omitempty"`
	OkExits   map[int]int `json:"ok_exits,omitempty"`
	Outcome   string      `json:"outcome"` // succeeded, failed or cancelled
	Code      int         `json:"exit_code"`
	Reason    string      `json:"reason,omitempty"` // the job's error, such as who cancelled it
	PID       int         `json:"pid,omitempty"`    // the submitting client, if the kernel said
	// The client that ran cancel or cancel --waiting, if any.
	CancelledBy *jobActor `json:"cancelled_by,omitempty"`
	// The largest memory peak of any of its tasks, and the p90 of its
	// recent tasks' peaks, in bytes.
	MemoryPeak uint64 `json:"memory_peak,omitempty"`
	MemoryP90  uint64 `json:"memory_p90,omitempty"`
	// The run's weight, whether it ran alone, and how long it had tasks
	// waiting for each reason, in status's words and read once a second.
	// Absent before v0.5.5.
	Weight  int              `json:"weight,omitempty"`
	Solo    bool             `json:"solo,omitempty"`
	WaitsMS map[string]int64 `json:"waits_ms,omitempty"`
}

// jobActor names a client process and its working directory.
type jobActor struct {
	PID int    `json:"pid,omitempty"`
	Dir string `json:"dir,omitempty"`
}

// jobLogLimit bounds jobs.jsonl. A record that would take it past the limit
// first moves the file to jobs.jsonl.1, replacing the older one.
var jobLogLimit int64 = 4 << 20

// historyFile is the record's name beside pool.sock.
const historyFile = "jobs.jsonl"

// jobLog appends records on its own goroutine. The scheduler only queues:
// the record is a convenience and must never hold or fail scheduling.
type jobLog struct {
	path  string
	trace bool
	queue chan jobRecord
	done  chan struct{}
}

func openJobLog(path string, trace bool) *jobLog {
	l := &jobLog{path: path, trace: trace, queue: make(chan jobRecord, 256), done: make(chan struct{})}
	go l.write()
	return l
}

// add queues a record, or drops it if the writer has fallen far behind.
func (l *jobLog) add(r jobRecord) {
	select {
	case l.queue <- r:
	default:
		l.drop(r, errors.New("writer behind"))
	}
}

// close writes what is queued, waiting at most a second, so a pool that
// exits idle or hands over to a new image keeps its last records.
func (l *jobLog) close() {
	close(l.queue)
	select {
	case <-l.done:
	case <-time.After(time.Second):
	}
}

func (l *jobLog) write() {
	defer close(l.done)
	for r := range l.queue {
		if err := appendRecord(l.path, r); err != nil {
			l.drop(r, err)
		}
	}
}

func (l *jobLog) drop(r jobRecord, err error) {
	if l.trace {
		fmt.Fprintf(os.Stderr, "ripsaw: run %d not recorded: %v\n", r.ID, err)
	}
}

// appendRecord writes one line. O_APPEND keeps lines whole when an old and
// a new image write during a handover.
func appendRecord(path string, r jobRecord) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if st, err := os.Stat(path); err == nil && st.Size() > 0 && st.Size()+int64(len(line)) > jobLogLimit {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(line)
	return errors.Join(err, f.Close())
}

// clipArgs keeps a record small when a command has a huge argument list.
func clipArgs(args []string) []string {
	const budget = 8 << 10
	n := 0
	for i, a := range args {
		if n += len(a) + 1; n > budget && i > 0 {
			return append(slices.Clip(args[:i]), fmt.Sprintf("... %d more arguments", len(args)-i))
		}
	}
	return args
}

// recordJob queues the record of a job that has just ended.
func (s *server) recordJob(j *pool.Job, b *batch) {
	if s.records == nil {
		return
	}
	c := b.client
	var started *time.Time
	if b.firstStartMS > 0 {
		t := time.UnixMilli(b.firstStartMS)
		started = &t
	}
	peak, p90 := j.MemoryPeaks()
	s.records.add(jobRecord{ID: j.ID, Run: j.ID, MemoryPeak: peak, MemoryP90: p90, Label: j.Label, Name: j.Name, Args: clipArgs(c.Args), Dir: c.Dir,
		Submitted: time.UnixMilli(b.submittedMS), Started: started, Ended: time.Now(), Count: j.Count, Done: j.Done, Failed: j.Failed, HandedOff: j.HandedOff, OkExits: b.okExits,
		Outcome: outcome(b), Code: b.result.Code, Reason: b.result.Error, PID: b.pid, CancelledBy: b.cancelledBy,
		Weight: j.Weight, Solo: j.Solo, WaitsMS: waitsMS(b.waits)})
}

// cancelBy names the client asking to cancel. The first canceller wins.
func (b *batch) cancelBy(c *client) {
	if b != nil && b.cancelledBy == nil {
		b.cancelledBy = &jobActor{PID: c.pid(), Dir: c.Dir}
	}
}

// historyPath is where this RIPSAW_HOME's pool keeps its record.
func historyPath() (string, error) {
	sock, err := poolEndpoint(false)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(sock), historyFile), nil
}

// readHistory returns recorded jobs, newest first. A line that does not
// parse, such as one cut short by a crash, is skipped.
func readHistory(path string) ([]jobRecord, error) {
	var all []jobRecord
	for _, p := range []string{path + ".1", path} {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range bytes.Split(data, []byte("\n")) {
			var r jobRecord
			if json.Unmarshal(line, &r) == nil && r.ID > 0 {
				all = append(all, r)
			}
		}
	}
	slices.Reverse(all)
	return all, nil
}

func historyCLI(f *flag.FlagSet, args []string) int {
	const historyUsage = "usage: ripsaw history [-n N] [--json] [RUN]"
	n := f.Int("n", 0, "show this many runs, newest first (default 20, or 1 with a run ID)")
	asJSON := f.Bool("json", false, "print one JSON record per line")
	f.Usage = func() {
		fmt.Fprintln(f.Output(), historyUsage)
		f.PrintDefaults()
	}
	if code := parse(f, args); code >= 0 {
		return code
	}
	if f.NArg() > 1 || *n < 0 {
		return fail(2, historyUsage)
	}
	id, limit := 0, 20
	if f.NArg() == 1 {
		if id, _ = strconv.Atoi(f.Arg(0)); id <= 0 {
			return fail(2, "expected a positive run ID")
		}
		limit = 1 // IDs restart with the pool, so older runs may share it
	}
	if *n > 0 {
		limit = *n
	}
	path, err := historyPath()
	var records []jobRecord
	if err == nil {
		records, err = readHistory(path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(1, err)
	}
	if id > 0 {
		records = slices.DeleteFunc(records, func(r jobRecord) bool { return r.ID != id })
		if len(records) == 0 {
			return fail(1, fmt.Sprintf("run %d is not in the history", id))
		}
	}
	records = records[:min(limit, len(records))]
	switch {
	case *asJSON:
		enc := json.NewEncoder(os.Stdout)
		for _, r := range records {
			r.Run = r.ID
			enc.Encode(r)
		}
	case len(records) == 0:
		fmt.Fprintln(os.Stderr, "ripsaw: no runs recorded")
	case id > 0:
		for i, r := range records {
			if i > 0 {
				fmt.Println()
			}
			r.write(os.Stdout)
		}
	default:
		printHistory(os.Stdout, records)
	}
	return 0
}

// printHistory prints one line per run: ID, outcome, end, job, directory
// and the start of the command.
func printHistory(w io.Writer, records []jobRecord) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// A NAME column only when a run has a run --name.
	named := slices.ContainsFunc(records, func(r jobRecord) bool { return r.Name != "" })
	if named {
		fmt.Fprintln(tw, "RUN\tOUTCOME\tENDED\tJOB\tNAME\tDIR\tCOMMAND")
	} else {
		fmt.Fprintln(tw, "RUN\tOUTCOME\tENDED\tJOB\tDIR\tCOMMAND")
	}
	for _, r := range records {
		how := r.Outcome
		if r.Outcome == "failed" {
			how += fmt.Sprintf(" (%d)", r.Code)
		}
		cmd := []rune(commandLine(r.Args))
		if len(cmd) > 60 {
			cmd = append(cmd[:57], []rune("...")...)
		}
		job := r.Label
		if named {
			job += "\t" + cmp.Or(r.Name, "-")
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", r.ID, how, clock(r.Ended), job, homeShort(r.Dir), string(cmd))
	}
	tw.Flush()
}

// write prints one run's full record.
func (r jobRecord) write(w io.Writer) {
	fmt.Fprintf(w, "run %d (%s) %s, exit %d\n", r.ID, r.Label, r.Outcome, r.Code)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(name, format string, v ...any) {
		fmt.Fprintf(tw, "  %s\t"+format+"\n", append([]any{name}, v...)...)
	}
	if r.Name != "" {
		row("name", "%s", r.Name)
	}
	row("command", "%s", commandLine(r.Args))
	row("dir", "%s", r.Dir)
	by := ""
	if r.PID > 0 {
		by = fmt.Sprintf(" by pid %d", r.PID)
	}
	row("submitted", "%s%s", clock(r.Submitted), by)
	if r.Started != nil {
		row("started", "%s, %s after submission", clock(*r.Started), r.Started.Sub(r.Submitted).Round(time.Second))
		row("ended", "%s, ran %s", clock(r.Ended), r.Ended.Sub(*r.Started).Round(time.Second))
	} else {
		row("started", "never")
		row("ended", "%s, %s after submission", clock(r.Ended), r.Ended.Sub(r.Submitted).Round(time.Second))
	}
	if text := waitsText(r.WaitsMS); text != "" {
		row("waited for", "%s", text)
	}
	if r.Solo {
		row("solo", "yes")
	}
	if r.Weight > 1 {
		row("weight", "%d", r.Weight)
	}
	tasks := fmt.Sprintf("%d: %d done, %d failed", r.Count, r.Done, r.Failed)
	if text := okText(r.OkExits); text != "" {
		tasks = fmt.Sprintf("%d: %d done (%s), %d failed", r.Count, r.Done, text, r.Failed)
	}
	if r.HandedOff > 0 {
		tasks += fmt.Sprintf(", %d handed off (set --last)", r.HandedOff)
	}
	row("tasks", "%s", tasks)
	if r.Reason != "" {
		row("reason", "%s", r.Reason)
	}
	if b := r.CancelledBy; b != nil {
		row("cancelled by", "pid %d in %s", b.PID, b.Dir)
	}
	if r.MemoryPeak > 0 {
		row("memory", "peak %s, p90 %s", bytesText(r.MemoryPeak), bytesText(r.MemoryP90))
	}
	tw.Flush()
}

// okText names the tasks that ended with a run --ok-exit code:
// "3 exited 134, 1 exited 2".
func okText(codes map[int]int) string {
	var out []string
	for _, code := range slices.Sorted(maps.Keys(codes)) {
		out = append(out, fmt.Sprintf("%d exited %d", codes[code], code))
	}
	return strings.Join(out, ", ")
}

func clock(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05") }

// homeShort writes the home directory as ~.
func homeShort(dir string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "/" && (dir == home || strings.HasPrefix(dir, home+"/")) {
		return "~" + dir[len(home):]
	}
	return dir
}

// commandLine joins argv as a shell would read it back.
func commandLine(args []string) string {
	words := make([]string, len(args))
	for i, a := range args {
		words[i] = a
		if a == "" || strings.ContainsFunc(a, func(r rune) bool { return !safeShellRune(r) }) {
			words[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

func safeShellRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=+,@%", r)
}
