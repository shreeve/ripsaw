package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"
)

// Run callers wait before connecting or sending any file descriptors. The
// updater owns this lock, never the pool. Losing the updater releases it,
// and even a stale file after SIGKILL does not prevent a submission.
func lockedDrain(path string) *os.File {
	f, err := os.OpenFile(path+".drain", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return f
	}
	f.Close()
	return nil
}

func activeDrain(path string) bool {
	f := lockedDrain(path)
	if f == nil {
		return false
	}
	f.Close()
	return true
}

func waitForDrain(path string) {
	f := lockedDrain(path)
	if f == nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(os.Stderr, "ripsaw: waiting for a pool update before submitting this job (Ctrl-C to withdraw)")
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
}

// New submissions cannot keep extending the backlog. Already accepted
// tasks, retries, cancellation, status and nested calls work normally.
// Start the window only after installation and a confirmed pending switch.
func drainUpdate(path, tag, rev string, limit time.Duration) error {
	err := waitForHandoff(path, tag, rev, limit)
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("drain ended, submissions open; check ripsaw version: %w", err)
	}
	// A disconnected watch is not proof of an upgrade. Verify the identity
	// through the actual pool socket after releasing the submission lock.
	if verifyErr := verifyPool(path, tag, rev); verifyErr != nil {
		if err != nil {
			return fmt.Errorf("drain timed out after %s, submissions resumed and the idle update remains scheduled: %w", limit, verifyErr)
		}
		return verifyErr
	}
	fmt.Println("Client and pool current:", tag)
	return nil
}

func waitForHandoff(path, tag, rev string, limit time.Duration) error {
	c, err := connect(path, false)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err = send(c, request{Op: watchOp, IntervalMS: watchSlow.Milliseconds()}); err != nil {
		return err
	}
	var hello struct{ Type, Release, Version, Error string }
	if err = json.NewDecoder(c).Decode(&hello); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	if hello.Type != "hello" {
		return fmt.Errorf("pool watch unavailable: %s", hello.Error)
	}
	if hello.Release == tag && hello.Version == rev {
		return nil
	}

	name := path + ".drain"
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	defer os.Remove(name)
	c.SetReadDeadline(time.Now().Add(limit))
	fmt.Fprintf(os.Stderr, "ripsaw: draining for %s for up to %s. New submissions wait. Ctrl-C reopens submissions. Accepted jobs continue.\n", tag, limit)
	_, err = io.Copy(io.Discard, c)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
