package backup

import (
	"bytes"
	"context"
	"testing"
	"time"

	"switchyard/internal/model"
)

// v0.32: a backup holds the 设备专用规则方案 with its owner and source, and
// a restore brings them back with the device still on its copy.
func TestBackupPrivateProfile(t *testing.T) {
	ctx := context.Background()
	a := newInstance(t, "a.example", "alice")
	src, err := a.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "家用", FinalTarget: "proxy",
		Groups: []model.ProfileGroup{{ID: 5, Name: "AI", Kind: model.GroupKindSelect, Members: []string{"proxy", "direct"}}},
		Rules:  []model.ProfileRule{{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}, Target: "group:5", Note: "AI"}}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.st.CreateDevice(ctx, model.Device{Name: "pc", Username: "pc", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: model.OutboundDirect, Enabled: true, RuleProfileID: &src.ID})
	if err != nil {
		t.Fatal(err)
	}
	cp, err := a.st.CopyRuleProfileForDevice(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := TakeSnapshot(ctx, a.st, a.dir, "v1.2.3", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var buf bytes.Buffer
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	b := newInstance(t, "b.example", "bob")
	if _, p, err := Stage(ctx, b.st, b.dir, bytes.NewReader(buf.Bytes()), testPW, StageOptions{}, time.Now()); err != nil || p != "" {
		t.Fatalf("stage: %v %q", err, p)
	}
	b.st.Close()
	if res, err := ApplyPending(b.dir, quiet, time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	b.reopen(t)
	got, err := b.st.GetRuleProfile(ctx, cp.ID)
	if err != nil || !got.Private() || *got.OwnerDeviceID != d.ID || got.OwnerDeviceName != "pc" || got.CopiedFromID == nil ||
		*got.CopiedFromID != src.ID || got.CopiedFromName != "家用" || got.CopiedAt == nil || got.Name != "家用 · pc" ||
		len(got.Rules) != 1 || got.Rules[0].Target != "group:5" || len(got.Groups) != 1 {
		t.Fatalf("restored copy %+v %v", got, err)
	}
	dev, err := b.st.GetDevice(ctx, d.ID)
	if err != nil || dev.RuleProfileID == nil || *dev.RuleProfileID != cp.ID {
		t.Fatalf("restored device %+v %v", dev, err)
	}
}
