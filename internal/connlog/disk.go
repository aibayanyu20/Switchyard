package connlog

// diskOf is the space of a statfs answer whose counts are in frsize units
// (bsize when frsize is 0).
func diskOf(frsize, bsize, avail, blocks uint64) DiskStat {
	bs := frsize
	if bs == 0 {
		bs = bsize
	}
	return DiskStat{Free: avail * bs, Total: blocks * bs}
}
