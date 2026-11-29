package runtime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	probeReadyTimeout = 3 * time.Second
	probeParallel     = 16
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

func (m *Manager) probeDelays(ctx context.Context, config []byte, clashListen, secret string,
	tags []string, testURL string, timeout time.Duration) (map[string]ProbeResult, error) {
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
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "config.json")
	if err := os.WriteFile(file, config, 0o600); err != nil {
		return nil, err
	}
	out := &limitedBuffer{n: 4096}
	cmd := exec.Command(bin, "--disable-color", "run", "-c", file, "-D", dir)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start sing-box: %w", err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() {
		_ = signalKill(cmd)
		<-done
	}()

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
