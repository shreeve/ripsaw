// Fallback samplers for pools before v0.5.1, whose watch feed carries no
// cpu_ticks or macOS rates. Removable in v0.6.
#include "HostIO.h"
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOKitLib.h>
#include <IOKit/storage/IOBlockStorageDriver.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <net/if_dl.h>
#include <sys/socket.h>

static int counter(CFDictionaryRef stats, CFStringRef key, uint64_t *out) {
    CFNumberRef value = CFDictionaryGetValue(stats, key);
    int64_t n = 0;
    if (!value || CFGetTypeID(value) != CFNumberGetTypeID() ||
        !CFNumberGetValue(value, kCFNumberSInt64Type, &n) || n < 0) return 0;
    *out = (uint64_t)n;
    return 1;
}

RSBytes readHostBytes(void) {
    RSBytes b = {0};
    b.timed = 1;
    io_iterator_t it = 0;
    if (IOServiceGetMatchingServices(0, IOServiceMatching(kIOBlockStorageDriverClass), &it) == KERN_SUCCESS) {
        io_object_t entry;
        while ((entry = IOIteratorNext(it))) {
            CFTypeRef stats = IORegistryEntryCreateCFProperty(entry, CFSTR(kIOBlockStorageDriverStatisticsKey), NULL, 0);
            uint64_t r, w, id;
            if (stats && CFGetTypeID(stats) == CFDictionaryGetTypeID() &&
                IORegistryEntryGetRegistryEntryID(entry, &id) == KERN_SUCCESS &&
                counter(stats, CFSTR(kIOBlockStorageDriverStatisticsBytesReadKey), &r) &&
                counter(stats, CFSTR(kIOBlockStorageDriverStatisticsBytesWrittenKey), &w)) {
                b.read += r; b.written += w; b.disks += id + 1;
                uint64_t rt, wt, wn;
                if (counter(stats, CFSTR(kIOBlockStorageDriverStatisticsTotalReadTimeKey), &rt) &&
                    counter(stats, CFSTR(kIOBlockStorageDriverStatisticsTotalWriteTimeKey), &wt) &&
                    counter(stats, CFSTR(kIOBlockStorageDriverStatisticsWritesKey), &wn)) {
                    b.disk_ns += rt + wt; b.writes += wn;
                } else b.timed = 0;
            }
            if (stats) CFRelease(stats);
            IOObjectRelease(entry);
        }
        if (!IOIteratorIsValid(it)) b.disks = 0;
        IOObjectRelease(it);
    }
    struct ifaddrs *list = NULL;
    if (getifaddrs(&list) == 0) {
        for (struct ifaddrs *i = list; i; i = i->ifa_next) {
            if (!i->ifa_addr || i->ifa_addr->sa_family != AF_LINK || !i->ifa_data ||
                !(i->ifa_flags & IFF_UP) || (i->ifa_flags & IFF_LOOPBACK)) continue;
            struct if_data *data = (struct if_data *)i->ifa_data;
            b.received += data->ifi_ibytes;
            b.sent += data->ifi_obytes;
            b.interfaces += if_nametoindex(i->ifa_name) + 1;
        }
        freeifaddrs(list);
    }
    return b;
}

#include <mach/mach.h>

int readCPUTicks(uint64_t *busy, uint64_t *idle, int capacity) {
    natural_t count = 0;
    mach_msg_type_number_t words = 0;
    processor_info_array_t info = NULL;
    mach_port_t host = mach_host_self();
    kern_return_t result = host_processor_info(host, PROCESSOR_CPU_LOAD_INFO, &count, &info, &words);
    mach_port_deallocate(mach_task_self(), host);
    if (result != KERN_SUCCESS) return 0;
    int valid = count == capacity && words >= count * PROCESSOR_CPU_LOAD_INFO_COUNT;
    if (valid) {
        processor_cpu_load_info_t loads = (processor_cpu_load_info_t)info;
        for (natural_t i = 0; i < count; ++i) {
            natural_t *ticks = loads[i].cpu_ticks;
            busy[i] = (uint64_t)ticks[CPU_STATE_USER] + ticks[CPU_STATE_SYSTEM] + ticks[CPU_STATE_NICE];
            idle[i] = ticks[CPU_STATE_IDLE];
        }
    }
    vm_deallocate(mach_task_self(), (vm_address_t)info, words * sizeof(integer_t));
    return valid;
}
