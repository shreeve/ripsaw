#include <stdint.h>
// disk_ns is the total time completed reads and writes spent in service,
// and timed is 1 when every disk reported it.
typedef struct { uint64_t read, written, received, sent, disks, interfaces, disk_ns, writes; int timed; } RSBytes;
RSBytes readHostBytes(void);
// One busy/idle tick pair for each logical processor, in OS order.
int readCPUTicks(uint64_t *busy, uint64_t *idle, int capacity);
