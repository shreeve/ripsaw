package meter

import "sync"

// proc is one row of the process table.
type proc struct {
	pid, ppid, pgid int
	start           uint64 // identity against PID reuse
}

// member is one process to read for a task root.
type member struct{ root, pid int }

// lineage finds a task's processes on a host without delegated cgroups.
// A task is its root, everything below the root by parent links, every
// process in the root's session or process group, and every process
// that was once a member and has not exited since. The session alone
// missed descendants that call setsid (Python's start_new_session, an
// sshd's sessions), and the tree alone misses workers whose parent
// exited, which macOS hands to launchd. A remembered member keeps its
// task after its parent exits, until it exits too.
type lineage struct {
	mu   sync.Mutex
	seen map[int]owner
}

// owner identifies a process and its task root by start time, so a
// reused PID inherits nothing.
type owner struct {
	root             int
	start, rootStart uint64
}

// assign lists the processes to read: each root first, then its tree,
// parents before children, then members found outside every root's tree
// with their trees. session returns a process's session ID, or -1, and
// is called only for processes outside every root's tree that started
// no earlier than the oldest root.
func (l *lineage) assign(table []proc, roots []int, session func(pid int) int) []member {
	isRoot := targets(roots)
	byPID := make(map[int]proc, len(table))
	children := make(map[int][]int, len(table)/2)
	for _, p := range table {
		if p.pid <= 1 {
			continue
		}
		byPID[p.pid] = p
		children[p.ppid] = append(children[p.ppid], p.pid)
	}
	owned := make(map[int]int, 4*len(roots))
	out := make([]member, 0, 4*len(roots))
	// Read roots first to limit double accounting during wait().
	for _, root := range roots {
		owned[root] = root
		out = append(out, member{root, root})
	}
	walk := func(root, from int) {
		for queue := []int{from}; len(queue) > 0; queue = queue[1:] {
			for _, c := range children[queue[0]] {
				if _, ok := owned[c]; ok || isRoot[c] {
					continue
				}
				owned[c] = root
				out = append(out, member{root, c})
				queue = append(queue, c)
			}
		}
	}
	for _, root := range roots {
		walk(root, root)
	}
	// A session member started after its session's root. Most processes
	// on a Mac are older than every task and need no getsid.
	// A root missing from the table (it exited since the pool listed it)
	// has no session members to find.
	var oldest uint64
	for _, root := range roots {
		if p, ok := byPID[root]; ok && (oldest == 0 || p.start < oldest) {
			oldest = p.start
		}
	}
	if oldest == 0 {
		oldest = ^uint64(0)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range table {
		if _, ok := owned[p.pid]; ok || p.pid <= 1 {
			continue
		}
		root := 0
		if o, ok := l.seen[p.pid]; ok && o.start == p.start && isRoot[o.root] && o.rootStart != 0 && byPID[o.root].start == o.rootStart {
			root = o.root
		} else if isRoot[p.pgid] {
			// A process group never spans sessions: this is a session member.
			root = p.pgid
		} else if p.start < oldest {
			continue
		} else if sid := session(p.pid); sid > 1 && isRoot[sid] {
			root = sid
		}
		if root == 0 {
			continue
		}
		owned[p.pid] = root
		out = append(out, member{root, p.pid})
		walk(root, p.pid)
	}
	seen := make(map[int]owner, len(out))
	for _, m := range out {
		p, ok := byPID[m.pid]
		if m.pid == m.root || !ok {
			continue
		}
		seen[m.pid] = owner{m.root, p.start, byPID[m.root].start}
	}
	// Keep what other callers' roots remembered while it lives.
	for pid, o := range l.seen {
		if _, ok := seen[pid]; !ok && byPID[pid].start == o.start && o.start != 0 {
			seen[pid] = o
		}
	}
	l.seen = seen
	return out
}
