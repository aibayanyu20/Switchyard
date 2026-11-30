//go:build unix

package runtime

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// setProcessGroup puts the child in its own process group so a Ctrl-C on
// the parent's terminal is not delivered to it directly.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalTerm(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
func signalKill(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// pidAlive reports whether pid exists and has not exited.
func pidAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil && !procZombie(pid)
}

// killPID sends SIGTERM to pid (and its group, which it leads since we
// start children with Setpgid), then SIGKILL after grace.
func killPID(pid int, grace time.Duration) {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) { // gone, or a zombie waiting for its parent
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// fileIdentity returns the device and inode of st (to recognise the same
// sing-box.log across a handover).
func fileIdentity(st os.FileInfo) (dev, ino uint64, ok bool) {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(s.Dev), uint64(s.Ino), true
}
