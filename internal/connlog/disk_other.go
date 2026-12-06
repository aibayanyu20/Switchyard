//go:build !linux && !darwin && !freebsd

package connlog

// statDisk: free space is not read here (writing goes on; the files are
// still capped by 最多占用).
func statDisk(string) (DiskStat, error) { return DiskStat{}, ErrDiskUnknown }
