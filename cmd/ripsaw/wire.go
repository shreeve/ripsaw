package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// The socket lives in a private directory. Commands, environment, cwd and stdio
// travel once per batch. The pool never spools the request to disk.
type request struct {
	Release    string `json:",omitempty"`
	Revision   string `json:",omitempty"`
	Digest     string `json:",omitempty"`
	IntervalMS int64  `json:",omitempty"`
	Changes    changes
	Op         string
	ID         int
	Spec       pool.Spec
	Path, Dir  string
	Args, Env  []string
	Timeout    time.Duration
	MemoryMax  int64  `json:",omitempty"`
	Why        string `json:",omitempty"`
	Affinity   string `json:",omitempty"` // requested CPU list for status, applied by the worker
	Reserve    string `json:",omitempty"` // CPUs a solo reserves, where the pool can pin others away
	Detach     bool   `json:",omitempty"`
	// A slice of a larger batch, from a fan-out: RIPSAW_INDEX counts from
	// IndexBase+1 and RIPSAW_COUNT is CountTotal.
	IndexBase  int `json:",omitempty"`
	CountTotal int `json:",omitempty"`
	// Tasks in the whole job, over all its runs (run --job-total). Only for
	// showing progress, so an older pool may ignore it.
	JobTotal int `json:",omitempty"`
	// Exit codes that count as success for this run (run --ok-exit), 1 to
	// 255, unless the pool itself produced the code.
	OkExit   []int `json:",omitempty"`
	Progress bool
	Notices  bool // understands intermediate notices without progress updates
	Receipt  bool `json:",omitempty"` // wants its job ID before the result

	chunk bool // a fan-out's chunk: mark the admission on stderr
}

func (r request) limited() bool { return r.MemoryMax != 0 || r.Spec.MaxLabel != 0 }

type reply struct {
	Retry    bool     `json:"retry,omitempty"`
	Reload   bool     `json:"reload,omitempty"`
	Pending  bool     `json:"pending,omitempty"`
	Detached *receipt `json:"detached,omitempty"`
	Notice   string   `json:"notice,omitempty"`
	More     bool     `json:"more,omitempty"`
	Error    string   `json:"error,omitempty"`
	Code     int      `json:"code,omitempty"`
	// An attached job that ends before every task started names itself
	// and the count. Older clients ignore both.
	Job       int       `json:"job,omitempty"`
	Unstarted int       `json:"unstarted,omitempty"`
	Accepted  int       `json:"accepted,omitempty"` // job ID, sent first to a client that asked for it
	Status    *snapshot `json:"status,omitempty"`
	Update    *jobView  `json:"progress,omitempty"`
	// Prerequisites of a final reply as they finished, for result.json.
	After []afterResult `json:"after,omitempty"`
	// A final reply's limits as they ended, and inputs that never started.
	Max        int    `json:"max,omitempty"`
	MaxLabel   int    `json:"max_label,omitempty"`
	MemoryNeed uint64 `json:"memory_need_bytes,omitempty"`
	Cancelled  int    `json:"cancelled,omitempty"`

	// What set --run --last left out, and how to submit it elsewhere.
	Handoff *handoffView `json:"handoff,omitempty"`

	// A jobserver's reading of the pool's CPUs.
	CPU *cpuReading `json:"cpu,omitempty"`
}

func endpoint() (string, error) { return poolEndpoint(true) }

func poolEndpoint(create bool) (string, error) {
	dir := os.Getenv("RIPSAW_HOME")
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "ripsaw")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if create {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("%s must be a private directory owned by you (0700)", dir)
	}
	path := filepath.Join(dir, "pool.sock")
	if len(path) >= len(syscall.RawSockaddrUnix{}.Path) {
		return "", errors.New("socket path too long, use a shorter RIPSAW_HOME")
	}
	return path, nil
}

func listen(path string) (*net.UnixListener, *os.File, error) {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, nil, fmt.Errorf("pool already running or lock unavailable: %w", err)
	}
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		lock.Close()
		return nil, nil, err
	}
	return l, lock, nil
}

func connect(path string, auto bool) (*net.UnixConn, error) {
	dial := func() (*net.UnixConn, error) {
		return net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	}
	conn, err := dial()
	if err == nil || !auto || (!errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED)) {
		return conn, err
	}
	if err = startBackground(path); err != nil {
		return nil, err
	}
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
		if conn, err = dial(); err == nil {
			return conn, nil
		}
	}
	return nil, fmt.Errorf("pool did not start at %s: %w", path, err)
}

const protocol = 1

