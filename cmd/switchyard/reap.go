package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"switchyard/internal/runtime"
)

// reapGrace is how long a leftover sing-box gets between SIGTERM and
// SIGKILL (it removes its nftables table on SIGTERM).
const reapGrace = 5 * time.Second

// reapSingBoxCmd is "switchyard reap-sing-box -data DIR", the unit's
// ExecStopPost (run as the service user). The unit has KillMode=process so
// that an install / upgrade can hand the running sing-box over to the next
// switchyard; after any other stop (crash, OOM, SIGKILL after
// TimeoutStopSec) this stops the sing-box switchyard left behind. It always
// exits 0 except for usage errors.
func reapSingBoxCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reap-sing-box", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "", "data directory (as given to the server with -data)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *data == "" || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: switchyard reap-sing-box -data DIR")
		return 2
	}
	// Same path the server passes to sing-box ("-c <abs data>/sing-box/config.json").
	abs, err := absDir(*data)
	if err != nil {
		fmt.Fprintf(stderr, "reap-sing-box: %v\n", err)
		return 2
	}
	rt := runtime.New(runtime.Options{WorkDir: filepath.Join(abs, "sing-box")})
	fmt.Fprintln(stdout, "reap-sing-box: "+rt.Reap(reapGrace))
	return 0
}
