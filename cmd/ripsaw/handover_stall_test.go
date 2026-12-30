package main

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shreeve/ripsaw/internal/pool"
)

// socketPair is one accepted pool connection and its client end.
func socketPair(t *testing.T) (server, peer *net.UnixConn) {
	t.Helper()
	addr := &net.UnixAddr{Name: filepath.Join(private(t), "pair.sock"), Net: "unix"}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if peer, err = net.DialUnix("unix", nil, addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	if server, err = l.AcceptUnix(); err != nil {
		t.Fatal(err)
	}
	return server, peer
}

func stallServer() *server {
	return &server{pool: pool.New(1, 0, time.Second), jobs: make(map[*pool.Job]*batch), procs: make(map[*pool.Task]*process),
		events: make(chan any), closed: make(chan struct{}), reloading: true}
}

// returns fails the test if the handler outlives the handover's allowance
// for a client. The pool waits for every handler before it switches, so one
// that never returns hangs the pool for good.
func returns(t *testing.T, handler <-chan struct{}) {
	t.Helper()
	select {
	case <-handler:
	case <-time.After(6 * time.Second):
		t.Fatal("a client handler never returned, so the handover would hang")
	}
}

// Saving a client hands on a copy of its connection. That must not make the
// connection blocking: a read that starts after that point, or wakes for a
// byte, would then sit in the kernel where Close cannot interrupt it.
func TestHandoverReleasesReadingClient(t *testing.T) {
	conn, _ := socketPair(t)
	s := stallServer()
	c := &client{request: request{Op: "run"}, conn: conn, out: make(chan reply, 8)}
	s.jobs[s.pool.Add(pool.Spec{Label: "p:x", Project: "p", Count: 1})] = &batch{client: c}
	close(s.closed)
	st, files := s.save(nil)
	if len(st.Jobs) != 1 || st.Jobs[0].Conn < 0 {
		t.Fatalf("connection not saved: %+v", st.Jobs)
	}
	// The scheduler can delay a handler's reader past the save.
	c.out = make(chan reply)
	handler := make(chan struct{})
	go func() {
		defer close(handler)
		defer conn.Close()
		s.reply(c, json.NewEncoder(conn))
	}()
	time.Sleep(100 * time.Millisecond)
	close(c.out)
	returns(t, handler)
	for _, f := range files {
		f.Close()
	}
}

// A suspended client whose run has ended is no longer in the queue that the
// handover saves. Its final message must not hold up the switch either.
func TestHandoverReleasesStoppedClient(t *testing.T) {
	conn, _ := socketPair(t) // the peer never reads
	s := stallServer()
	c := &client{request: request{Op: "run"}, conn: conn, out: make(chan reply, 8)}
	handler := make(chan struct{})
	go func() {
		defer close(handler)
		defer conn.Close()
		s.reply(c, json.NewEncoder(conn))
	}()
	c.finish(reply{Error: strings.Repeat("x", 4<<20)}) // more than the socket holds
	select {
	case <-handler:
		t.Fatal("the message did not fill the socket")
	case <-time.After(200 * time.Millisecond):
	}
	close(s.closed)
	returns(t, handler)
}
