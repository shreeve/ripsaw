package meter

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOKitLib.h>
#include <libproc.h>
#include <stdlib.h>
#include <mach/mach_time.h>
#include <mach/mach.h>
#include <sys/resource.h>
#include <sys/proc.h>
#include <sys/sysctl.h>
#include <unistd.h>
#include <errno.h>
#include <net/if.h>
#include <net/route.h>
#include <net/if_types.h>

// cpu_loads reads every logical CPU's cumulative ticks, or NULL. The
// caller frees them with vm_deallocate.
static processor_cpu_load_info_t cpu_loads(natural_t *count, mach_msg_type_number_t *words) {
 processor_cpu_load_info_t loads;
 mach_port_t port = mach_host_self();
 kern_return_t result = host_processor_info(port, PROCESSOR_CPU_LOAD_INFO, count,
                            (processor_info_array_t *)&loads, words);
 mach_port_deallocate(mach_task_self(), port);
 return result == KERN_SUCCESS ? loads : NULL;
}

static uint64_t busy_ticks(processor_cpu_load_info_t load) {
 return (uint64_t)load->cpu_ticks[CPU_STATE_USER] + load->cpu_ticks[CPU_STATE_NICE] +
        load->cpu_ticks[CPU_STATE_SYSTEM];
}

static int host_ticks(uint64_t *busy, uint64_t *idle) {
 mach_msg_type_number_t words;
 natural_t count;
 processor_cpu_load_info_t loads = cpu_loads(&count, &words);
 if (loads == NULL) return 0;
 *busy = *idle = 0;
 for (natural_t i = 0; i < count; i++) {
  *busy += busy_ticks(&loads[i]);
  *idle += loads[i].cpu_ticks[CPU_STATE_IDLE];
 }
 vm_deallocate(mach_task_self(), (vm_address_t)loads, words * sizeof(integer_t));
 return count;
}

// runnable_threads is the kernel's 5 second average of threads running or
// ready to run, or -1. getloadavg starts at one minute.
static double runnable_threads(void) {
 host_load_info_data_t load;
 mach_msg_type_number_t count = HOST_LOAD_INFO_COUNT;
 mach_port_t port = mach_host_self();
 kern_return_t result = host_statistics(port, HOST_LOAD_INFO, (host_info_t)&load, &count);
 mach_port_deallocate(mach_task_self(), port);
 return result == KERN_SUCCESS ? (double)load.avenrun[0] / LOAD_SCALE : -1;
}

// core_kinds fills in each logical CPU's cluster letter from the device tree
// and returns the count, or 0 if any CPU below it has none.
static int core_kinds(char *kinds, int max) {
 io_registry_entry_t cpus = IORegistryEntryFromPath(0, "IODeviceTree:/cpus");
 io_iterator_t it = 0;
 if (!cpus) return 0;
 kern_return_t result = IORegistryEntryGetChildIterator(cpus, "IODeviceTree", &it);
 IOObjectRelease(cpus);
 if (result != KERN_SUCCESS) return 0;
 int n = 0;
 io_object_t cpu;
 while ((cpu = IOIteratorNext(it))) {
  CFTypeRef id = IORegistryEntryCreateCFProperty(cpu, CFSTR("logical-cpu-id"), NULL, 0);
  CFTypeRef type = IORegistryEntryCreateCFProperty(cpu, CFSTR("cluster-type"), NULL, 0);
  int i = -1;
  if (id && CFGetTypeID(id) == CFNumberGetTypeID()) CFNumberGetValue(id, kCFNumberIntType, &i);
  if (i >= 0 && i < max && type && CFGetTypeID(type) == CFDataGetTypeID() && CFDataGetLength(type) > 0) {
   kinds[i] = *CFDataGetBytePtr(type);
   if (i >= n) n = i + 1;
  }
  if (id) CFRelease(id);
  if (type) CFRelease(type);
  IOObjectRelease(cpu);
 }
 IOObjectRelease(it);
 for (int i = 0; i < n; i++) if (!kinds[i]) return 0;
 return n;
}

