package meter

/*
#include <libproc.h>
#include <mach/mach_time.h>
#include <mach/mach.h>
#include <sys/resource.h>
#include <sys/sysctl.h>
#include <unistd.h>

static int host_ticks(uint64_t *busy, uint64_t *idle) {
 processor_cpu_load_info_t loads;
 mach_msg_type_number_t words;
 natural_t count;
 mach_port_t port = mach_host_self();
 kern_return_t result = host_processor_info(port, PROCESSOR_CPU_LOAD_INFO, &count,
                            (processor_info_array_t *)&loads, &words);
 mach_port_deallocate(mach_task_self(), port);
 if (result != KERN_SUCCESS) return 0;
 *busy = *idle = 0;
 for (natural_t i = 0; i < count; i++) {
  *busy += (uint64_t)loads[i].cpu_ticks[CPU_STATE_USER] +
           loads[i].cpu_ticks[CPU_STATE_NICE] + loads[i].cpu_ticks[CPU_STATE_SYSTEM];
  *idle += loads[i].cpu_ticks[CPU_STATE_IDLE];
 }
 vm_deallocate(mach_task_self(), (vm_address_t)loads, words * sizeof(integer_t));
 return count;
}

static int pressure(void) {
 int level = 0;
 size_t size = sizeof(level);
 if (sysctlbyname("kern.memorystatus_vm_pressure_level", &level, &size, NULL, 0) != 0) return -1;
 if (size != sizeof(level)) return -1;
 return level;
}

// User and kernel time for this process and children it has already reaped.
// Live children are read separately. Task time is in Mach ticks.
static int cpu_ns(int pid, uint64_t *out) {
 struct rusage_info_v1 info = {0};
 mach_timebase_info_data_t scale;
 if (proc_pid_rusage(pid, RUSAGE_INFO_V1, (rusage_info_t *)&info) ||
     mach_timebase_info(&scale) != KERN_SUCCESS) return 0;
 uint64_t ticks = info.ri_user_time + info.ri_system_time +
                  info.ri_child_user_time + info.ri_child_system_time;
 *out = (__uint128_t)ticks * scale.numer / scale.denom;
 return 1;
}
*/
import "C"
import (
	"errors"
	"time"
	"unsafe"

	"github.com/shreeve/ripsaw/internal/pressure"
)

func ReadPressure() pressure.Reading {
	return pressure.Darwin(int(C.pressure()))
}

func Read(roots []int) (Reading, error) {
	r := Reading{CPU: make(map[int]time.Duration)}
	if len(roots) == 0 {
		return r, nil
	}
	ids := targets(roots)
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
		var ns C.uint64_t
		if C.cpu_ns(C.int(pid), &ns) != 0 {
			r.CPU[pid] = time.Duration(ns)
		}
	}
	for _, pid := range pids[:n] {
		if pid <= 1 || ids[int(pid)] {
			continue
		}
		sid := int(C.getsid(pid))
		if _, ok := r.CPU[sid]; !ok {
			continue
		}
		var ns C.uint64_t
		if C.cpu_ns(pid, &ns) != 0 {
			r.CPU[sid] += time.Duration(ns)
		}
	}
	return r, nil
}

func ReadHost() Counters {
	var busy, idle C.uint64_t
	n := C.host_ticks(&busy, &idle)
	if n == 0 {
		return Counters{}
	}
	return Counters{uint64(busy), uint64(idle), int(n)}
}
