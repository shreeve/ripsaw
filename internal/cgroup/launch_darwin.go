package cgroup

import (
	"errors"
	"os/exec"
)

var unsupported = errors.New("cgroup v2 requires Linux")

func startIn(*exec.Cmd, string) error { return unsupported }
func (*Attempt) waitEmpty() error     { return unsupported }
