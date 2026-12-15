package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Exercise a large logical budget even on a small test runner. The first
// task exits, then every sibling sleeps. No status polling, samples or later
// submissions should be needed to fill the pool.
func TestRefillBetweenSamples(t *testing.T) {
	dir := private(t)
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serve(path, config{budget: 16, period: time.Minute}) }()
	t.Cleanup(func() {
		until(t, func(v snapshot) bool { return len(v.Jobs) == 0 })
		check(t, 0, "stop")
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("test pool did not start")
		}
	}
	batch := command("run", "-n", "17", "--", "sh", "-c", `
		if [ "$RIPSAW_INDEX" = 1 ]; then exit 0; fi
		: > "ready.$RIPSAW_INDEX"
		exec sleep 15`)
	batch.Dir = dir
	if err := batch.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		batch.Process.Kill()
		batch.Wait()
	}()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		started, err := filepath.Glob(filepath.Join(dir, "ready.*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(started) == 16 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of 16 eligible siblings started before the next sample", len(started))
		}
	}
}
