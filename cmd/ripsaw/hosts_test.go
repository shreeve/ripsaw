package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The CLI reads the host list the Mac app writes, with its rules: the local
// host comes first, paused may also be spelled active or inactive, and the
// placement fields are optional.
func TestParseHosts(t *testing.T) {
	hosts, err := parseHosts([]byte(`{"ui":1,"targets":[
		{"name":"pop","local":true,"paused":false},
		{"name":"pup","ssh":"pup","tags":["ZFS"," real-disk "],"root":"~/runs","env":"~/env.sh","ripsaw":"/opt/ripsaw"},
		{"ssh":"burst","active":false},
		{"name":"dude","ssh":"dude.local","inactive":true,"custom":7}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []host{
		{Name: "pop", Local: true},
		{Name: "pup", SSH: "pup", Tags: []string{"zfs", "real-disk"}, Root: "~/runs", Env: "~/env.sh", Ripsaw: "/opt/ripsaw"},
		{Name: "burst", SSH: "burst", Paused: true},
		{Name: "dude", SSH: "dude.local", Paused: true},
	}
	if !reflect.DeepEqual(hosts, want) {
		t.Fatalf("got %+v", hosts)
	}

	// Like the app, a list without a local entry gets one first.
	hosts, err = parseHosts([]byte(`{"targets":[{"name":"pup","ssh":"pup"}]}`))
	if err != nil || len(hosts) != 2 || !hosts[0].Local || hosts[0].Name == "" || hosts[1].Name != "pup" {
		t.Fatalf("implicit local: %+v %v", hosts, err)
	}
	if hosts, err = parseHosts([]byte(`{}`)); err != nil || len(hosts) != 1 || !hosts[0].Local {
		t.Fatalf("empty: %+v %v", hosts, err)
	}

	for _, bad := range []string{
		`{broken`,
		`{"targets":[{"name":"a","local":true},{"name":"x","ssh":"-oProxyCommand=evil"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"x","ssh":"two words"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"A","ssh":"a2"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"b","ssh":"b"},{"name":"c","ssh":"B"}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"b","local":true}]}`,
		`{"targets":[{"name":"a","local":true},{"name":"auto","ssh":"x"}]}`,
		`{"targets":[{"name":"a","local":true},{"ssh":""}]}`,
	} {
		if _, err := parseHosts([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestLoadHostsWithoutConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	hosts, err := loadHosts()
	if err != nil || len(hosts) != 1 || !hosts[0].Local {
		t.Fatalf("%+v %v", hosts, err)
	}
	path := filepath.Join(os.Getenv("HOME"), ".config", "ripsaw", "config.json")
	os.MkdirAll(filepath.Dir(path), 0700)
	os.WriteFile(path, []byte(`{"targets":[{"ssh":"bad alias"}]}`), 0600)
	if _, err := loadHosts(); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatal("an invalid file must name itself:", err)
	}
}
