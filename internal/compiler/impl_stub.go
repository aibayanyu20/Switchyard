package compiler

// STUB — replace this file with the real implementation.

import (
	"strings"

	"switchyard/internal/model"
)

func compile(Input) ([]byte, error) {
	return nil, &ValidationError{Problems: []string{"compiler: not implemented"}}
}
func validationErrorString(e *ValidationError) string { return strings.Join(e.Problems, "; ") }
func outboundTag(r model.OutboundRef) string {
	if id, ok := r.NodeID(); ok {
		_ = id
		return strings.Replace(string(r), ":", "-", 1)
	}
	return string(r)
}
func explain(d model.Device, target string) ExplainResult {
	return ExplainResult{Host: target, RuleIndex: -1, Outbound: d.DefaultOutbound, Reason: "not implemented"}
}
