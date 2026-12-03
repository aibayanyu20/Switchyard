// Command gen refreshes the community lists bundled with the program
// (internal/rulelists/data). Run from the repository root before a release:
//
//	go run ./internal/rulelists/gen
//
// It needs sing-box on PATH (to read .srs files). -geosite / -geoip may also
// be local paths with {name}.
package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/rulelists"
)

func main() {
	def := model.DefaultSettings()
	geosite := flag.String("geosite", def.GeositeURL, "geosite .srs location, with {name}")
	geoip := flag.String("geoip", def.GeoIPURL, "geoip .srs location, with {name}")
	out := flag.String("out", "internal/rulelists/data", "output directory")
	flag.Parse()
	tmp, err := os.MkdirTemp("", "rulelists")
	check(err)
	defer os.RemoveAll(tmp)
	old, _ := filepath.Glob(filepath.Join(*out, "*.json.gz"))
	tags := model.BundledLists()
	slices.Sort(tags)
	files := map[string][]byte{}
	save := func(tag string, src []byte) {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = zw.Write(src)
		check(zw.Close())
		files[tag] = buf.Bytes()
		fmt.Printf("%-44s %6d entries %7d bytes\n", tag, rulelists.Count(src), buf.Len())
	}
	for _, tag := range tags {
		if l, ok := model.ListSources[tag]; ok {
			raw, err := load(l.URL)
			check(err)
			src, err := rulelists.FromDnsmasq(raw)
			check(err)
			save(tag, src)
			continue
		}
		tpl, name := *geosite, strings.TrimPrefix(tag, "geosite-")
		if n, ok := strings.CutPrefix(tag, "geoip-"); ok {
			tpl, name = *geoip, n
		}
		srs, err := load(strings.ReplaceAll(tpl, "{name}", name))
		check(err)
		in, js := filepath.Join(tmp, "x.srs"), filepath.Join(tmp, "x.json")
		check(os.WriteFile(in, srs, 0o600))
		if b, err := exec.Command("sing-box", "rule-set", "decompile", "-o", js, in).CombinedOutput(); err != nil {
			log.Fatalf("%s: %s", tag, b)
		}
		raw, err := os.ReadFile(js)
		check(err)
		src, err := rulelists.Compact(raw)
		check(err)
		save(tag, src)
	}
	// everything downloaded: replace the old set
	for _, f := range old {
		check(os.Remove(f))
	}
	for tag, b := range files {
		check(os.WriteFile(filepath.Join(*out, tag+".json.gz"), b, 0o644))
	}
	check(os.WriteFile(filepath.Join(*out, "DATE"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644))
}

func load(from string) ([]byte, error) {
	if !strings.HasPrefix(from, "http") {
		return os.ReadFile(from)
	}
	resp, err := http.Get(from)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", from, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
