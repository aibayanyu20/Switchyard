package relay

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func TestMultiUserServerConfig(t *testing.T) {
	var list []model.InboundSpec
	for _, e := range Catalog(true) {
		if e.ID != "trojan-domain" {
			continue
		}
		sp := e.Preset
		NormalizeInbound(&sp)
		sp.Port, sp.Domain, sp.ACMEEmail = 443, "t.example.com", "me@example.com"
		list = append(list, sp)
	}
	more := []model.InboundSpec{
		{Protocol: "vless", Security: "reality", Transport: "tcp", Flow: "xtls-rprx-vision", RealityTarget: "www.microsoft.com"},
		{Protocol: "hysteria2"}, {Protocol: "tuic"}, {Protocol: "anytls"}, {Protocol: "socks"}, {Protocol: "http"},
		{Protocol: "naive"}, {Protocol: "shadowtls", HandshakeSite: "www.apple.com"}, {Protocol: "vmess", Security: "tls", Transport: "ws"},
		{Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm"}, {Protocol: "snell", Version: 5},
	}
	port := 22000
	for _, sp := range more {
		NormalizeInbound(&sp)
		sp.Port = port
		port++
		list = append(list, sp)
	}
	AssignKeys(list, nil)
	r := testServer(list)
	AssignPorts(&r)
	if p := ValidateServer(r, true); p != nil {
		t.Fatalf("invalid: %v", p)
	}
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(r, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	subs := map[int64]map[string]model.InboundSecret{}
	for _, id := range []int64{12, 3} {
		c := map[string]model.InboundSecret{}
		if !EnsureUserSecrets(c, SubscriberUserName(id), []model.Relay{r}) {
			t.Fatal("no creds generated")
		}
		if EnsureUserSecrets(c, SubscriberUserName(id), []model.Relay{r}) {
			t.Fatal("second ensure must be a no-op")
		}
		subs[id] = c
	}
	users := ServerUsersFor(r, subs)
	if len(users) != 2 || users[0].Name != "s3" {
		t.Fatalf("users %+v", users)
	}
	opts := ServerOptions{Users: users, StatsSecret: NewStatsSecret()}
	cfg, err := BuildServerConfigOpts(r, sec, true, opts)
	if err != nil {
		t.Fatal(err)
	}
	out := sbCheck(t, cfg)
	if strings.Contains(strings.ToLower(out), "deprecated") {
		t.Fatalf("deprecated:\n%s", out)
	}
	var doc struct {
		Inbounds []map[string]any `json:"inbounds"`
		Route    struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
		Experimental map[string]any `json:"experimental"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatal(err)
	}
	for _, in := range doc.Inbounds {
		users, _ := in["users"].([]any)
		switch in["type"] {
		case "shadowsocks", "snell":
			if len(users) > 1 {
				t.Fatalf("%v must stay single-user", in["type"])
			}
		default:
			if in["tag"] == "sy-shadowtls-ss" || strings.HasSuffix(in["tag"].(string), "-ss") {
				continue
			}
			if len(users) != 3 {
				t.Fatalf("%v users = %d", in["tag"], len(users))
			}
		}
		if in["type"] == "trojan" {
			fb, _ := in["fallback"].(map[string]any)
			if fb == nil || fb["server_port"].(float64) != CamouflagePort {
				t.Fatalf("trojan fallback missing: %v", in)
			}
		}
	}
	if doc.Experimental["clash_api"] == nil {
		t.Fatal("clash api missing")
	}
	n := 0
	for _, ru := range doc.Route.Rules {
		if ru["auth_user"] != nil {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("auth_user rules = %d", n)
	}
	if FullHash(r, ServerOptions{}) != SpecHash(r) || FullHash(r, opts) == SpecHash(r) {
		t.Fatal("FullHash")
	}
	// the subscriber view gives the subscriber's credentials, keeps the rest
	view := UserView(r, sec, subs[12])
	for _, sp := range r.Inbounds {
		v, ok := view.Inbounds[sp.Key]
		if !MultiUser(sp) {
			if ok {
				t.Fatalf("%s must be absent from the view", sp.Key)
			}
			continue
		}
		if !ok || v.Password != subs[12][CredKey(r.ID, sp.Key)].Password {
			t.Fatalf("%s view wrong", sp.Key)
		}
		if _, _, err := ClientOutbound(r, sp, view); err != nil {
			t.Fatalf("%s: %v", sp.Key, err)
		}
	}
	if id, ok := ParseUserName("s12"); !ok || id != 12 {
		t.Fatal("parse")
	}
	if _, ok := ParseUserName("s012"); ok {
		t.Fatal("parse non-canonical")
	}
}

func TestDeployStepsFor(t *testing.T) {
	r := model.Relay{Inbounds: []model.InboundSpec{{Protocol: "trojan", Fallback: FallbackNginx}}}
	var ids []string
	for _, s := range DeployStepsFor(r, true, false) {
		ids = append(ids, s.ID)
	}
	got := strings.Join(ids, ",")
	if !strings.Contains(got, "material,camouflage,config") || !strings.Contains(got, "firewall,agent,nodes") {
		t.Fatal(got)
	}
	if len(DeployStepsFor(model.Relay{RoleRelay: true}, true, false)) != len(DeploySteps()) {
		t.Fatal("relay-only must keep the old steps")
	}
	if _, _, ok := AgentBinary("arm64"); !ok {
		t.Log("agent binary not embedded (run make agent)")
	}
	if !strings.Contains(camouflageScript, "127.0.0.1:18080") || strings.Contains(agentInstallScript(strings.Repeat("a", 64)), "@SHA@") {
		t.Fatal("scripts")
	}
}
