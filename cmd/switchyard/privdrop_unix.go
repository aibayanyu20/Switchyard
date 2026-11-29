//go:build unix

package main

import (
	"os"
	"syscall"
)

// dropToOwner switches the process to the owner of dbPath (or of dir when
// the database does not exist yet) when running as root and that owner is
// another user. It runs before SQLite is opened, so any -wal/-shm file the
// admin subcommands create belongs to the service user, not root.
func dropToOwner(dbPath, dir string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	fi, err := os.Stat(dbPath)
	if err != nil {
		if fi, err = os.Stat(dir); err != nil {
			return nil // checkDataDir already reported real problems
		}
	}
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid == 0 {
		return nil
	}
	uid, gid := int(sys.Uid), int(sys.Gid)
	_ = syscall.Setgroups([]int{gid})
	if err := syscall.Setgid(gid); err != nil {
		return err
	}
	return syscall.Setuid(uid)
}
