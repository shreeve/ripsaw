package main

import "os"

// hostRates says the watch feed sends this OS's disk and network rates.
const hostRates = true

func readHostCounters() hostCounters { return readCounters(os.DirFS("/sys")) }

// hostStall is the kernel's io "full" pressure.
func hostStall() *[3]float64 { return ioStall(os.DirFS("/proc")) }
