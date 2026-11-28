package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

const (
	candidateCheckTimeout = 20 * time.Second
	maxCandidateOutput    = 2000
	maxImportCheckRounds  = 64
)

// forbiddenOutboundFields reference other sing-box tags. Tags are generated
// by the compiler, so a user-supplied reference can only point at something
// that does not exist (or worse, at an internal object) and would make every
// later apply fail.
var forbiddenOutboundFields = []string{"detour", "domain_resolver"}

func forbiddenFieldProblems(raw json.RawMessage) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return []string{"outbound 不是合法 JSON 对象：" + err.Error()}
	}
	var p []string
	// Allowlist of protocol types and fields (rejects tor, which runs an
	// executable, and any field naming a local file).
	if err := linkparse.CheckOutbound(raw); err != nil {
		p = append(p, err.Error())
	}
	for _, f := range forbiddenOutboundFields {
		if _, ok := obj[f]; ok {
			p = append(p, fmt.Sprintf("outbound 不允许包含字段 %q（标签由系统生成）", f))
		}
	}
	return p
}

// resolveSingBox returns the binary used for candidate checks, or "".
func resolveSingBox(bin string) string {
	if bin != "" {
		return bin
	}
	p, err := exec.LookPath("sing-box")
	if err != nil {
		return ""
	}
	return p
}

// singboxCheck runs `sing-box check` on cfg in a throwaway directory. It
// returns the (trimmed) output and failed=true when sing-box rejects the
// config. When the binary is missing or the check cannot run, it returns
// failed=false: the real apply reports the problem instead.
func (s *Server) singboxCheck(ctx context.Context, cfg []byte) (out string, failed bool) {
	bin := s.sbBin
	if bin == "" {
		return "", false
	}
	if fi, err := os.Stat(bin); err != nil || fi.IsDir() {
		return "", false
	}
	dir, err := os.MkdirTemp("", "switchyard-check-*")
	if err != nil {
		s.log.Warn("candidate check: temp dir", "err", err)
		return "", false
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "config.json")
	if err := os.WriteFile(file, cfg, 0o600); err != nil {
		s.log.Warn("candidate check: write", "err", err)
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, candidateCheckTimeout)
	defer cancel()
	res, err := exec.CommandContext(ctx, bin, "--disable-color", "check", "-c", file, "-D", dir).CombinedOutput()
	if err == nil {
		return "", false
	}
	var ee *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &ee) {
		s.log.Warn("candidate check did not run", "err", err)
		return "", false
	}
	o := strings.TrimSpace(strings.ReplaceAll(string(res), file, "config.json"))
	o = strings.TrimSpace(strings.TrimPrefix(o, "FATAL[0000]"))
	if o == "" {
		o = err.Error()
	}
	if len(o) > maxCandidateOutput {
		o = o[:maxCandidateOutput]
	}
	return o, true
}

// compileCandidate compiles in (with this server's Clash settings) and
// returns the config or validation problems.
func (s *Server) compileCandidate(in compiler.Input) ([]byte, []string) {
	in.ClashAPIListen, in.ClashAPISecret = s.clash, s.secret
	cfg, err := compiler.Compile(in)
	if err == nil {
		return cfg, nil
	}
	var ve *compiler.ValidationError
	if errors.As(err, &ve) && len(ve.Problems) > 0 {
		return nil, ve.Problems
	}
	return nil, []string{err.Error()}
}

// fullCheck compiles in and runs sing-box check on the result.
func (s *Server) fullCheck(ctx context.Context, in compiler.Input) []string {
	cfg, problems := s.compileCandidate(in)
	if problems != nil {
		return problems
	}
	if out, failed := s.singboxCheck(ctx, cfg); failed {
		return []string{"sing-box 校验失败：" + out}
	}
	return nil
}

var (
	reOutboundIndex = regexp.MustCompile(`outbounds\[(\d+)\]`)
	reOutboundTag   = regexp.MustCompile(`outbound\[([^\]]+)\]`)
)

// blameTag finds the outbound tag a sing-box check error refers to.
func blameTag(out string, cfg []byte) string {
	if m := reOutboundIndex.FindStringSubmatch(out); m != nil {
		var doc struct {
			Outbounds []struct {
				Tag string `json:"tag"`
			} `json:"outbounds"`
		}
		i, err := strconv.Atoi(m[1])
		if err == nil && json.Unmarshal(cfg, &doc) == nil && i < len(doc.Outbounds) {
			return doc.Outbounds[i].Tag
		}
		return ""
	}
	if m := reOutboundTag.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// vetImport checks parsed nodes against the current state with sing-box.
// Nodes sing-box rejects are dropped and reported as LineErrors (Line 0:
// the parser does not keep line numbers per node). problems is non-nil when
// the import as a whole must be rejected.
func (s *Server) vetImport(ctx context.Context, nodes []model.Node) (kept []model.Node, rejected []linkparse.LineError, problems []string, err error) {
	for _, n := range nodes {
		if p := forbiddenFieldProblems(n.Outbound); p != nil {
			rejected = append(rejected, linkparse.LineError{Input: truncRunes(n.Name, 120), Error: strings.Join(p, "; ")})
			continue
		}
		kept = append(kept, n)
	}
	if len(kept) == 0 {
		return nil, rejected, nil, nil
	}
	in, err := s.snapshot(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	in.Devices = nil
	var maxID int64
	for _, x := range in.Nodes {
		maxID = max(maxID, x.ID)
	}
	base := in.Nodes
	for range maxImportCheckRounds {
		if len(kept) == 0 {
			return nil, rejected, nil, nil
		}
		byTag := make(map[string]int, len(kept))
		all := append([]model.Node(nil), base...)
		for i, n := range kept {
			c := n
			c.ID = maxID + 1 + int64(i)
			c.Enabled = true
			byTag[compiler.OutboundTag(model.NodeRef(c.ID))] = i
			all = append(all, c)
		}
		in.Nodes = all
		cfg, ps := s.compileCandidate(in)
		if ps != nil {
			return nil, nil, ps, nil
		}
		out, failed := s.singboxCheck(ctx, cfg)
		if !failed {
			return kept, rejected, nil, nil
		}
		i, ok := byTag[blameTag(out, cfg)]
		if !ok {
			return nil, nil, []string{"sing-box 校验失败：" + out}, nil
		}
		rejected = append(rejected, linkparse.LineError{Input: truncRunes(kept[i].Name, 120), Error: "sing-box 拒绝该节点：" + out})
		kept = append(kept[:i:i], kept[i+1:]...)
	}
	return nil, nil, []string{"sing-box 拒绝的节点过多，导入已取消"}, nil
}
