package connlog

import "syscall"

// statDisk: on Linux the counts are in f_frsize units (f_bsize is the
// preferred I/O size; they differ on NFS, CIFS and some FUSE mounts).
func statDisk(dir string) (DiskStat, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return DiskStat{}, err
	}
	return diskOf(uint64(s.Frsize), uint64(s.Bsize), s.Bavail, s.Blocks), nil
}
