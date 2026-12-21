package meter

/*
#include <libproc.h>
#include <stdlib.h>
#include <mach/mach_time.h>
#include <mach/mach.h>
#include <sys/resource.h>
#include <sys/proc.h>
#include <sys/sysctl.h>
#include <unistd.h>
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
// (if_data64: getifaddrs's if_data counts wrap at 4 GiB). Returns how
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

// A zombie has no getsid result on Darwin. It still has readable CPU
// time until wait transfers that time to its parent. Count it once.
static int family_id(int pid) {
 int sid = getsid(pid);
 if (sid >= 0) return sid;
 struct proc_bsdshortinfo info = {0};
 if (proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 1, &info, sizeof(info)) == sizeof(info)
     && info.pbsi_status == SZOMB && info.pbsi_ppid > 1) {
   return getsid(info.pbsi_ppid);
 }
 return -1;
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
			levels = append(levels, CoreClass{name, int(physical), int(logical)})
		}
	}
	return levels
}

func (r *Reading) add(sid, pid int) {
	var info C.cpu_sample
	version := C.cpu_ns(C.int(pid), &info)
	if version != 0 {
		r.addCPU(sid, pid, usage{start: uint64(info.start), self: time.Duration(info.self), children: time.Duration(info.children)})
	} else if pid != sid && C.gone(C.int(pid)) == 0 {
		// A live member with unreadable CPU invalidates this scan.
		r.sessions[sid][pid] = usage{}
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
func read(roots []int, withIO bool) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration), Memory: make(map[int]Footprint)}
	if withIO {
		r.IO = make(map[int]storage.Task, len(roots))
	}
	if len(roots) == 0 {
		return r, nil
	}
	ids := targets(roots)
	r.live = make(map[int]map[int]activity, len(roots))
	r.sessions = make(map[int]family, len(roots))
	n := int(C.proc_listallpids(nil, 0))
	if n <= 0 {
		return r, errors.New("cannot size process list")
	}
	pids := make([]C.int, n+128)
	n = int(C.proc_listallpids(unsafe.Pointer(&pids[0]), C.int(len(pids)*int(unsafe.Sizeof(pids[0])))))
	if n <= 0 || n >= len(pids) {
		return r, errors.New("incomplete process list")
	}
	// Read roots first to limit double accounting during wait().
	for _, pid := range roots {
		r.add(pid, pid)
	}
	for _, pid := range pids[:n] {
		if pid <= 1 || ids[int(pid)] {
			continue
		}
		sid := int(C.family_id(pid))
		if _, ok := r.CPU[sid]; !ok {
			continue
		}
		r.add(sid, int(pid))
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
	return Counters{uint64(busy), uint64(idle), int(n)}
}

// OOMKills is unavailable on macOS: memory status kills are not counted.
func OOMKills() (uint64, bool) { return 0, false }
