package connlog

import (
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"time"
)

// File names: <kind>-<YYYY-MM-DD>[.<part>].jsonl[.gz][.tmp]. Part 0 has no
// number; parts are 1..maxPart without a leading zero. Anything else in the
// directory is not ours: never read, counted or deleted.
var reName = regexp.MustCompile(`^(closed|requests)-(\d{4}-\d{2}-\d{2})(?:\.([1-9]\d{0,3}))?\.jsonl(\.gz)?(\.tmp)?$`)

const maxPart = 9999

const dateLayout = "2006-01-02"

// fileInfo is one of our files in the directory.
type fileInfo struct {
	Name string
	Kind Kind
	Date string
	Part int
	GZ   bool
	Tmp  bool
	Size int64
	Mod  time.Time
}

func fileName(k Kind, date string, part int, gz bool) string {
	n := k.String() + "-" + date
	if part > 0 {
		n += "." + strconv.Itoa(part)
	}
	n += ".jsonl"
	if gz {
		n += ".gz"
	}
	return n
}

// validDate reports whether s is a real YYYY-MM-DD date.
func validDate(s string) bool {
	if len(s) != len(dateLayout) {
		return false
	}
	t, err := time.Parse(dateLayout, s)
	return err == nil && t.Format(dateLayout) == s
}

// ValidDate reports whether s is a real YYYY-MM-DD date.
func ValidDate(s string) bool { return validDate(s) }

func parseName(name string) (fileInfo, bool) {
	m := reName.FindStringSubmatch(name)
	if m == nil || !validDate(m[2]) {
		return fileInfo{}, false
	}
	k, _ := kindOf(m[1])
	fi := fileInfo{Name: name, Kind: k, Date: m[2], GZ: m[4] != "", Tmp: m[5] != ""}
	if m[3] != "" {
		fi.Part, _ = strconv.Atoi(m[3])
	}
	return fi, true
}

// listFiles returns our files in dir (a missing dir is empty).
func listFiles(dir string) ([]fileInfo, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]fileInfo, 0, len(ents))
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		fi, ok := parseName(e.Name())
		if !ok {
			continue
		}
		if info, err := e.Info(); err == nil {
			fi.Size, fi.Mod = info.Size(), info.ModTime()
		} else {
			continue // removed meanwhile
		}
		out = append(out, fi)
	}
	return out, nil
}
