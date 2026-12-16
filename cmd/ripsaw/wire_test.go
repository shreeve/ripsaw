package main

import (
	"encoding/json"
	"syscall"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// Encoder.Encode writes a newline after the object. The decoder can return
// before reading it, e.g. if the closing brace fills the decoder buffer.
func TestSplitRunTerminator(t *testing.T) {
	startPool(t, 1)
	path, err := endpoint()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := connect(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := request{
		Op: "solo", Notices: true, Path: "/bin/sh", Dir: "/",
		Spec: pool.Spec{Label: "test:split", Project: "test", Count: 1, Weight: 1},
		Args: []string{"sh", "-c", "sleep 0.25; exit 7"},
	}
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.WriteMsgUnix([]byte{protocol}, syscall.UnixRights(0, 1, 2), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(body); err != nil {
		t.Fatal(err)
	}
	// The solo notice confirms the server has decoded the request.
	dec := json.NewDecoder(conn)
	var notice, result reply
	if err := dec.Decode(&notice); err != nil || !notice.More {
		t.Fatal(err, notice)
	}
	if _, err := conn.Write([]byte{'\n'}); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&result); err != nil || result.Code != 7 || result.Error != "" || result.More {
		t.Fatalf("late newline changed worker result: %+v, %v", result, err)
	}
}
