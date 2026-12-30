package meter

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestIntelCoreClasses(t *testing.T) {
	write := func(root, name, text string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A small Core Ultra: two threads a fast core, and a low-power pair
	// without the L3 cache.
	root := t.TempDir()
	if got := coreClasses(root); got != nil {
		t.Fatalf("a host with one kind of core: %+v", got)
	}
	write(root, "cpu_core/cpus", "0-3")
	write(root, "cpu_atom/cpus", "4-7")
	for cpu, siblings := range []string{"0,3", "1-2", "1-2", "0,3", "4", "5", "6", "7"} {
		dir := "system/cpu/cpu" + string(rune('0'+cpu))
		write(root, dir+"/topology/thread_siblings_list", siblings)
		if cpu < 6 {
			write(root, dir+"/cache/index3/size", "24576K")
		}
	}
	want := []CoreClass{{"Performance", 2, 4, []int{0, 1, 2, 3}}, {"Efficiency", 2, 2, []int{4, 5}}, {"Low-power", 2, 2, []int{6, 7}}}
	if got := coreClasses(root); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// With no L3 cache on any small core, they are all one kind.
	for _, cpu := range []string{"4", "5"} {
		if err := os.RemoveAll(filepath.Join(root, "system/cpu/cpu"+cpu+"/cache")); err != nil {
			t.Fatal(err)
		}
	}
	want = []CoreClass{want[0], {"Efficiency", 4, 4, []int{4, 5, 6, 7}}}
	if got := coreClasses(root); !reflect.DeepEqual(got, want) {
		t.Errorf("without L3: got %+v, want %+v", got, want)
	}
}

func TestCPUList(t *testing.T) {
	for text, want := range map[string][]int{"0-2,5": {0, 1, 2, 5}, "7": {7}, "": nil, "3-1": nil, "0-99999": nil, "x": nil} {
		if got := cpuList(text); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, want %v", text, got, want)
		}
	}
}
