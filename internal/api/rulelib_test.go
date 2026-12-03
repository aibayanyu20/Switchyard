package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func TestRuleLibraryEndpoints(t *testing.T) {
	e := newAuthedEnv(t)
	var out struct {
		Sets []struct {
			Name, Label, Suggest string
			Order, Count, Own    int
		}
		UpdatedAt string
	}
	e.mustStatus(e.do("GET", "/api/rule-library", nil), 200).json(t, &out)
	if len(out.Sets) != len(model.Catalog) || out.UpdatedAt == "" {
		t.Fatalf("%+v", out)
	}
	for i, s := range out.Sets {
		if s.Order != i+1 || s.Count < 5 || s.Suggest == "" || s.Label == "" {
			t.Errorf("%+v", s)
		}
	}
	// an edited inline set reaches the phones at once (it is never cached)
	ctx := context.Background()
	for _, d := range []string{"one.test", "two.test"} {
		st := model.Settings{RuleSets: []model.UserRuleSet{{Name: "mine", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{Domain: []string{d}}}}}}
		if src, err := e.srv.rulesetSource(ctx, st, "user-mine"); err != nil || src.Rules[0].Domain[0] != d {
			t.Fatalf("%+v %v", src, err)
		}
	}
	var en struct {
		Entries []string
		Total   int
	}
	e.mustStatus(e.do("GET", "/api/rule-library/builtin-ai?q=claude", nil), 200).json(t, &en)
	if en.Total < 5 || len(en.Entries) != en.Total {
		t.Fatalf("%+v", en)
	}
	e.mustStatus(e.do("GET", "/api/rule-library/builtin-nope", nil), 404)
	// nothing is stored in the settings
	st, _ := e.st.GetSettings(ctx)
	if len(st.RuleSets) != 0 {
		t.Fatalf("%+v", st.RuleSets)
	}
}

// Every category decides the sites it is meant for, in the catalogue order.
func TestRuleLibraryRoutes(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	d := model.Device{ID: 1, Enabled: true, Username: "u", DefaultOutbound: "direct"}
	for i, c := range model.Catalog {
		d.Rules = append(d.Rules, model.Rule{Enabled: true, Outbound: model.NodeRef(int64(i + 1)), Note: strings.TrimPrefix(c.Name, "builtin-"), Match: model.RuleMatch{RuleSet: []string{c.Name}}})
	}
	for want, hosts := range map[string]string{
		"lan": "192.168.1.1 www.msftconnecttest.com nas.local www.universalbeijingresort.com",
		"ai": "api.openai.com claude.ai gemini.google.com us-central1-aiplatform.googleapis.com aiplatform.googleapis.com grok.com api.x.ai accounts.spacexsi.com " +
			"auth.grokusercontent.com perplexity.ai poe.com cursor.com copilot.microsoft.com api.githubcopilot.com huggingface.co suno.com meta.ai mistral.ai " +
			"production-copilot-host-eastasia.webpubsub.azure.com kimi.ai zed.dev antigravity.google.com 160.79.104.9",
		"ai-support": "challenges.cloudflare.com js.stripe.com o207216.ingest.sentry.io rum.browser-intake-datadoghq.com",
		"ads":        "googleads.g.doubleclick.net",
		"streaming":  "www.youtube.com rr1.googlevideo.com abema.tv www.dazn.com www.viu.com www.crunchyroll.com fast.com",
		"google":     "accounts.google.com www.google.com fonts.gstatic.com www.recaptcha.net",
		"cn": "chat.deepseek.com www.kimi.com www.doubao.com www.baidu.com www.hsbc.com.cn download.windowsupdate.com fe3cr.delivery.mp.microsoft.com steamcontent.com " +
			"ext1-hkg1.steamserver.net packagespc.xboxlive.com pool.ntp.org time.windows.com quickconnect.to www.htsc.com www.12306.com sts.aliyuncs.com",
		"finance":    "www.binance.com api.binance.com www.okx.com www.bybit.com bybit-exchange.github.io www.tradingview.com www.paypal.com wise.com www.ibkr.com upbit.com finance.yahoo.com basescan.org www.futu.com tigerbrokers.net",
		"social":     "x.com t.me 149.154.167.50 p16-sign.ibyteimg.com auth.meta.com zoom.us",
		"apple-push": "courier.push.apple.com init-p01st.push.apple.com 17.57.145.3",
		"bt":         "tracker.opentrackr.org kp.m-team.cc torrent.ubuntu.com",
		"speedtest":  "www.speedtest.net speed.cloudflare.com",
		"cn-more":    "www.processon.com",
		"dev":        "github.com react.com",
		"microsoft":  "login.microsoftonline.com login.live.com",
		"apple":      "www.icloud.com 17.253.1.1",
		"games":      "store.steampowered.com www.xbox.com www.minecraft.net",
		"":           "www.wikipedia.org avistaz.to anything.top linux.do",
	} {
		for _, h := range strings.Fields(hosts) {
			if r := e.srv.explainLocal(ctx, d, nil, nil, st, h); r.Note != want {
				t.Errorf("%s → %q (%s), want %q", h, r.Note, r.Reason, want)
			}
		}
	}
}

