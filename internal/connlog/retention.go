package connlog

import (
	"os"
	"path/filepath"
	"slices"
	"time"
)

// retention deletes the files past the day limit, then, while all of them
// together are over the size limit:
//
//  1. an open file that alone is over the limit is rotated (closed, the
//     next row opens a new part) and deleted;
//  2. the oldest files that are not open, oldest day and part first.
//
// The open files (today's newest part of each kind) are never deleted
// otherwise; parts are at most an eighth of the limit (partBytes), so the
// two of them stay well under it. It runs while 长期保存 is off or paused
// too. Writer goroutine (or Start).
func (l *Log) retention() {
	l.flushAll()
	lim := l.getLimits()
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return
	}
	var kept []fileInfo
	removed, removedBytes := 0, int64(0)
	oldest := ""
	drop := func(f fileInfo) {
		n, b := l.removePart(f)
		removed += n
		removedBytes += b
		if oldest == "" || f.Date < oldest {
			oldest = f.Date
		}
	}
	var aged []fileInfo
	cutoff, byAge := l.ageCutoff(lim.KeepDays)
	for _, f := range files {
		switch {
		case f.Tmp:
		case byAge && f.Date < cutoff && !l.isOpen(f.Name):
			aged = append(aged, f)
		default:
			kept = append(kept, f)
		}
	}
	seen := map[string]bool{}
	for _, f := range aged {
		if pn := plainName(f); !seen[pn] {
			seen[pn] = true
			drop(f)
		}
	}
	sortFiles(kept)
	// a part counts once: its .gz when both are there (a compression
	// finishing)
	gz := gzParts(kept)
	size := map[string]int64{}
	var total int64
	for _, f := range kept {
		if !f.GZ && gz[f.Name] {
			continue
		}
		size[plainName(f)] = f.Size
		total += f.Size
	}
	gone := map[string]bool{} // plain names of deleted parts
	for _, p := range l.open {
		if p == nil || total <= lim.MaxBytes || max(p.size, size[p.name]) <= lim.MaxBytes {
			continue
		}
		f := fileInfo{Name: p.name, Kind: p.kind, Date: p.day, Part: p.idx}
		l.minIdx[idxKey(p.kind, p.day)] = p.idx + 1
		l.closePart(p, true)
		gone[p.name] = true
		total -= size[p.name]
		drop(f)
	}
	for total > lim.MaxBytes {
		i := slices.IndexFunc(kept, func(f fileInfo) bool { return !gone[plainName(f)] && !l.isOpen(f.Name) })
		if i < 0 {
			break // only the open files are left, each within the limit
		}
		f := kept[i]
		pn := plainName(f)
		gone[pn] = true
		total -= size[pn]
		drop(f)
	}
	l.total = max(total, 0)
	if removed > 0 {
		l.o.Logger.Info("connection history: old files deleted", "files", removed, "bytes", removedBytes, "oldestDay", oldest)
	}
}

// ageCutoff is the oldest date age retention keeps. ok false: the date
// jumped more than a day past the one used before (a clock far ahead,
// e.g. a wrong RTC); nothing is deleted by age until that date has held
// for ClockSettle (a clock put right meanwhile deletes nothing).
func (l *Log) ageCutoff(keepDays int) (string, bool) {
	today := l.today()
	switch {
	case l.o.ClockSettle < 0 || l.ageDay == "" || today <= addDays(l.ageDay, 1):
		l.ageDay, l.jumpDay = today, ""
	case l.jumpDay != today:
		if l.jumpDay == "" {
			l.o.Logger.Warn("connection history: the date jumped ahead; files are not deleted by age until it holds",
				"from", l.ageDay, "to", today)
		}
		l.jumpDay, l.jumpAt = today, time.Now()
		return "", false
	case time.Since(l.jumpAt) < l.o.ClockSettle:
		return "", false
	default:
		l.ageDay, l.jumpDay = today, ""
	}
	return addDays(today, -(keepDays - 1)), true
}

// gzParts are the plain names of the parts that have a finished .gz.
func gzParts(files []fileInfo) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		if f.GZ && !f.Tmp {
			out[plainName(f)] = true
		}
	}
	return out
}

// newestDay is the newest date that has files ("" = none).
func (l *Log) newestDay() string {
	files, _ := listFiles(l.o.Dir)
	d := ""
	for _, f := range files {
		d = max(d, f.Date)
	}
	return d
}

// removePart deletes one part: its plain, .gz and .gz.tmp files
// (compression of it cancelled first). It returns the files and bytes
// deleted.
func (l *Log) removePart(f fileInfo) (int, int64) {
	pn := plainName(f)
	l.cq.cancel(func(name string) bool { return name == pn })
	l.fsMu.Lock()
	defer l.fsMu.Unlock()
	n, bytes := 0, int64(0)
	for _, name := range []string{pn, pn + ".gz", pn + ".gz.tmp"} {
		p := filepath.Join(l.o.Dir, name)
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if os.Remove(p) == nil && name != pn+".gz.tmp" {
			n++
			bytes += st.Size()
		}
		l.gz.forget(p)
	}
	return n, bytes
}
