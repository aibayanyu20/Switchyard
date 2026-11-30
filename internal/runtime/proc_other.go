//go:build !unix

package runtime

import (
	"os"
	"os/exec"
	"time"
)

func setProcessGroup(*exec.Cmd) {}

func signalTerm(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) }
func signalKill(cmd *exec.Cmd) error { return cmd.Process.Kill() }

// Orphan detection is not implemented on this platform; the Clash API port
// check still prevents a foreign process from being mistaken for our child.
func processMatches(int, string) bool { return false }
func killPID(int, time.Duration)      {}
func pidAlive(int) bool               { return false }

func fileIdentity(os.FileInfo) (dev, ino uint64, ok bool) { return 0, 0, false }
