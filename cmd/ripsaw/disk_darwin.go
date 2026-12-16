package main

import "github.com/shreeve/ripsaw/internal/storage"

func diskSample(in diskInput) storage.Snapshot {
	s := storage.Host()
	s.Tasks = in.sessions
	return s
}
