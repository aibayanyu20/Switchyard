//go:build linux

package runtime

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// dieWithParent has the kernel kill the child when switchyard is gone, however
// it ended (after setProcessGroup).
func dieWithParent(cmd *exec.Cmd) { cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL }

// processExe returns the binary pid runs (/proc/<pid>/exe). A binary that
// was replaced or removed since the process started ("… (deleted)") is an
// error: the process no longer runs the file we would start.
func processExe(pid int) (string, error) {
	exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(exe, " (deleted)") {
		return "", errors.New("its binary was replaced or deleted since it started")
	}
	return exe, nil
}

// procZombie reports whether pid has exited but is not reaped yet (kill(pid,
// 0) still succeeds for a zombie).
func procZombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// "pid (comm) S ..." — comm may contain spaces and parentheses.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 >= len(b) {
		return false
	}
	return b[i+2] == 'Z' || b[i+2] == 'X'
}

// processMatches reports whether pid is alive (not a zombie) and runs
// sing-box with "-c configPath". It reads /proc/<pid>/cmdline, so it needs
// no ps(1) (minimal Debian / LXC images and busybox lack a procps ps).
func processMatches(pid int, configPath string) bool {
	if !pidAlive(pid) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	args := splitCmdline(b)
	if cmdlineMatches(args, configPath) {
		return true
	}
	// argv[0] may be anything (exec -a, a symlink); the binary itself
	// then has to be a sing-box.
	if !configArgMatches(args, configPath) {
		return false
	}
	exe, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return false
	}
	return strings.Contains(filepath.Base(strings.TrimSuffix(exe, " (deleted)")), "sing-box")
}
