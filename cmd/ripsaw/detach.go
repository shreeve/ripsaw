package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type receipt struct {
	ID      int      `json:"id"`
	Dir     string   `json:"dir"`
	Notices []string `json:"notices,omitempty"` // printed by the client at once
}

// The connection handler owns these files through the final reply. It does
// all disk I/O off the scheduler loop. A disconnected submitter has no file
// descriptors in the task, so its terminal or pipe can close immediately.
func (s *server) detached(c *client, enc *json.Encoder) {
	dir, err := os.MkdirTemp(filepath.Dir(c.conn.LocalAddr().String()), "job-")
	if err != nil {
		enc.Encode(reply{Error: err.Error(), Code: 125})
		return
	}
	c.outputDir = dir
	accepted := false
	defer func() {
		if !accepted {
			c.closeFiles()
			for _, name := range []string{"stdout", "stderr"} {
				os.Remove(filepath.Join(dir, name))
			}
			os.Remove(dir)
		}
	}()
	if err := c.openOutput(); err != nil {
		enc.Encode(reply{Error: err.Error(), Code: 125})
		return
	}
	if !s.post(c) {
		s.refuseDuringHandoff(c.conn, enc)
		return
	}
	// Either the request was refused, or there are precisely two replies:
	// acceptance and final completion. Detached jobs have no progress stream.
	first := <-c.out
	accepted = first.Detached != nil
	c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	enc.Encode(first)
	c.conn.Close()
	if !accepted {
		return
	}
	s.awaitDetached(c, *first.Detached)
}

// awaitDetached publishes the final result. A handover closes the channel
// instead and takes the files with it. The next image writes the result.
func (s *server) awaitDetached(c *client, d receipt) {
	result, ok := <-c.out
	if !ok {
		return
	}
	c.closeFiles()
	if err := d.complete(result); err != nil {
		fmt.Fprintf(os.Stderr, "ripsaw: writing job %d result: %v\n", d.ID, err)
	}
}

func (c *client) openOutput() error {
	in, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	c.files = append(c.files, in)
	for _, name := range []string{"stdout", "stderr"} {
		f, err := os.OpenFile(filepath.Join(c.outputDir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		c.files = append(c.files, f)
	}
	return nil
}

// A missing result is inconclusive. Publish even a zero exit code explicitly,
// with a single rename so readers never see a partially written result.
func (d receipt) complete(r reply) error {
	result := struct {
		ID         int           `json:"id"`
		Code       int           `json:"code"`
		Error      string        `json:"error,omitempty"`
		After      []afterResult `json:"after,omitempty"`
		Max        int           `json:"max,omitempty"`
		MaxLabel   int           `json:"max_label,omitempty"`
		MemoryNeed uint64        `json:"memory_need_bytes,omitempty"`
		Cancelled  int           `json:"cancelled,omitempty"`
	}{d.ID, r.Code, r.Error, r.After, r.Max, r.MaxLabel, r.MemoryNeed, r.Cancelled}
	f, err := os.CreateTemp(d.Dir, ".result-")
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(result)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(d.Dir, "result.json"))
}
