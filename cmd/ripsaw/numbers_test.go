package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shreeve/ripsaw/internal/meter"
)

func TestCleanNumbers(t *testing.T) {
	v := snapshot{
		Host:    &meter.Host{CPUs: 4, Busy: 2.8000000000000003, Idle: 1.199999999999},
		Balance: 0.9999999999999996, Budget: 2, Limit: 8,
		Jobs:  []jobView{{ID: 1, Label: "app:test", Total: 1, Running: 1}},
		Tasks: []taskView{{Job: 1, PID: 17, CPU: 1.0000000000000002, Seconds: 1.23872871}},
	}
	var out bytes.Buffer
	v.write(&out)
	for _, part := range []string{"CPU balance 1 of 2", "2.8 busy", "1.2 idle", "1.24s   1\n"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("missing %q in:\n%s", part, out.String())
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"balance":1,`, `"seconds":1.239,`, `"cpus":1,`, `"busy":2.8,`, `"idle":1.2}`} {
		if !bytes.Contains(b, []byte(part)) {
			t.Fatalf("missing %q in %s", part, b)
		}
	}
}

func TestBoundaryNumbers(t *testing.T) {
	for _, tc := range []struct {
		value     float64
		text, raw string
	}{
		{1.199999999999, "1.2", "1.2"},
		{0.9999999999999996, "1", "1"},
		{-0.000000000000001, "0", "0"},
		{0.999999, "<1", "0.999999"},
		{-0.000001, "<0", "-0.000001"},
		{-1.6308379999999998, "-1.63", "-1.63"},
	} {
		v := snapshot{Budget: 2, Balance: tc.value}
		var out bytes.Buffer
		v.write(&out)
		if !strings.HasPrefix(out.String(), "CPU balance "+tc.text+" of ") {
			t.Errorf("wanted %s, got %s", tc.text, out.String())
		}
		b, err := json.Marshal(v)
		if err != nil || !bytes.Contains(b, []byte(`"balance":`+tc.raw+",")) {
			t.Errorf("want %s, got %s (%v)", tc.raw, b, err)
		}
	}
}

func TestFormattingDoesNotModifyMeasurements(t *testing.T) {
	v := snapshot{Balance: 1.123456, Host: &meter.Host{CPUs: 2, Busy: 1.22222, Idle: .77778}, Tasks: []taskView{{CPU: 1.2345, Seconds: 1.23456789}}}
	if _, err := json.Marshal(v); err != nil {
		t.Fatal(err)
	}
	if v.Balance != 1.123456 || v.Host.Idle != .77778 || v.Tasks[0].CPU != 1.2345 || v.Tasks[0].Seconds != 1.23456789 {
		t.Fatal("printing modified the measurements")
	}
}

func TestDemandFormatting(t *testing.T) {
	d := &meter.Demand{Runnable: 1.199999999999, Waiting: 0.200000000001, IntervalMS: 100, Partial: true}
	v := snapshot{Tasks: []taskView{{Demand: d}}}
	data, err := json.Marshal(v)
	if err != nil || !bytes.Contains(data, []byte(`"runnable_threads":1.2,"waiting_threads":0.2`)) || !bytes.Contains(data, []byte(`"partial":true`)) {
		t.Fatal(string(data), err)
	}
	if d.Runnable != 1.199999999999 || d.Waiting != 0.200000000001 {
		t.Fatal("changed live measurement")
	}
}
