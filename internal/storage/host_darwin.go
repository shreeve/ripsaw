package storage

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOKitLib.h>
#include <IOKit/storage/IOBlockStorageDriver.h>
#include <stdint.h>

typedef struct { uint64_t id,r_ops,r_bytes,r_ns,w_ops,w_bytes,w_ns; } counts;
static int number(CFDictionaryRef stats, CFStringRef key, uint64_t *out) {
    CFTypeRef value = CFDictionaryGetValue(stats,key);
    int64_t n = 0;
    if(!value || CFGetTypeID(value)!=CFNumberGetTypeID() ||
       !CFNumberGetValue((CFNumberRef)value,kCFNumberSInt64Type,&n) || n<0) return 0;
    *out=(uint64_t)n;
    return 1;
}
// One bounded read of the block-device counters. No shelling out or I/O probe.
static int drives(counts *devices,int cap){
    io_iterator_t it = 0;
    CFMutableDictionaryRef match = IOServiceMatching(kIOBlockStorageDriverClass);
    if(!match || IOServiceGetMatchingServices(0,match,&it)!=KERN_SUCCESS) return -1;
    int n=0;
    io_object_t obj;
    while ((obj=IOIteratorNext(it))!=0) {
        counts c={0};
        CFTypeRef prop=IORegistryEntryCreateCFProperty(obj,CFSTR(kIOBlockStorageDriverStatisticsKey),kCFAllocatorDefault,0);
        int ok=n<cap && prop && CFGetTypeID(prop)==CFDictionaryGetTypeID() &&
                IORegistryEntryGetRegistryEntryID(obj,&c.id)==KERN_SUCCESS;
        if(ok){
            CFDictionaryRef d=(CFDictionaryRef)prop;
            ok=number(d,CFSTR(kIOBlockStorageDriverStatisticsReadsKey),&c.r_ops) &&
               number(d,CFSTR(kIOBlockStorageDriverStatisticsBytesReadKey),&c.r_bytes) &&
               number(d,CFSTR(kIOBlockStorageDriverStatisticsTotalReadTimeKey),&c.r_ns) &&
               number(d,CFSTR(kIOBlockStorageDriverStatisticsWritesKey),&c.w_ops) &&
               number(d,CFSTR(kIOBlockStorageDriverStatisticsBytesWrittenKey),&c.w_bytes) &&
               number(d,CFSTR(kIOBlockStorageDriverStatisticsTotalWriteTimeKey),&c.w_ns);
        }
        if(prop)CFRelease(prop);
        IOObjectRelease(obj);
        if(!ok){n=-1;break;}
        devices[n++]=c;
    }
    if(!IOIteratorIsValid(it))n=-1;
    IOObjectRelease(it);
    return n;
}
*/
import "C"
import "time"

func Host() Snapshot {
	start := time.Now()
	var counts [64]C.counts
	n := C.drives(&counts[0], 64)
	s := Snapshot{At: start}
	if n <= 0 {
		return s
	}
	for _, d := range counts[:int(n)] {
		s.Devices = append(s.Devices, Device{
			ID:    uint64(d.id),
			Read:  Counter{uint64(d.r_ops), uint64(d.r_bytes), uint64(d.r_ns)},
			Write: Counter{uint64(d.w_ops), uint64(d.w_bytes), uint64(d.w_ns)},
		})
	}
	s.Duration = time.Since(start)
	return s
}