// cpu_ticks fills each logical CPU's busy and idle ticks, at most max CPUs,
// and returns how many the host has, 0 on failure.
static int cpu_ticks(uint64_t *busy, uint64_t *idle, int max) {
 mach_msg_type_number_t words;
 natural_t count;
 processor_cpu_load_info_t loads = cpu_loads(&count, &words);
 if (loads == NULL) return 0;
 for (natural_t i = 0; i < count && i < (natural_t)max; i++) {
  busy[i] = busy_ticks(&loads[i]);
  idle[i] = loads[i].cpu_ticks[CPU_STATE_IDLE];
 }
 vm_deallocate(mach_task_self(), (vm_address_t)loads, words * sizeof(integer_t));
 return count;
}

// net_bytes fills each up Ethernet, Wi-Fi or cellular adapter's index and 64-bit
// received and sent byte counts, at most max, from the routing sysctl
// (if_data64: getifaddrs's if_data counts wrap at 4 GB). Returns how
// many, or -1.
static int net_bytes(uint64_t *index, uint64_t *rx, uint64_t *tx, int max) {
 int mib[] = {CTL_NET, PF_ROUTE, 0, 0, NET_RT_IFLIST2, 0};
 size_t len = 0;
 if (sysctl(mib, 6, NULL, &len, NULL, 0) != 0) return -1;
 len += len / 8 + 4096; // adapters may appear between the two calls
 char *buf = malloc(len);
 if (buf == NULL) return -1;
 if (sysctl(mib, 6, buf, &len, NULL, 0) != 0) { free(buf); return -1; }
 int n = 0;
 for (char *p = buf; p + sizeof(struct if_msghdr) <= buf + len; ) {
  struct if_msghdr *m = (struct if_msghdr *)p;
  if (m->ifm_msglen == 0) break;
  if (m->ifm_type == RTM_IFINFO2 && p + sizeof(struct if_msghdr2) <= buf + len) {
   struct if_msghdr2 *m2 = (struct if_msghdr2 *)p;
   // Tunnels (utun), bridges and loopback carry traffic an adapter
   // already counted, as Linux leaves out virtual devices.
   unsigned char type = m2->ifm_data.ifi_type;
   if ((m2->ifm_flags & IFF_UP) && !(m2->ifm_flags & IFF_LOOPBACK) &&
       (type == IFT_ETHER || type == IFT_CELLULAR)) {
    if (n >= max) { n = -1; break; }
    index[n] = m2->ifm_index;
    rx[n] = m2->ifm_data.ifi_ibytes;
    tx[n] = m2->ifm_data.ifi_obytes;
    n++;
   }
  }
  p += m->ifm_msglen;
 }
 free(buf);
 return n;
}

typedef struct {
 int pid, ppid, pgid;
 uint64_t start; // microseconds since the epoch, for PID reuse
} proc_row;

// proc_table reads the whole process table in one sysctl into *buf, which
// the caller keeps between calls; it grows only when the table outgrows
// it, at most three times, each followed by a read. Returns how many
// processes there are, or -1.
static int proc_table(struct kinfo_proc **buf, size_t *cap) {
 int mib[] = {CTL_KERN, KERN_PROC, KERN_PROC_ALL, 0};
 for (int attempt = 0;; attempt++) {
  size_t len = *cap;
  if (*buf != NULL) {
   if (sysctl(mib, 4, *buf, &len, NULL, 0) == 0) return (int)(len / sizeof(struct kinfo_proc));
   if (errno != ENOMEM) return -1;
  }
  if (attempt == 3) return -1;
  len = 0;
  if (sysctl(mib, 4, NULL, &len, NULL, 0) != 0) return -1;
  len += len / 8 + 64 * sizeof(struct kinfo_proc); // room for processes that start later
  struct kinfo_proc *grown = realloc(*buf, len);
  if (grown == NULL) return -1;
  *buf = grown;
  *cap = len;
 }
}

// proc_rows copies each process's parent, group and start time.
static void proc_rows(const struct kinfo_proc *kp, int n, proc_row *rows) {
 for (int i = 0; i < n; i++) {
  rows[i].pid = kp[i].kp_proc.p_pid;
  rows[i].ppid = kp[i].kp_eproc.e_ppid;
  rows[i].pgid = kp[i].kp_eproc.e_pgid;
  rows[i].start = (uint64_t)kp[i].kp_proc.p_starttime.tv_sec * 1000000 + kp[i].kp_proc.p_starttime.tv_usec;
 }
}

static int gone(int pid) {
 struct kinfo_proc info = {0};
 int name[] = {CTL_KERN, KERN_PROC, KERN_PROC_PID, pid};
 size_t size = sizeof(info);
 return sysctl(name, 4, &info, &size, NULL, 0) == 0 && size == 0;
}

