//go:build !linux

package runtime

import "errors"

// processExe is only implemented on Linux (/proc/<pid>/exe); elsewhere a
// running sing-box is never adopted.
func processExe(int) (string, error) {
	return "", errors.New("adopting a running sing-box is only supported on Linux")
}

func procZombie(int) bool { return false }
