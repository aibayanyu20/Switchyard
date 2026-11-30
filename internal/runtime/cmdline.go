package runtime

import (
	"bytes"
	"path/filepath"
	"strings"
)

// splitCmdline splits the contents of /proc/<pid>/cmdline (NUL-terminated
// arguments) into argv.
func splitCmdline(b []byte) []string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil
	}
	parts := bytes.Split(b, []byte{0})
	args := make([]string, len(parts))
	for i, p := range parts {
		args[i] = string(p)
	}
	return args
}

// cmdlineMatches reports whether argv is a sing-box run of configPath:
// argv[0]'s base name contains "sing-box" and "-c" is followed by exactly
// configPath.
func cmdlineMatches(args []string, configPath string) bool {
	return len(args) > 0 && strings.Contains(filepath.Base(args[0]), "sing-box") &&
		configArgMatches(args, configPath)
}

// configArgMatches reports whether argv has "-c configPath".
func configArgMatches(args []string, configPath string) bool {
	for i := 1; i+1 < len(args); i++ {
		if args[i] == "-c" && args[i+1] == configPath {
			return true
		}
	}
	return false
}