static int pressure(void) {
 int level = 0;
 size_t size = sizeof(level);
 if (sysctlbyname("kern.memorystatus_vm_pressure_level", &level, &size, NULL, 0) != 0) return -1;
 if (size != sizeof(level)) return -1;
 return level;
}

// Memory that new work can use without paging anything out: free pages
// (speculative ones included), and pages the kernel drops without writing
// them anywhere.
static int available(uint64_t *bytes) {
 vm_statistics64_data_t vm;
 mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
 mach_port_t port = mach_host_self();
 kern_return_t result = host_statistics64(port, HOST_VM_INFO64, (host_info64_t)&vm, &count);
 mach_port_deallocate(mach_task_self(), port);
 if (result != KERN_SUCCESS) return 0;
 *bytes = ((uint64_t)vm.free_count + vm.purgeable_count + vm.external_page_count) * vm_kernel_page_size;
 return 1;
}

typedef struct {
 uint64_t children, self, runnable, start, rd, wr, phys;
} cpu_sample;

// V4 adds runnable time for live threads. Older systems can still bill CPU
// with V1. Both versions include reaped children in separate counters.
static int cpu_ns(int pid, cpu_sample *out) {
 mach_timebase_info_data_t scale;
 if (mach_timebase_info(&scale) != KERN_SUCCESS) return 0;
 uint64_t ticks;
 #ifdef RUSAGE_INFO_V4
 struct rusage_info_v4 v4 = {0};
 if (!proc_pid_rusage(pid, RUSAGE_INFO_V4, (rusage_info_t *)&v4)) {
  ticks = v4.ri_user_time + v4.ri_system_time;
  out->self = (__uint128_t)ticks * scale.numer / scale.denom;
  out->runnable = (__uint128_t)v4.ri_runnable_time * scale.numer / scale.denom;
  out->start = v4.ri_proc_start_abstime;
  out->rd=v4.ri_diskio_bytesread;
  out->wr=v4.ri_diskio_byteswritten;
  out->phys=v4.ri_phys_footprint;
  ticks = v4.ri_child_user_time + v4.ri_child_system_time;
  out->children = (__uint128_t)ticks * scale.numer / scale.denom;
  return 4;
 }
 #endif
 struct rusage_info_v1 v1 = {0};
 if (proc_pid_rusage(pid, RUSAGE_INFO_V1, (rusage_info_t *)&v1)) return 0;
 out->start = v1.ri_proc_start_abstime;
 out->phys = v1.ri_phys_footprint;
 ticks = v1.ri_user_time + v1.ri_system_time;
 out->self = (__uint128_t)ticks * scale.numer / scale.denom;
 ticks = v1.ri_child_user_time + v1.ri_child_system_time;
 out->children = (__uint128_t)ticks * scale.numer / scale.denom;
 return 1;
}
*/
import "C"
import (
	"errors"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/shreeve/ripsaw/internal/pressure"
	"github.com/shreeve/ripsaw/internal/storage"
)

func departed(pid int, start uint64) bool {
	if C.gone(C.int(pid)) != 0 {
		return true
	}
	var info C.cpu_sample
	return C.cpu_ns(C.int(pid), &info) != 0 && info.start != 0 && uint64(info.start) != start
}

func ReadPressure() pressure.Reading {
	return pressure.Darwin(int(C.pressure()))
}

const demandSource = "ri_runnable_time"

// Darwin provides runnable time in the same call as CPU time.
func NewProbe() Probe { return nil }

func CoreClasses() []CoreClass {
	n, _ := syscall.SysctlUint32("hw.nperflevels")
	var levels []CoreClass
	for i := 0; i < int(n); i++ {
		prefix := "hw.perflevel" + strconv.Itoa(i) + "."
		name, _ := syscall.Sysctl(prefix + "name")
		physical, _ := syscall.SysctlUint32(prefix + "physicalcpu")
		logical, _ := syscall.SysctlUint32(prefix + "logicalcpu")
		if name != "" && physical > 0 && logical > 0 {
			levels = append(levels, CoreClass{Name: name, Physical: int(physical), Logical: int(logical)})
		}
	}
	kinds := make([]byte, 512)
	n = uint32(C.core_kinds((*C.char)(unsafe.Pointer(&kinds[0])), C.int(len(kinds))))
	return placeCores(levels, kinds[:n])
}

