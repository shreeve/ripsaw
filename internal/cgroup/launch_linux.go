package cgroup

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Use clone3(CLONE_INTO_CGROUP) so even a child forked by the first
// instruction of the command belongs to the correct attempt.
func startIn(cmd *exec.Cmd, dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(f.Fd())
	return cmd.Start()
}

// Watch only when descendants remained after Wait. Arming the watch before
// checking populated again avoids losing the last exit. No delay on normal exits.
func (a *Attempt) waitEmpty() error {
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), "cgroup.events")
	defer f.Close()
	if _, err = syscall.InotifyAddWatch(fd, filepath.Join(a.dir, "cgroup.events"), syscall.IN_MODIFY); err != nil {
		return err
	}
	if err = f.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	var buf [4096]byte
	for {
		if live, err := a.populated(); err != nil || !live {
			return err
		}
		if _, err := f.Read(buf[:]); err != nil {
			return err
		}
	}
}
