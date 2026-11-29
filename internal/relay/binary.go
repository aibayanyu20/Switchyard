package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	downloadStall = 60 * time.Second
	downloadTotal = 10 * time.Minute
	// MaxTarball bounds uploads and downloads of a relay tarball.
	MaxTarball = 64 << 20
)

// BinaryStatus describes one cached tarball. SHA256 is the pin.
type BinaryStatus struct {
	Arch   string `json:"arch"`
	Cached bool   `json:"cached"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Cache holds verified sing-box release tarballs for relays
// (<data>/relay-bin/sing-box-<ver>-linux-<arch>.tar.gz).
type Cache struct {
	Dir string
	// Client downloads tarballs (nil = ProxyFromEnvironment client).
	Client *http.Client

	mu       sync.Mutex
	verified map[string]string // path -> "size:mtime" of the last verified file
}

// ValidArch reports whether arch has a pin.
func ValidArch(arch string) bool { _, ok := SingBoxSHA256[arch]; return ok }

// Path returns the cache path of arch's tarball.
func (c *Cache) Path(arch string) string { return filepath.Join(c.Dir, TarballName(arch)) }

func fileSHA(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// cachedOK reports whether the cached file exists and matches the pin.
func (c *Cache) cachedOK(arch string) (int64, bool) {
	p := c.Path(arch)
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, false
	}
	stamp := fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
	c.mu.Lock()
	if c.verified == nil {
		c.verified = map[string]string{}
	}
	ok := c.verified[p] == stamp
	c.mu.Unlock()
	if ok {
		return fi.Size(), true
	}
	sum, n, err := fileSHA(p)
	if err != nil || sum != SingBoxSHA256[arch] {
		return 0, false
	}
	c.mu.Lock()
	c.verified[p] = stamp
	c.mu.Unlock()
	return n, true
}

// Status reports whether arch's tarball is cached and verified.
func (c *Cache) Status(arch string) BinaryStatus {
	st := BinaryStatus{Arch: arch, SHA256: SingBoxSHA256[arch]}
	if c.Dir == "" || !ValidArch(arch) {
		return st
	}
	if n, ok := c.cachedOK(arch); ok {
		st.Cached, st.Size = true, n
	}
	return st
}

// Put stores r as arch's tarball after verifying it against the pin.
func (c *Cache) Put(arch string, r io.Reader) error {
	if !ValidArch(arch) {
		return newErr(CodeUnsupportedArch, "架构只能是 amd64 或 arm64")
	}
	if c.Dir == "" {
		return errors.New("relay binary cache has no directory")
	}
	return c.writeVerified(arch, io.LimitReader(r, MaxTarball+1))
}

func (c *Cache) writeVerified(arch string, r io.Reader) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	part := c.Path(arch) + ".part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(part)
		return err
	}
	if n > MaxTarball {
		os.Remove(part)
		return newErr(CodeChecksumMismatch, "文件过大")
	}
	if hex.EncodeToString(h.Sum(nil)) != SingBoxSHA256[arch] {
		os.Remove(part)
		return newErr(CodeChecksumMismatch, "文件校验失败：不是官方 sing-box %s linux-%s 安装包", SingBoxVersion, arch)
	}
	return os.Rename(part, c.Path(arch))
}

// progressReader reports bytes read and resets the stall timer.
type progressReader struct {
	r     io.Reader
	done  int64
	total int64
	fn    func(done, total int64)
	poke  func()
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		p.poke()
		if p.fn != nil && (time.Since(p.last) > 300*time.Millisecond || err == io.EOF) {
			p.last = time.Now()
			p.fn(p.done, p.total)
		}
	}
	return n, err
}

// Ensure returns the path of arch's verified tarball, downloading it (with
// mirror prefix) when it is not cached. progress (may be nil) gets byte
// counts. A download stalls out after 60s without data and 10 minutes total.
func (c *Cache) Ensure(ctx context.Context, arch, mirror string, progress func(done, total int64)) (string, error) {
	if !ValidArch(arch) {
		return "", newErr(CodeUnsupportedArch, "不支持的 CPU 架构 %s（只支持 x86_64 / arm64）", arch)
	}
	if c.Dir == "" {
		return "", newErr(CodeDownloadFailed, "下载 sing-box 失败：没有缓存目录")
	}
	if _, ok := c.cachedOK(arch); ok {
		return c.Path(arch), nil
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTotal)
	defer cancel()
	stall := time.AfterFunc(downloadStall, cancel)
	defer stall.Stop()
	client := c.Client
	if client == nil {
		client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,
			TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 60 * time.Second}}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, DownloadURL(mirror, arch), nil)
	if err != nil {
		return "", newErr(CodeDownloadFailed, "下载 sing-box 失败：%s", err.Error())
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", downloadErr(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", newErr(CodeDownloadFailed, "下载 sing-box 失败：HTTP %d", resp.StatusCode)
	}
	pr := &progressReader{r: resp.Body, total: resp.ContentLength, fn: progress,
		poke: func() { stall.Reset(downloadStall) }}
	if err := c.writeVerified(arch, io.LimitReader(pr, MaxTarball+1)); err != nil {
		var re *Error
		if errors.As(err, &re) {
			return "", err
		}
		return "", downloadErr(ctx, err)
	}
	if progress != nil {
		progress(pr.done, pr.total)
	}
	return c.Path(arch), nil
}

func downloadErr(ctx context.Context, err error) *Error {
	if ctx.Err() != nil {
		return newErr(CodeDownloadFailed, "下载 sing-box 失败：超时（网络太慢或无法访问 GitHub，可设置 GitHub 加速前缀或让中转机自己下载）")
	}
	return newErr(CodeDownloadFailed, "下载 sing-box 失败：%s", truncate(err.Error(), 200))
}
