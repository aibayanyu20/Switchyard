package runtime

// Naive (v0.9): the naive OUTBOUND of sing-box ≥1.14 is Cronet. Official
// linux tarballs are built with purego (CGO disabled) and load libcronet.so
// at start: without it one naive node makes the whole config fail to start
// ("cronet: library not found"). CGO builds (docker image, Homebrew) link
// it in.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

var naiveCache sync.Map // binary path -> bool

// NaiveAvailable reports whether the sing-box binary at bin ("" = PATH)
// can run naive outbounds: SWITCHYARD_NAIVE=1/0 forces the answer,
// SWITCHYARD_DOCKER=1 (or /.dockerenv) means the self-contained docker
// image; otherwise the build must have with_naive_outbound and either CGO
// or a libcronet.so next to the binary or on LD_LIBRARY_PATH.
func NaiveAvailable(bin string) bool {
	switch os.Getenv("SWITCHYARD_NAIVE") {
	case "1":
		return true
	case "0":
		return false
	}
	if bin == "" {
		p, err := exec.LookPath("sing-box")
		if err != nil {
			return false
		}
		bin = p
	}
	if v, ok := naiveCache.Load(bin); ok {
		return v.(bool)
	}
	v := naiveAvailable(bin)
	naiveCache.Store(bin, v)
	return v
}

func naiveAvailable(bin string) bool {
	out, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil {
		return false
	}
	text := string(out)
	if !strings.Contains(text, "with_naive_outbound") {
		return false
	}
	if os.Getenv("SWITCHYARD_DOCKER") == "1" {
		return true
	}
	if strings.Contains(text, "CGO: enabled") {
		return true
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	dirs := []string{filepath.Dir(bin)}
	dirs = append(dirs, filepath.SplitList(os.Getenv("LD_LIBRARY_PATH"))...)
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(d, "libcronet.so")); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil && bin == "/usr/local/bin/sing-box" {
		return true
	}
	return false
}
