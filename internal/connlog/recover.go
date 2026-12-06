package connlog

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

// recover repairs the directory at Start: leftover .tmp files are removed,
// a plain file next to its .gz is removed (the compression finished but
// was interrupted before the remove), every plain file is cut after its
// last whole line, and empty plain files of past days are removed. The
// past-day plain files are queued for compression by Start.
func (l *Log) recover(ctx context.Context) error {
	files, err := listFiles(l.o.Dir)
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(l.o.Dir, probeName)) // a write check a crash left
	today := l.today()
	gz := map[string]bool{}
	for _, f := range files {
		if f.GZ && !f.Tmp {
			gz[plainName(f)] = true
		}
	}
	fixed := false
	for _, f := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := filepath.Join(l.o.Dir, f.Name)
		switch {
		case f.Tmp:
			_ = os.Remove(p)
			fixed = true
		case f.GZ:
		case gz[f.Name]:
			_ = os.Remove(p)
			fixed = true
		default:
			end, err := repairTail(p, f.Size)
			if err != nil {
				l.o.Logger.Warn("connection history: repair", "file", f.Name, "err", shortErr(err))
				continue
			}
			if end == 0 && f.Date < today {
				_ = os.Remove(p)
				fixed = true
			}
		}
	}
	if fixed {
		syncDir(l.o.Dir)
	}
	return nil
}

// repairTail cuts a plain file right after its last '\n' (a torn last
// line) and returns the new size.
func repairTail(path string, size int64) (int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	end, err := lineEnd(f, size)
	if err != nil {
		return 0, err
	}
	if end < size {
		if err := f.Truncate(end); err != nil {
			return 0, err
		}
		if err := f.Sync(); err != nil {
			return 0, err
		}
	}
	return end, nil
}

// lineEnd returns the offset right after the last '\n' before limit (0
// when there is none), reading backwards in 64 KiB chunks.
func lineEnd(r io.ReaderAt, limit int64) (int64, error) {
	buf := make([]byte, 64<<10)
	pos := limit
	for pos > 0 {
		n := min(int64(len(buf)), pos)
		b := buf[:n]
		m, err := r.ReadAt(b, pos-n)
		if err != nil && err != io.EOF {
			return 0, err
		}
		b = b[:m]
		for i := len(b) - 1; i >= 0; i-- {
			if b[i] == '\n' {
				return pos - n + int64(i) + 1, nil
			}
		}
		pos -= n
	}
	return 0, nil
}
