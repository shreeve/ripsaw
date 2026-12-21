package main

import (
	"os"
	"testing"
)

// A relative path ends the walk up too: filepath.Dir(".") is ".", and the
// sampler once spun on TMPDIR=. for the pool's life.
func TestMountPointRelative(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("rel", 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".", "rel", "/"} {
		if got := mountPoint(dir, nil); got == "" {
			t.Fatal(dir, got)
		}
	}
}
