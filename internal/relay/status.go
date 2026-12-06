package relay

// 服务器实时状态: a POSIX sh loop that prints one key=value line every few
// seconds, streamed over one SSH session (no root, nothing installed).

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
)

// StatusScript prints a status line every $SY_EVERY (default 3) seconds,
// reading $SY_PROC (default /proc). It needs no root and only sh, awk,
// df and sleep (busybox is enough). It exits when its stdin closes (a
// background cat watches it) or its stdout does (SIGPIPE): the SSH session
// ended. A line:
//
//	cpu=12.5 mt=33101234176 ma=25156608000 dt=105088483328 du=7944916992 rx=123 tx=456 up=527571 l1=0.08 l5=0.04 l15=0.01 os=ubuntu ar=x86_64
//
// A system without /proc/stat prints "err=notlinux" and exits 3.
const StatusScript = `P=${SY_PROC:-/proc}
I=${SY_EVERY:-3}
if [ ! -r "$P/stat" ] || [ ! -r "$P/meminfo" ]; then echo err=notlinux; exit 3; fi
exec 3<&0
( cat <&3 >/dev/null 2>&1; kill $$ 2>/dev/null ) >/dev/null 2>&1 &
W=$!
exec 3<&-
trap 'kill $W 2>/dev/null' EXIT
cpu() { awk '/^cpu /{t=0;for(i=2;i<=9&&i<=NF;i++)t+=$i;printf "%.0f %.0f\n",t,$5+$6;exit}' "$P/stat"; }
mem() { awk '/^MemTotal:/{t=$2}/^MemAvailable:/{a=$2;h=1}/^MemFree:/{f=$2}/^Buffers:/{b=$2}/^Cached:/{c=$2}END{if(!h)a=f+b+c;printf "mt=%.0f ma=%.0f",t*1024,a*1024}' "$P/meminfo"; }
dsk() { df -P -k / 2>/dev/null | awk 'NR==2{printf "dt=%.0f du=%.0f",$2*1024,$3*1024}'; }
net() { awk 'NR>2{sub(/^[ \t]+/,"");i=index($0,":");if(!i)next;n=substr($0,1,i-1);if(n=="lo"||n~/^(docker|veth|br-|virbr|tun|sy-)/)next;split(substr($0,i+1),a);r+=a[1];t+=a[9]}END{printf "rx=%.0f tx=%.0f",r,t}' "$P/net/dev" 2>/dev/null; }
upt() { awk '{printf "up=%.0f",$1}' "$P/uptime" 2>/dev/null; }
ld() { awk '{printf "l1=%s l5=%s l15=%s",$1,$2,$3}' "$P/loadavg" 2>/dev/null; }
O=$(. /etc/os-release 2>/dev/null; printf '%s' "$ID" | tr -cd 'a-zA-Z0-9._-')
M=$(uname -m 2>/dev/null | tr -cd 'a-zA-Z0-9._-')
A=$(cpu)
sleep 1
while :; do
  B=$(cpu)
  C=$(awk -v a="$A" -v b="$B" 'BEGIN{split(a,x," ");split(b,y," ");d=y[1]-x[1];if(d>0){p=(d-(y[2]-x[2]))*100/d;if(p<0)p=0;if(p>100)p=100;printf "%.1f",p}else printf "0"}')
  A=$B
  echo "cpu=$C $(mem) $(dsk) $(net) $(upt) $(ld) os=$O ar=$M" || exit 0
  sleep "$I"
done
`

// StatusSample is one line of StatusScript. Bytes, seconds, percent.
type StatusSample struct {
	CPU       float64
	MemTotal  int64
	MemAvail  int64
	DiskTotal int64
	DiskUsed  int64
	RX, TX    int64 // since boot, all real interfaces
	Uptime    int64
	Load1     float64
	Load5     float64 // v0.31
	Load15    float64 // v0.31
	OS        string  // os_id of /etc/os-release, "" = unknown
	Arch      string  // amd64, arm64, else uname -m
}

// ErrStatusNotLinux: the server has no /proc (StatusScript printed err=notlinux).
var ErrStatusNotLinux = newErr(CodeUnsupportedOS, "不是 Linux 系统，无法显示实时状态")

// ParseStatusLine parses one StatusScript line. ok is false for a line
// that is not a status line (unknown keys only, empty, garbage).
func ParseStatusLine(line string) (StatusSample, bool) {
	var s StatusSample
	known := 0
	for _, f := range strings.Fields(line) {
		k, v, found := strings.Cut(f, "=")
		if !found {
			continue
		}
		switch k {
		case "os":
			s.OS = v
			continue
		case "ar":
			s.Arch = v
			if a, ok := archMap[v]; ok {
				s.Arch = a
			}
			continue
		}
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || x < 0 || x != x {
			continue
		}
		n := int64(x)
		switch k {
		case "cpu":
			s.CPU = min(x, 100)
		case "mt":
			s.MemTotal = n
		case "ma":
			s.MemAvail = n
		case "dt":
			s.DiskTotal = n
		case "du":
			s.DiskUsed = n
		case "rx":
			s.RX = n
		case "tx":
			s.TX = n
		case "up":
			s.Uptime = n
		case "l1":
			s.Load1 = x
		case "l5":
			s.Load5 = x
		case "l15":
			s.Load15 = x
		default:
			continue
		}
		known++
	}
	if s.MemAvail > s.MemTotal {
		s.MemAvail = s.MemTotal
	}
	return s, known > 0
}

