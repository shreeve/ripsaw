package pool

// Disk space admission. A job that declares how much one task may write
// (run --disk-need) starts a task only while the filesystem of its working
// directory has that much free, beyond what running tasks may still write
// there and the reserve (SpaceReserve). The pool cannot see what a task writes, so each
// running task with a need sets aside its whole need until it exits. That
// counts what it has already written twice, which can delay a start but
// never fill the disk. Jobs on different filesystems never hold each other.
//
// Jobs with a need on one filesystem start in the usual fair order. While
// the first of them with no task running does not fit, the others wait
// behind it, as for memory: a stream of small builds cannot take every
// freed gigabyte from a larger one. It holds no one if it would not fit even
// once the running tasks with a need exit. A job with a memory need too
// keeps both turns while either need holds it (chooseFirstHeld).
//
// This is not the disk I/O guard (disk.go), which paces starts after I/O
// stalls. Jobs without a need are never held for disk space. The server
// reads a new job's filesystem when the job arrives; without a reading a
// start never waits. With the default reserve, an empty pool waits only
// until the need itself fits; a reserve set with set --disk-reserve holds
// in an empty pool too, since it keeps room for writers outside the pool.

// DiskSpace is the hold reason while a declared disk need does not fit.
const DiskSpace = "disk space"

// DiskTurn is the hold reason behind the first job held for disk space on
// the same filesystem.
const DiskTurn = "disk turn"

// MaxDiskNeed bounds a declared need, so sums over live tasks cannot
// overflow.
const MaxDiskNeed = 1 << 50

// SpaceMargin is the default reserve, kept free beyond every need: for the
// system's own files, such as swap on macOS, and for writers outside the
// pool between readings.
const SpaceMargin = 2 << 30

// SetSpaceReserve sets what stays free beyond every disk need, on each
// filesystem; zero restores SpaceMargin. A host whose disk is shared with
// work outside the pool, such as builds that leave caches behind, keeps
// that room for them.
func (p *Pool) SetSpaceReserve(n uint64) {
	p.reserve = min(n, MaxDiskNeed)
	p.chooseFirstHeld()
}

// SpaceReserve is what stays free beyond every disk need.
func (p *Pool) SpaceReserve() uint64 {
	if p.reserve > 0 {
		return p.reserve
	}
	return SpaceMargin
}

// SetSpace records the latest free space by filesystem device, for the
// filesystems that hold the working directory of a job with a disk need.
// A device missing from free has no reading.
func (p *Pool) SetSpace(free map[uint64]uint64) {
	p.space = free
	p.chooseFirstHeld()
}

// FreeSpace is the latest reading of free space on the job's filesystem,
// and what running tasks with a disk need set aside there.
func (p *Pool) FreeSpace(j *Job) (free, setAside uint64, ok bool) {
	free, ok = p.space[j.DiskDevice]
	return free, p.SetAside(j.DiskDevice), ok
}

// SetAside is the disk need of every running task on the filesystem.
func (p *Pool) SetAside(device uint64) uint64 {
	var total uint64
	for t := range p.Live {
		if t.Job.DiskNeed > 0 && t.Job.DiskDevice == device {
			total += t.Job.DiskNeed
		}
	}
	return total
}

// spaceBlock holds a start whose disk need does not fit, and starts with a
// need on the same filesystem behind the first job held there. An empty
// pool drops the default margin: a need that does not fit in free space
// would fail its task, and nothing else guards the disk. A reserve that was
// set stays, as it promises room to others.
func (p *Pool) spaceBlock(j *Job) string {
	free, ok := p.space[j.DiskDevice]
	if j.DiskNeed == 0 || j.Waiting() == 0 || !ok {
		return ""
	}
	if first := p.spaceFirst[j.DiskDevice]; first != nil && first != j && first.Waiting() > 0 {
		return DiskTurn
	}
	margin := p.SpaceReserve()
	if len(p.Live) == 0 && p.reserve == 0 {
		margin = 0
	}
	if free < p.SetAside(j.DiskDevice)+j.DiskNeed+margin {
		return DiskSpace
	}
	return ""
}