// placeCores gives each level its CPUs from the cluster letter of every CPU.
// macOS names the levels, fastest first, but not their CPUs, and the letters
// but not their names: on an M5 Pro the Super cores are P and the
// Performance cores M. The letters rank P, M, E. Unless that ranking has
// exactly the levels' sizes, no level gets CPUs.
func placeCores(levels []CoreClass, kinds []byte) []CoreClass {
	var groups [][]int
	placed := 0
	for _, kind := range []byte("PME") {
		var cpus []int
		for i, k := range kinds {
			if k == kind {
				cpus = append(cpus, i)
			}
		}
		if cpus != nil {
			groups = append(groups, cpus)
			placed += len(cpus)
		}
	}
	if len(groups) != len(levels) || placed != len(kinds) {
		return levels
	}
	for i := range levels {
		if len(groups[i]) != levels[i].Logical {
			return levels
		}
	}
	for i := range levels {
		levels[i].CPUs = groups[i]
	}
	return levels
}

func (r *Reading) add(sid, pid int) {
	var info C.cpu_sample
	version := C.cpu_ns(C.int(pid), &info)
	if version != 0 {
		r.addCPU(sid, pid, usage{start: uint64(info.start), self: time.Duration(info.self), children: time.Duration(info.children)})
	} else if pid != sid && C.gone(C.int(pid)) == 0 {
		if int(C.getsid(C.pid_t(pid))) == sid {
			// A live session member with unreadable CPU invalidates this scan.
			r.sessions[sid][pid] = usage{}
		} else {
			// One outside the session, such as a setsid child that ran a
			// setuid program, stays uncounted from here, as if it had
			// left: its CPU so far stays in the total.
			if r.unreadable == nil {
				r.unreadable = make(map[int]bool)
			}
			r.unreadable[pid] = true
		}
	}
	if version != 0 && r.Memory != nil {
		f := r.Memory[sid]
		f.Bytes += uint64(info.phys)
		f.PIDs = append(f.PIDs, pid)
		r.Memory[sid] = f
	}
	if r.live[sid] == nil {
		r.live[sid] = make(map[int]activity)
	}
	if version != 4 {
		r.live[sid][pid] = activity{}
		return
	}
	if r.IO != nil && info.start != 0 {
		task := r.IO[sid]
		if task.Members == nil {
			task.Members = make(map[int]storage.Member)
		}
		if pid == sid {
			task.Identity = uint64(info.start)
		}
		task.Members[pid] = storage.Member{Start: uint64(info.start), Bytes: storage.Amount{Read: uint64(info.rd), Write: uint64(info.wr)}}
		r.IO[sid] = task
	}
	// A missing V4 observation has a zero identity and cannot match.
	r.live[sid][pid] = activity{uint64(info.start), time.Duration(info.self), time.Duration(info.runnable)}
}

func Read(roots []int) (Reading, error)      { return read(roots, false) }
func ReadForIO(roots []int) (Reading, error) { return read(roots, true) }

// kept remembers task members across samples (see lineage).
var kept lineage

// The process table's buffers, kept between samples: a host with more
// processes than a fresh buffer holds read the table twice and allocated
// about 1.3 MB every 100 ms.
var table struct {
	sync.Mutex
	kinfo *C.struct_kinfo_proc
	size  C.size_t
	rows  []C.proc_row
	small int // reads in a row that used under a quarter of kinfo
}

// shrinkAfter is how many reads in a row, about a minute of samples, may
// use under a quarter of the buffer before it is freed: a one-off spike to
// 10,000 processes would otherwise keep about 7 MB for the pool's life.
const shrinkAfter = 600

func processTable() ([]proc, error) {
	table.Lock()
	defer table.Unlock()
	n := int(C.proc_table(&table.kinfo, &table.size))
	if n <= 0 {
		return nil, errors.New("cannot read process table")
	}
	if len(table.rows) < n {
		table.rows = make([]C.proc_row, n+256)
	}
	C.proc_rows(table.kinfo, C.int(n), &table.rows[0])
	out := make([]proc, n)
	for i, row := range table.rows[:n] {
		out[i] = proc{pid: int(row.pid), ppid: int(row.ppid), pgid: int(row.pgid), start: uint64(row.start)}
	}
	table.small++
	if 4*C.size_t(n)*C.sizeof_struct_kinfo_proc >= table.size {
		table.small = 0
	}
	if table.small >= shrinkAfter {
		releaseTable()
	}
	return out, nil
}