func send(c *net.UnixConn, r request) error {
	// Fail the entire change on an older server, including any CPU edits.
	// A plain "set" could silently ignore a new JSON field.
	if r.Op == "set" && r.Changes.Disk != nil {
		r.Op = "set-disk"
	}
	if r.Op == "set" || r.Op == "set-disk" {
		if r.Changes.DiskReserve != nil {
			r.Op = "set-reserve"
		}
	}
	// An older pool would apply a --max beside the need and ignore the need.
	if r.Op == "set" && r.Changes.JobNeed != nil {
		r.Op = "set-need"
	}
	if r.Op == "set" && (r.Changes.JobMax != nil || r.Changes.LabelMax != nil) {
		r.Op = "set-job"
	}
	// An older pool must not apply the rest of a change without these.
	if r.Op != "status" && r.Changes.weights() {
		r.Op = "set-weights"
	}
	var rights []byte
	run := r.Op == "run"
	if r.Op == "run" && r.Detach {
		// The caller may go away. The pool supplies its own stdio.
		r.Op = "detach"
		if len(r.Spec.After) > 0 {
			r.Op = "detach-after"
		}
	} else if r.Op == "run" {
		rights = syscall.UnixRights(0, 1, 2)
		r.Notices, r.Receipt = true, true
		// Older pools must reject this request, never silently run a
		// timing-sensitive command with other jobs.
		// A pool that ignores unknown JSON fields must never start a job
		// before its prerequisites. The new pool reads every field.
		if len(r.Spec.After) > 0 {
			r.Op = "after"
		} else if r.Why != "" {
			r.Op = "solo-reason"
		} else if r.limited() {
			// A pool that ignores unknown JSON fields must never run an
			// unlimited task when the client asked for a hard limit.
			r.Op = "limited"
		} else if r.Spec.Solo {
			r.Op = "solo"
		}
	}
	// A pool that reads --memory-need reads every field above, and an
	// older pool must not ignore the need. Likewise for --disk-need.
	if run && r.Spec.MemoryNeed != 0 {
		r.Op = "need"
	}
	if run && r.Spec.DiskNeed != 0 {
		r.Op = "disk-need"
	}
	// An older pool must not number a slice from 1.
	if run && (r.IndexBase != 0 || r.CountTotal != 0) {
		r.Op = "slice"
	}
	// An older pool would count an ok exit code as a failure.
	if run && len(r.OkExit) > 0 {
		r.Op = "ok-exit"
	}
	// An older pool would ignore --last and start every task.
	if r.Op == "set" && r.Changes.JobLast != nil {
		r.Op = "set-last"
	}
	if _, _, err := c.WriteMsgUnix([]byte{protocol}, rights, nil); err != nil {
		return err
	}
	return json.NewEncoder(c).Encode(r)
}

type client struct {
	request
	conn               *net.UnixConn
	files              []*os.File
	outputDir          string
	out                chan reply
	broken             atomic.Bool // a write failed, so the stream may hold a partial message
	accepted, received time.Time   // server-local trace only
}

// pid is the process that sent a request, or 0 if the kernel cannot say.
func (c *client) pid() int {
	if c.conn == nil {
		return 0
	}
	raw, err := c.conn.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	raw.Control(func(fd uintptr) { pid, err = peerPID(int(fd)) })
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// peer names the process that sent a request, for the pool's log and the
// cancelled job's client. Empty if the kernel cannot say.
func (c *client) peer() string {
	if pid := c.pid(); pid > 0 {
		return fmt.Sprintf(" from pid %d", pid)
	}
	return ""
}

func (c *client) closeFiles() {
	for _, f := range c.files {
		f.Close()
	}
	c.files = nil
}

func (c *client) receive() error {
	conn := c.conn
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	var head [1]byte
	buf := make([]byte, syscall.CmsgSpace(3*4))
	n, oob, flags, _, err := conn.ReadMsgUnix(head[:], buf)
	if err != nil {
		return err
	}
	msgs, err := syscall.ParseSocketControlMessage(buf[:oob])
	if err != nil {
		return err
	}
	for i := range msgs {
		fds, err := syscall.ParseUnixRights(&msgs[i])
		if err != nil {
			return err
		}
		for _, fd := range fds {
			c.files = append(c.files, os.NewFile(uintptr(fd), "client stdio"))
		}
	}
	if n != 1 || head[0] != protocol || flags&syscall.MSG_CTRUNC != 0 {
		return errors.New("incompatible protocol or truncated stdio")
	}
	if err := json.NewDecoder(io.LimitReader(conn, 16<<20)).Decode(&c.request); err != nil {
		return err
	}
	if c.Op == "set-disk" || c.Op == "set-reserve" {
		c.Op = "set"
	}
	if c.Op == "set-weights" {
		c.Op = "set"
		if c.Changes.JobNeed != nil || c.Changes.JobMax != nil || c.Changes.LabelMax != nil {
			c.Op = "set-job"
		}
	}
	if c.Op == "need" || c.Op == "disk-need" || c.Op == "slice" || c.Op == "ok-exit" {
		c.Op = "run" // the request's own Detach applies
	} else {
		c.Detach = c.Op == "detach" || c.Op == "detach-after"
	}
	if c.Op == "solo" || c.Op == "solo-reason" {
		c.Op, c.Spec.Solo = "run", true
	}
	if c.Op == "limited" || c.Op == "after" || c.Detach {
		c.Op = "run"
	}
	if c.Op == "run" {
		want := 3
		if c.Detach {
			want = 0
			c.Notices = false
		}
		if len(c.files) != want || len(c.Args) == 0 || c.Path == "" || !filepath.IsAbs(c.Dir) {
			return errors.New("invalid run request")
		}
		return validate(c.request)
	}
	if len(c.files) != 0 {
		return errors.New("unexpected file descriptors")
	}
	return nil
}

// countTotal is RIPSAW_COUNT: the whole batch a slice belongs to.
func (r request) countTotal() int {
	if r.CountTotal != 0 {
		return r.CountTotal
	}
	return r.IndexBase + r.Spec.Count
}

// single says the run was submitted as one task, not a batch or a slice of
// one: its client exits with the task's own code. A run that set --last
// cuts to one task, or a one-task chunk of a fan-out, is still a batch.
func (r request) single() bool {
	return r.Spec.Count == 1 && r.IndexBase == 0 && r.CountTotal == 0
}