// Streamer is implemented by executors that can stream a long-running
// command's output line by line (the real SSH executor).
type Streamer interface {
	// Stream runs `sh -c cmd` as the login user (no sudo) and calls onLine
	// for every stdout line until the command exits or ctx ends. It returns
	// nil when the command exited with status 0.
	Stream(ctx context.Context, cmd string, onLine func(string)) error
}

// StreamStatus runs StatusScript on ex until ctx ends or the session
// breaks, calling onSample for every line. ex must implement Streamer.
func StreamStatus(ctx context.Context, ex Executor, onSample func(StatusSample)) error {
	st, ok := ex.(Streamer)
	if !ok {
		return newErr(CodeInternal, "这个连接不支持实时状态")
	}
	notLinux := false
	err := st.Stream(ctx, StatusScript, func(l string) {
		l = strings.TrimSpace(l)
		if l == "err=notlinux" {
			notLinux = true
			return
		}
		if s, ok := ParseStatusLine(l); ok {
			onSample(s)
		}
	})
	switch {
	case ctx.Err() != nil:
		return newErr(CodeCanceled, "已取消")
	case notLinux:
		return ErrStatusNotLinux
	case err != nil:
		var e *Error
		if errors.As(err, &e) {
			return e
		}
		return newErr(CodeSSHTimeout, "实时状态连接中断：%s", truncate(err.Error(), 200))
	}
	return newErr(CodeSSHTimeout, "实时状态连接已结束")
}

// StreamServerStatus logs in to r (with its trusted host key) and streams
// StatusScript until ctx ends or the session breaks. It always returns a
// non-nil *Error.
func StreamServerStatus(ctx context.Context, d Dialer, r model.Relay, c Credentials, onSample func(StatusSample)) error {
	return StreamServerStatusConn(ctx, d, r, c, nil, onSample)
}

// StreamServerStatusConn is StreamServerStatus that also lends out the
// connection (v0.31.2 经中转测延迟): once logged in, onConn (when not nil) is
// called with it as a Forwarder (when the executor is one), and with nil
// right before the connection is closed. onConn must not block.
func StreamServerStatusConn(ctx context.Context, d Dialer, r model.Relay, c Credentials, onConn func(Forwarder), onSample func(StatusSample)) error {
	if r.HostKeyFingerprint == "" {
		return newErr(CodeInternal, "还没有确认这台服务器的主机指纹")
	}
	// The script needs no root: no privilege check (no sudo round trips,
	// and no sudo password tried again at every reconnect).
	dial := d.Dial
	if pd, ok := d.(PlainDialer); ok {
		dial = pd.DialPlain
	}
	ex, _, err := dial(ctx, target(r), c, r.HostKeyFingerprint)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return e
		}
		if ctx.Err() != nil {
			return newErr(CodeCanceled, "已取消")
		}
		return newErr(CodeSSHTimeout, "连接失败：%s", truncate(err.Error(), 200))
	}
	defer ex.Close()
	if fw, ok := ex.(Forwarder); ok && onConn != nil {
		onConn(fw)
		defer onConn(nil) // runs before ex.Close
	}
	return StreamStatus(ctx, ex, onSample)
}

// statusStallTimeout: no line for this long means the connection is dead
// (a half-open TCP connection is otherwise noticed only after many minutes).
var statusStallTimeout = 15 * time.Second

// Stream implements Streamer. Ending ctx, or no line for
// statusStallTimeout, closes the whole connection: closing only the channel
// does not unblock a read on a dead connection.
func (e *sshExecutor) Stream(ctx context.Context, cmd string, onLine func(string)) error {
	sess, err := e.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	out, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	// The script's stdin stays open until we close it: that is how it
	// notices the end of the session even before its next write.
	inR, inW := io.Pipe()
	sess.Stdin = inR
	sess.Stderr = io.Discard
	if err := sess.Start("sh -c " + shq(cmd)); err != nil {
		inW.Close()
		return err
	}
	defer inW.Close()
	stall := statusStallTimeout
	var last atomic.Int64
	var stalled atomic.Bool
	last.Store(time.Now().UnixNano())
	wd := make(chan struct{})
	defer close(wd)
	go func() {
		tk := time.NewTicker(max(stall/5, 10*time.Millisecond))
		defer tk.Stop()
		for {
			select {
			case <-wd:
				return
			case <-ctx.Done():
				inW.Close()
				_ = sess.Signal(ssh.SIGTERM)
				// give the remote a moment, then drop the connection
				select {
				case <-wd:
				case <-time.After(time.Second):
					e.Close()
				}
				return
			case <-tk.C:
				if time.Since(time.Unix(0, last.Load())) > stall {
					stalled.Store(true)
					e.Close()
					return
				}
			}
		}
	}()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 4<<10), 64<<10)
	for sc.Scan() {
		last.Store(time.Now().UnixNano())
		onLine(sc.Text())
	}
	err = sess.Wait()
	if stalled.Load() {
		return newErr(CodeSSHTimeout, "超过 %d 秒没有收到数据，正在重连", int(stall/time.Second))
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) && ee.ExitStatus() == 3 {
		return nil // err=notlinux was printed; the caller maps it
	}
	return err
}
