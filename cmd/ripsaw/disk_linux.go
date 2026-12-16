package main

import (
	"time"

	"github.com/shreeve/ripsaw/internal/storage"
)

func diskSample(in diskInput) storage.Snapshot {
	s := storage.Host()
	// Skip per-process reads while the host is healthy. The first sign of
	// pressure establishes a baseline before any attempt may be matched.
	if !storage.HostStalled(in.previous, s.FullUS, in.interval) {
		return s
	}
	s.Tasks = make(map[int]storage.Task)
	for pid, t := range in.targets {
		if t.group == nil {
			continue
		}
		if time.Since(s.At) > 100*time.Millisecond {
			// An incomplete sweep is not evidence about the remaining attempts.
			return storage.Snapshot{}
		}
		s.Tasks[pid] = t.group.Disk(t.key)
	}
	return s
}