func TestRuleLibraryConvert(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "lib-ai", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"openai.com", "jsdelivr.net"}}}}}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Rules []struct {
			From     int
			Category string
		}
		Changes []struct{ Host, From, To string }
		Changed int
		Checked int
	}
	body := map[string]any{"final": "proxy", "rules": []any{map[string]any{"enabled": true, "target": "group:1", "match": map[string]any{"ruleSet": []string{"lib-ai"}}}}}
	e.mustStatus(e.do("POST", "/api/rule-library/convert", body), 200).json(t, &out)
	if len(out.Rules) != 2 || out.Checked < 1000 || out.Changed < 200 || out.Changes[0].Host != "jsdelivr.net" || out.Changes[0].To != "proxy" {
		t.Fatalf("%d rules, %d changes, first %+v", len(out.Rules), out.Changed, out.Changes[0])
	}
	body["rules"] = []any{}
	e.mustStatus(e.do("POST", "/api/rule-library/convert", body), http.StatusBadRequest)
}

// A list that is missing upstream does not keep the others from being tried;
// an unreachable source stops the round at once.
func TestRefreshRuleListsSkipsMissing(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.NotFound(w, r)
	}))
	defer ts.Close()
	st, _ := e.st.GetSettings(ctx)
	for k, l := range model.ListSources {
		defer func() { model.ListSources[k] = l }()
		model.ListSources[k] = model.ListSource{URL: ts.URL + "/" + k, Format: l.Format}
	}
	st.GeositeURL, st.GeoIPURL, st.GithubMirror = ts.URL+"/{name}", ts.URL+"/ip-{name}", ""
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, tag := range model.BundledLists() {
		if err := os.Chtimes(e.srv.lists.Path(tag), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.srv.refreshRuleLists(ctx); n != 0 || err == nil || hits != len(model.BundledLists()) {
		t.Fatalf("%d lists, %d requests, %v", n, hits, err)
	}
	ts.Close()
	if _, err := e.srv.refreshRuleLists(ctx); err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("unreachable: %v", err)
	}
}

// Switching a global rule keeps the devices that skip it out of the new one.
func TestGlobalRuleReplacesAPI(t *testing.T) {
	e := newAuthedEnv(t)
	rule := func(set string, replaces int64) map[string]any {
		return map[string]any{"match": map[string]any{"domainSuffix": []string{set}}, "outbound": "block", "replaces": replaces}
	}
	put := func(r map[string]any) int64 {
		var out struct{ Rules []model.Rule }
		e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{r}}), 200).json(t, &out)
		return out.Rules[0].ID
	}
	a := put(rule("old.example", 0))
	var d struct{ Device model.Device }
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "d", "defaultOutbound": "direct", "excludedGlobalRules": []int64{a}}), 200).json(t, &d)
	b := put(rule("new.example", a))
	got, err := e.st.GetDevice(context.Background(), d.Device.ID)
	if err != nil || len(got.ExcludedGlobalRules) != 1 || got.ExcludedGlobalRules[0] != b {
		t.Fatalf("%v, want [%d] (%v)", got.ExcludedGlobalRules, b, err)
	}
}

// The large list is converted once, and again after it changed.
func TestBinaryRuleList(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("no sing-box")
	}
	e := newAuthedEnv(t)
	e.srv.sbBin = bin
	const tag = "user-builtin-cn-more"
	get := func() []byte {
		t.Helper()
		b, err := e.srv.binaryRuleList(context.Background(), tag)
		if err != nil || !strings.HasPrefix(string(b), "SRS") {
			t.Fatalf("%d bytes, %v", len(b), err)
		}
		return b
	}
	a := get()
	if len(a) < 300_000 || len(a) > 1<<20 {
		t.Fatalf("%d bytes", len(a))
	}
	e.srv.sbBin = "/nonexistent"
	get() // from the file
	e.srv.sbBin = bin
	if err := os.WriteFile(e.srv.lists.Path(tag), []byte(`{"version":3,"rules":[{"domain_suffix":["a.test"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b := get(); len(b) > 1000 {
		t.Fatal("the old file was served")
	}
}
