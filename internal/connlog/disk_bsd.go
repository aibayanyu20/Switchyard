//go:build darwin || freebsd

package connlog

import "syscall"

// statDisk: on darwin and FreeBSD f_bsize is the block size the counts are
// in.
func statDisk(dir string) (DiskStat, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return DiskStat{}, err
	}
	bs := uint64(s.Bsize)
	return DiskStat{Free: uint64(s.Bavail) * bs, Total: uint64(s.Blocks) * bs}, nil
}
