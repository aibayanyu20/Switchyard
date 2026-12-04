package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	probeReadyTimeout  = 3 * time.Second
	helperReadyTimeout = 10 * time.Second
	probeParallel      = 16
)

// limitedBuffer keeps the first n bytes written (start errors).
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	n   int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if room := l.n - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.buf.String())
}

// helper is a throw-away sing-box next to the main one.
type helper struct {
	m    *Manager
	cmd  *exec.Cmd
	dir  string
	out  *limitedBuffer
	done chan struct{}
	once sync.Once
}

// startHelper starts sing-box with config in a temp dir under WorkDir. The
// caller has to stop it.
func (m *Manager) startHelper(config []byte) (*helper, error) {
	bin, ok := m.bin()
	if !ok {
		return nil, errUnavailable
	}
	if err := os.MkdirAll(m.opts.WorkDir, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(m.opts.WorkDir, "probe-*")
	if err != nil {
		return nil, err
	}
	h := &helper{m: m, dir: dir, out: &limitedBuffer{n: 4096}, done: make(chan struct{})}
	file := filepath.Join(dir, "config.json")
	if err := os.WriteFile(file, config, 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	h.cmd = exec.Command(bin, "--disable-color", "run", "-c", file, "-D", dir)
	h.cmd.Stdout, h.cmd.Stderr = h.out, h.out
	h.cmd.WaitDelay = time.Second
	setProcessGroup(h.cmd)
	dieWithParent(h.cmd)
	m.helpMu.Lock()
	defer m.helpMu.Unlock()
	err = errors.New("switchyard is shutting down")
	if !m.noHelpers {
		err = h.cmd.Start()
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start sing-box: %w", err)
	}
	if m.helpers == nil {
		m.helpers = map[*helper]struct{}{}
	}
	m.helpers[h] = struct{}{}
	go func() { _ = h.cmd.Wait(); close(h.done) }()
	return h, nil
}

// stop kills the process and removes its files.
func (h *helper) stop() {
	h.once.Do(func() {
		if !isDone(h.done) {
			_ = signalKill(h.cmd)
		}
		<-h.done
		os.RemoveAll(h.dir)
		h.m.helpMu.Lock()
		delete(h.m.helpers, h)
		h.m.helpMu.Unlock()
	})
}

// stopHelpers ends every helper and lets no new one start: switchyard is
// about to exit, or sing-box shall not run.
func (m *Manager) stopHelpers() {
	m.helpMu.Lock()
	m.noHelpers = true
	all := slices.Collect(maps.Keys(m.helpers))
	m.helpMu.Unlock()
	for _, h := range all {
		h.stop()
	}
}

func (m *Manager) allowHelpers() {
	m.helpMu.Lock()
	m.noHelpers = false
	m.helpMu.Unlock()
}

func (m *Manager) runHelper(ctx context.Context, config []byte, listen string) (func(), error) {
	h, err := m.startHelper(config)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(helperReadyTimeout)
	for {
		c, err := net.DialTimeout("tcp", listen, time.Second)
		if err == nil {
			c.Close()
			if !isDone(h.done) {
				return h.stop, nil
			}
		}
		if err = ctx.Err(); err == nil && time.Now().After(deadline) {
			err = fmt.Errorf("未在 %s 内就绪", helperReadyTimeout)
		}
		if err == nil && isDone(h.done) {
			err = errors.New(h.out.String())
		}
		if err != nil {
			h.stop()
			return nil, fmt.Errorf("临时 sing-box 没有启动：%w", err)
		}
		select {
		case <-h.done:
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (m *Manager) probeDelays(ctx context.Context, config []byte, clashListen, secret string,
	tags []string, testURL string, timeout time.Duration) (map[string]ProbeResult, error) {
	h, err := m.startHelper(config)
	if err != nil {
		return nil, err
	}
	defer h.stop()
	done, out := h.done, h.out

	// Wait for the Clash API of the probe process.
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(probeReadyTimeout)
	for {
		select {
		case <-done:
			return nil, fmt.Errorf("sing-box 探测进程退出：%s", out.String())
		default:
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+clashListen+"/version", nil)
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		if resp, err := client.Do(req); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("sing-box 探测进程的 Clash API 未在 %s 内就绪：%s", probeReadyTimeout, out.String())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	res := make(map[string]ProbeResult, len(tags))
	var mu sync.Mutex
	sem := make(chan struct{}, probeParallel)
	var wg sync.WaitGroup
	for _, tag := range tags {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ms, err := delayAt(ctx, clashListen, secret, tag, testURL, timeout)
			r := ProbeResult{Ms: ms}
			if err != nil {
				r = ProbeResult{Ms: -1, Err: err.Error()}
			}
			mu.Lock()
			res[tag] = r
			mu.Unlock()
		}()
	}
	wg.Wait()
	return res, ctx.Err()
}
