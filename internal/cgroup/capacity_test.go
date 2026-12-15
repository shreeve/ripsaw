package cgroup

import (
	"os"
	"testing"
)

func TestLocateUnifiedHierarchy(t *testing.T) {
	mount := `32 25 0:29 /tenant /sys/a\040b rw - cgroup2 cgroup rw
33 25 0:29 /tenant/service /narrow rw shared:1 - cgroup2 cgroup rw`
	for _, tc := range []struct {
		member string
		want   Tree
	}{
		{"1:cpu:/legacy\n0::/tenant/service/manager\n", Tree{"/sys/a b", "/sys/a b/service/manager"}},
		{"0::/tenant", Tree{"/sys/a b", "/sys/a b"}},
		{"0::/tenant2/manager", Tree{}},
		{"0::/tenant/../../escape", Tree{}},
		{"0::/../outside", Tree{}},
		{"0::relative", Tree{}},
		{"1:cpu:/legacy", Tree{}},
	} {
		if got := locate(tc.member, mount); got != tc.want {
			t.Errorf("%q got %#v, want %#v", tc.member, got, tc.want)
		}
	}
	if got := locate("0::/", "1 2 3:4 / /sys/fs/cgroup rw - cgroup2 cgroup rw"); got.dir != "/sys/fs/cgroup" {
		t.Fatalf("namespace root %#v", got)
	}
}

func TestNestedCapacity(t *testing.T) {
	tree := Tree{"/view", "/view/a/b"}
	files := map[string]string{
		"/proc/self/status":               "Pid:\t7\nCpus_allowed_list:\t0-7,9,11-17\n",
		"/view/a/b/cpuset.cpus.effective": "0-1,5-10\n",
		"/view/a/b/cpu.max":               "max 100000",
		"/view/a/cpu.max":                 "150000 100000",
		"/view/cpu.max":                   "40000 20000",
		"/cpu.max":                        "1000 100000", // must never leave the mount
	}
	read := func(name string) ([]byte, error) {
		if s, ok := files[name]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}
	got := tree.capacity(32, 32, read)
	if got.Automatic != 2 || got.Quota != 1.5 || got.Source != "ancestor cpu.max" || got.Affinity != 16 || got.CPUSet != 8 || got.Incomplete {
		t.Fatal(got)
	}
	files["/view/a/b/cpu.max"] = "50000 100000"
	if got := tree.capacity(32, 32, read); got.Automatic != 1 || got.Quota != .5 || got.Source != "cpu.max" {
		t.Fatal(got)
	}
	files["/view/a/b/cpu.max"] = "bad"
	if got := tree.capacity(32, 32, read); !got.Incomplete || got.Automatic != 2 {
		t.Fatal(got)
	}
	for _, path := range []string{"/view/a/b/cpu.max", "/view/a/cpu.max", "/view/cpu.max"} {
		delete(files, path)
	}
	if got := tree.capacity(32, 32, read); got.Automatic != 8 || got.Source != "cpuset.cpus.effective" || got.Quota != 0 {
		t.Fatal(got)
	}
	if got := tree.capacity(32, 3, read); got.Automatic != 3 || got.Source != "GOMAXPROCS" {
		t.Fatal(got)
	}
	delete(files, "/view/a/b/cpuset.cpus.effective")
	if got := tree.capacity(32, 32, read); got.Automatic != 16 || got.Source != "affinity" {
		t.Fatal(got)
	}
}

func TestInvalidLimits(t *testing.T) {
	for _, s := range []string{"", "max", "0 10", "max 0", "1 0", "100 -1", "1.5 1", "100 100 garbage"} {
		if _, ok := quota(s); ok {
			t.Errorf("accepted quota %q", s)
		}
	}
	for _, s := range []string{"", "-1", "1-,6", "0,0", "5-2", "3-4,4-6", "x", "1,,2"} {
		if cpuCount(s) != 0 {
			t.Errorf("accepted cpuset %q", s)
		}
	}
}

func TestCPUSetExpansion(t *testing.T) {
	tree := Tree{"/view", "/view"}
	allowed := "0"
	read := func(name string) ([]byte, error) {
		switch name {
		case "/proc/self/status":
			return []byte("Cpus_allowed_list:\t" + allowed), nil
		case "/view/cpuset.cpus.effective":
			return []byte(allowed), nil
		}
		return nil, os.ErrNotExist
	}
	if got := tree.capacity(1, 0, read); got.Automatic != 1 {
		t.Fatal(got)
	}
	allowed = "0-3"
	if got := tree.capacity(1, 0, read); got.Automatic != 4 || got.Source != "affinity" {
		t.Fatalf("stuck at startup CPU count: %+v", got)
	}
	if got := tree.capacity(1, 1, read); got.Automatic != 1 || got.Source != "GOMAXPROCS" {
		t.Fatalf("lost explicit Go limit: %+v", got)
	}
}
