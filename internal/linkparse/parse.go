package linkparse

import (
	"regexp"
	"strings"

	"switchyard/internal/model"
)

var reClashProxies = regexp.MustCompile(`(?m)^proxies:`)

func parse(input string) ([]model.Node, []LineError) {
	input = strings.TrimPrefix(input, string(rune(0xFEFF)))
	return parseText(input, true)
}

func parseText(input string, allowB64 bool) ([]model.Node, []LineError) {
	t := strings.TrimSpace(input)
	if t == "" {
		return nil, nil
	}
	if t[0] == '{' || t[0] == '[' {
		return parseSingBox(t)
	}
	if reClashProxies.MatchString(input) {
		return parseClash(input)
	}
	if allowB64 && !strings.Contains(t, "://") {
		if b, err := decodeB64(t); err == nil {
			d := string(b)
			if strings.Contains(d, "://") || reClashProxies.MatchString(d) {
				return parseText(d, false)
			}
		}
	}
	return parseLines(input)
}

func parseLines(input string) (nodes []model.Node, errs []LineError) {
	for i, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if !strings.Contains(line, "://") {
			// a single base64-encoded link (or link list) on its own line
			if b, err := decodeB64(line); err == nil && strings.Contains(string(b), "://") {
				for _, sub := range strings.Split(string(b), "\n") {
					sub = strings.TrimSpace(sub)
					if sub == "" || strings.HasPrefix(sub, "#") {
						continue
					}
					if n, err := parseLink(sub); err != nil {
						errs = append(errs, lineErr(i+1, sub, err))
					} else {
						nodes = append(nodes, n)
					}
				}
				continue
			}
		}
		n, err := parseLink(line)
		if err != nil {
			errs = append(errs, lineErr(i+1, line, err))
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes, errs
}

func lineErr(line int, input string, err error) LineError {
	r := []rune(input)
	if len(r) > 120 {
		input = string(r[:120])
	}
	return LineError{Line: line, Input: input, Error: err.Error()}
}
