//go:build !linux && !darwin

package main

import "time"

// Another OS sends no disk or network rates until it has its own reader:
// add counters_GOOS.go with these three.
const hostRates = false

func readHostCounters() hostCounters { return hostCounters{at: time.Now()} }

func hostStall() *[3]float64 { return nil }