// releaseTable frees the process table's buffers, with table locked. The
// next read sizes a buffer for the table as it is then.
func releaseTable() {
	C.free(unsafe.Pointer(table.kinfo))
	table.kinfo, table.size, table.rows, table.small = nil, 0, nil, 0
}

func read(roots []int, withIO bool) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration), Memory: make(map[int]Footprint)}
	if withIO {
		r.IO = make(map[int]storage.Task, len(roots))
	}
	if len(roots) == 0 {
		return r, nil
	}
	r.live = make(map[int]map[int]activity, len(roots))
	r.sessions = make(map[int]family, len(roots))
	procs, err := processTable()
	if err != nil {
		return r, err
	}
	for _, m := range kept.assign(procs, roots, func(pid int) int { return int(C.getsid(C.pid_t(pid))) }) {
		if m.pid == m.root {
			r.add(m.root, m.pid)
		} else if _, ok := r.CPU[m.root]; ok {
			r.add(m.root, m.pid)
		}
	}
	return r, nil
}

// AvailableMemory is free memory plus clean file cache and purgeable pages.
func AvailableMemory() (uint64, bool) {
	var n C.uint64_t
	if C.available(&n) == 0 {
		return 0, false
	}
	return uint64(n), true
}

// HostMemory is the Mac's RAM and AvailableMemory, for observers.
func HostMemory() (total, available uint64, ok bool) {
	total = PhysicalMemory()
	available, ok = AvailableMemory()
	return total, min(available, total), ok && total > 0
}

// PhysicalMemory is the Mac's RAM in bytes, or 0 when unreadable.
func PhysicalMemory() uint64 {
	var n C.uint64_t
	size := C.size_t(unsafe.Sizeof(n))
	name := C.CString("hw.memsize")
	defer C.free(unsafe.Pointer(name))
	if C.sysctlbyname(name, unsafe.Pointer(&n), &size, nil, 0) != 0 {
		return 0
	}
	return uint64(n)
}

// CPUTicks reads each logical CPU's cumulative busy and idle ticks, in
// CPU order: busy is user, nice and system time, as in ReadHost.
func CPUTicks() (busy, idle []uint64, err error) {
	// The host's count is the logical CPU count; read again if it is not.
	for size := max(1, runtime.NumCPU()); size <= 4096; {
		busy, idle = make([]uint64, size), make([]uint64, size)
		n := int(C.cpu_ticks((*C.uint64_t)(unsafe.Pointer(&busy[0])), (*C.uint64_t)(unsafe.Pointer(&idle[0])), C.int(size)))
		if n == 0 {
			break
		}
		if n <= size {
			return busy[:n], idle[:n], nil
		}
		size = n
	}
	return nil, nil, errors.New("per-CPU ticks unavailable")
}

// NetBytes reads each up Ethernet, Wi-Fi or cellular adapter's cumulative
// received and sent bytes, by interface index. false if unreadable.
func NetBytes() (map[string][2]uint64, bool) {
	const most = 1024
	index, rx, tx := make([]C.uint64_t, most), make([]C.uint64_t, most), make([]C.uint64_t, most)
	n := int(C.net_bytes(&index[0], &rx[0], &tx[0], most))
	if n < 0 {
		return nil, false
	}
	out := make(map[string][2]uint64, n)
	for k := range n {
		out[strconv.FormatUint(uint64(index[k]), 10)] = [2]uint64{uint64(rx[k]), uint64(tx[k])}
	}
	return out, true
}

func ReadHost() Counters {
	var busy, idle C.uint64_t
	n := C.host_ticks(&busy, &idle)
	if n == 0 {
		return Counters{}
	}
	return Counters{busy: uint64(busy), idle: uint64(idle), cpus: int(n), runnable: float64(C.runnable_threads()), averaged: true}
}

// OOMKills is unavailable on macOS: memory status kills are not counted.
func OOMKills() (uint64, bool) { return 0, false }

// LoadAverage is the kernel's load average over 1, 5 and 15 minutes, or nil.
func LoadAverage() *[3]float64 {
	var load [3]C.double
	if C.getloadavg(&load[0], 3) != 3 {
		return nil
	}
	return &[3]float64{float64(load[0]), float64(load[1]), float64(load[2])}
}
