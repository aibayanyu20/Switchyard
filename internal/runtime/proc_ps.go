//go:build unix && !linux

package runtime

import (
	"os/exec"
	"strconv"
	"strings"
)

// processMatches reports whether pid is alive and its command line is a
// sing-box run of configPath. Without /proc this asks ps(1), whose output
// joins the arguments with spaces, so the match is looser than on Linux.
func processMatches(pid int, configPath string) bool {
	if !pidAlive(pid) {
		return false
	}
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	cmdline := string(out)
	return strings.Contains(cmdline, "sing-box") && strings.Contains(cmdline, configPath)
}
