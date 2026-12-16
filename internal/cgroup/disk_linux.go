package cgroup

import "github.com/shreeve/ripsaw/internal/storage"

// Disk only reads the attempt's counters. A retiring directory may
// disappear during the scan, in which case the evidence is incomplete.
func (a *Attempt) Disk(key uint64) storage.Task { return storage.Group(a.dir, key) }
