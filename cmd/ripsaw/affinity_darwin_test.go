package main

import (
	"strings"
	"testing"
)

func TestRefuseLinuxPlacementOnMac(t *testing.T) {
	private(t)
	msg := check(t, 2, "run", "--on", "3", "--", "echo", "EXECUTED")
	if !strings.Contains(msg, "Linux") || strings.Contains(msg, "EXECUTED") {
		t.Fatal(msg)
	}
}
