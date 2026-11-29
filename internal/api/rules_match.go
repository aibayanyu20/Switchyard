package api

// Strict decoding of rule "match" objects (v0.9): unknown keys are a 400,
// and conditions that only a client-side sing-box can evaluate (process,
// package, user, Wi-Fi, network type…) get a dedicated explanation.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"switchyard/internal/model"
)

// msgClientOnlyCondition explains why client-only conditions are refused.
const msgClientOnlyCondition = "进程名、应用包名、系统用户、WiFi、网络类型等条件只有在设备本机运行 sing-box 时才能判断，Switchyard 在路由器/服务器上统一分流，看不到这些信息，因此不支持"

// requestError is a decode error whose message is written verbatim as the
// 400 response (decodeJSON).
type requestError struct{ msg string }

func (e *requestError) Error() string { return e.msg }

// matchKeys are the JSON keys of model.RuleMatch.
var matchKeys = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeFor[model.RuleMatch]()
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}()

// isClientOnlyKey reports whether k names a sing-box condition that is only
// meaningful where sing-box runs on the originating device.
func isClientOnlyKey(k string) bool {
	l := strings.ToLower(strings.ReplaceAll(k, "_", ""))
	for _, p := range []string{"process", "package", "wifi", "sourcemac", "sourcehostname"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	switch l {
	case "user", "userid", "networktype", "networkisexpensive", "networkisconstrained", "clashmode", "preferredby":
		return true
	}
	return false
}

const maxMatchNesting = 8

// checkMatchKeys validates the keys of a match object, recursing into
// logical.rules.
func checkMatchKeys(b []byte, depth int) error {
	if depth > maxMatchNesting {
		return &requestError{"组合条件最多嵌套 3 层"}
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return &requestError{"规则的 match 必须是对象：" + err.Error()}
	}
	for k, v := range obj {
		if !matchKeys[k] {
			if isClientOnlyKey(k) {
				return &requestError{msgClientOnlyCondition}
			}
			return &requestError{fmt.Sprintf("不认识的匹配条件 %q", k)}
		}
		if k != "logical" {
			continue
		}
		v = bytes.TrimSpace(v)
		if bytes.Equal(v, []byte("null")) {
			continue
		}
		var lg map[string]json.RawMessage
		if err := json.Unmarshal(v, &lg); err != nil {
			return &requestError{"logical 必须是对象 {\"mode\":…,\"rules\":[…]}"}
		}
		for lk := range lg {
			if lk != "mode" && lk != "rules" {
				return &requestError{fmt.Sprintf("logical 里不认识的字段 %q", lk)}
			}
		}
		if rr, ok := lg["rules"]; ok && !bytes.Equal(bytes.TrimSpace(rr), []byte("null")) {
			var children []json.RawMessage
			if err := json.Unmarshal(rr, &children); err != nil {
				return &requestError{"logical.rules 必须是数组"}
			}
			for _, c := range children {
				if err := checkMatchKeys(c, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// apiMatch is a model.RuleMatch decoded strictly (see checkMatchKeys).
type apiMatch model.RuleMatch

func (m *apiMatch) UnmarshalJSON(b []byte) error {
	if err := checkMatchKeys(b, 0); err != nil {
		return err
	}
	var rm model.RuleMatch
	if err := json.Unmarshal(b, &rm); err != nil {
		return err
	}
	*m = apiMatch(rm)
	return nil
}
