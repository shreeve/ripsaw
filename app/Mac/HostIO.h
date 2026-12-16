#include <stdint.h>
typedef struct { uint64_t read, written, received, sent, disks, interfaces; } RSBytes;
RSBytes readHostBytes(void);
// One busy/idle tick pair for each logical processor, in OS order.
int readCPUTicks(uint64_t *busy, uint64_t *idle, int capacity);
