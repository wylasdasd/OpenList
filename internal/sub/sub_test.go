package sub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

type mockRuleStore struct {
	mu    sync.Mutex
	next  uint
	rules map[uint]*model.SubRule
}

func newMockRuleStore() *mockRuleStore {
	return &mockRuleStore{
		next:  1,
		rules: make(map[uint]*model.SubRule),
	}
}

func cloneRule(r *model.SubRule) *model.SubRule {
	cp := *r
	if r.UpstreamChangedAt != nil {
		t := *r.UpstreamChangedAt
		cp.UpstreamChangedAt = &t
	}
	if r.LastCheckAt != nil {
		t := *r.LastCheckAt
		cp.LastCheckAt = &t
	}
	if r.LastActiveModTime != nil {
		t := *r.LastActiveModTime
		cp.LastActiveModTime = &t
	}
	if r.CachedHeadersAt != nil {
		t := *r.CachedHeadersAt
		cp.CachedHeadersAt = &t
	}
	return &cp
}

func (m *mockRuleStore) ListSubRules() ([]model.SubRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.SubRule, 0, len(m.rules))
	for _, r := range m.rules {
		out = append(out, *cloneRule(r))
	}
	return out, nil
}

func (m *mockRuleStore) ListEnabledSubRules() ([]model.SubRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.SubRule
	for _, r := range m.rules {
		if r.Enabled {
			out = append(out, *cloneRule(r))
		}
	}
	return out, nil
}

func (m *mockRuleStore) GetSubRuleByID(id uint) (*model.SubRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rules[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return cloneRule(r), nil
}

func (m *mockRuleStore) GetSubRuleBySlug(slug string) (*model.SubRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rules {
		if r.Slug == slug {
			return cloneRule(r), nil
		}
	}
	return nil, errors.New("not found")
}

func (m *mockRuleStore) CreateSubRule(rule *model.SubRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rule.ID = m.next
	m.next++
	m.rules[rule.ID] = cloneRule(rule)
	return nil
}

func (m *mockRuleStore) UpdateSubRule(rule *model.SubRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rules[rule.ID]; !ok {
		return errors.New("not found")
	}
	m.rules[rule.ID] = cloneRule(rule)
	return nil
}

func (m *mockRuleStore) DeleteSubRule(id uint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rules, id)
	return nil
}

type mockFile struct {
	data    []byte
	modTime time.Time
}

type mockVFSStore struct {
	mu    sync.Mutex
	files map[string]mockFile
	nowFn func() time.Time
}

func newMockVFSStore(nowFn func() time.Time) *mockVFSStore {
	return &mockVFSStore{
		files: make(map[string]mockFile),
		nowFn: nowFn,
	}
}

func (v *mockVFSStore) Stat(_ context.Context, p string) (int64, time.Time, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, ok := v.files[p]
	if !ok {
		return 0, time.Time{}, false, nil
	}
	return int64(len(f.data)), f.modTime, true, nil
}

func (v *mockVFSStore) ReadFile(_ context.Context, p string, _ int64) ([]byte, time.Time, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, ok := v.files[p]
	if !ok {
		return nil, time.Time{}, errors.New("file not found")
	}
	out := make([]byte, len(f.data))
	copy(out, f.data)
	return out, f.modTime, nil
}

func (v *mockVFSStore) WriteFile(_ context.Context, p string, data []byte, _ string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	v.files[p] = mockFile{data: cp, modTime: v.nowFn()}
	return nil
}

func TestParseSubscriptionUserinfo(t *testing.T) {
	ui := ParseSubscriptionUserinfo("Upload=100; download = 400; Total=1000; expire=1735689600")
	if ui == nil {
		t.Fatal("expected non-nil userinfo")
	}
	if ui.Upload != 100 || ui.Download != 400 || ui.Used != 500 || ui.Remaining != 500 {
		t.Fatalf("unexpected quota values: %+v", ui)
	}
	if ui.UsedPercent != 50 {
		t.Fatalf("expected 50%%, got %v", ui.UsedPercent)
	}
	if ui.ExpireTime == nil || ui.ExpireTime.Unix() != 1735689600 {
		t.Fatalf("unexpected expire time: %+v", ui.ExpireTime)
	}

	partial := ParseSubscriptionUserinfo("download=200")
	if partial == nil || !partial.HasDownload || partial.HasTotal || partial.HasExpire {
		t.Fatalf("unexpected partial parse: %+v", partial)
	}
}

func TestValidateYAMLContent(t *testing.T) {
	valid := []byte("mixed-port: 7890\nproxies:\n  - name: demo\n    type: ss\n")
	if err := ValidateYAMLContent(valid); err != nil {
		t.Fatalf("expected valid YAML, got %v", err)
	}
	if err := ValidateYAMLContent([]byte("```yaml\nport: 7890\n```")); err == nil {
		t.Fatal("expected markdown fence error")
	}
	if err := ValidateYAMLContent([]byte("port: 7890\n  bad: indent")); err == nil {
		t.Fatal("expected YAML syntax error")
	}
	if err := ValidateYAMLContent([]byte("   \n  ")); err == nil {
		t.Fatal("expected empty YAML error")
	}
}

func TestComputeLineDiff(t *testing.T) {
	a := []byte("line1\nline2\nline3\n")
	b := []byte("line1\nline2\nline3\n")
	if d := ComputeLineDiff(a, b); d.Changed {
		t.Fatalf("expected unchanged, got %+v", d)
	}

	c := []byte("line1\nline2-mod\nline3\nline4\n")
	d := ComputeLineDiff(a, c)
	if !d.Changed || d.AddedLines != 2 || d.RemovedLines != 1 {
		t.Fatalf("unexpected diff stats: %+v", d)
	}
	if !strings.Contains(d.Unified, "-line2") || !strings.Contains(d.Unified, "+line2-mod") || !strings.Contains(d.Unified, "+line4") {
		t.Fatalf("unexpected unified diff:\n%s", d.Unified)
	}

	// Large diff truncation guard
	var bigA, bigB strings.Builder
	for i := 0; i < 1700; i++ {
		bigA.WriteString("old-" + string(rune('a'+(i%26))) + "\n")
		bigB.WriteString("new-" + string(rune('a'+(i%26))) + "\n")
	}
	bd := ComputeLineDiff([]byte(bigA.String()), []byte(bigB.String()))
	if !bd.Changed || !bd.Truncated {
		t.Fatalf("expected truncated large diff, got changed=%v truncated=%v", bd.Changed, bd.Truncated)
	}
}

func TestServiceWorkflow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 4, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	var upstreamBody atomic.Value
	var upstreamFail atomic.Bool
	var upstreamQuota atomic.Value
	upstreamBody.Store("proxies:\n  - name: node-a\n")
	upstreamQuota.Store("upload=10; download=20; total=100; expire=1800000000")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamFail.Load() {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		w.Header().Set("Subscription-Userinfo", upstreamQuota.Load().(string))
		w.Header().Set("Profile-Update-Interval", "24")
		w.Header().Set("ETag", `"upstream-etag"`)
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		_, _ = w.Write([]byte(upstreamBody.Load().(string)))
	}))
	defer srv.Close()

	store := newMockRuleStore()
	vfs := newMockVFSStore(nowFn)
	svc := NewService(store, vfs, t.TempDir())
	svc.nowFn = nowFn

	rule := &model.SubRule{
		Name:              "Router Clash",
		Slug:              "router",
		Token:             "secret-token",
		Enabled:           true,
		Preset:            model.SubPresetProxySub,
		Mode:              model.SubModeManagedLocal,
		UpstreamURL:       srv.URL,
		RawVFSPath:        "/clash/raw.yaml",
		ActiveVFSPath:     "/clash/config.yaml",
		HeaderCacheTTLSec: 300,
	}
	ApplyPresetDefaults(rule)
	rule.ValidateYAML = true
	if err := store.CreateSubRule(rule); err != nil {
		t.Fatal(err)
	}

	// 1. First check establishes baseline, writes raw file, caches userinfo.
	res, err := svc.CheckUpstream(ctx, rule.ID, false)
	if err != nil {
		t.Fatalf("first check failed: %v", err)
	}
	if res.Changed || res.Userinfo == nil || res.Userinfo.Total != 100 {
		t.Fatalf("unexpected first check result: %+v", res)
	}
	if _, _, ok, _ := vfs.Stat(ctx, "/clash/raw.yaml"); !ok {
		t.Fatal("expected raw file to be saved")
	}

	// Seed user's AI-modified active file.
	activeV1 := []byte("mixed-port: 7890\nproxies:\n  - name: node-a-custom\n")
	if _, err := svc.UploadActive(ctx, rule.ID, activeV1); err != nil {
		t.Fatalf("upload active failed: %v", err)
	}

	// 2. Upstream changes -> marks UpstreamChanged, updates raw, leaves active untouched.
	now = now.Add(time.Minute)
	upstreamBody.Store("proxies:\n  - name: node-a\n  - name: node-b\n")
	upstreamQuota.Store("upload=30; download=40; total=100; expire=1800000000")
	res2, err := svc.CheckUpstream(ctx, rule.ID, false)
	if err != nil {
		t.Fatalf("second check failed: %v", err)
	}
	if !res2.Changed || !res2.Rule.UpstreamChanged {
		t.Fatalf("expected upstream changed flag, got %+v", res2)
	}
	rawBytes, _, _ := vfs.ReadFile(ctx, "/clash/raw.yaml", MaxSubFileBytes)
	if !strings.Contains(string(rawBytes), "node-b") {
		t.Fatalf("expected raw file updated, got %s", string(rawBytes))
	}
	activeBytes, _, _ := vfs.ReadFile(ctx, "/clash/config.yaml", MaxSubFileBytes)
	if string(activeBytes) != string(activeV1) {
		t.Fatalf("active file must NOT be overwritten by upstream check, got %s", string(activeBytes))
	}
	diff, err := svc.GetDiff(ctx, rule.ID)
	if err != nil || !diff.Changed || diff.AddedLines == 0 {
		t.Fatalf("expected non-empty diff, got %+v err=%v", diff, err)
	}

	// 3. ServeSubscription returns active body + live upstream headers, without ETag.
	served, status, err := svc.ServeSubscription(ctx, "router", "secret-token", "clash.meta", false)
	if err != nil || status != 200 {
		t.Fatalf("serve failed: status=%d err=%v", status, err)
	}
	if string(served.Body) != string(activeV1) {
		t.Fatalf("expected active body, got %s", string(served.Body))
	}
	if served.Headers["subscription-userinfo"] != "upload=30; download=40; total=100; expire=1800000000" {
		t.Fatalf("unexpected userinfo header: %+v", served.Headers)
	}
	if _, hasETag := served.Headers["etag"]; hasETag {
		t.Fatal("upstream ETag must not be forwarded")
	}

	// 4. Upstream error falls back to cached headers and still returns HTTP 200.
	now = now.Add(10 * time.Minute)
	upstreamFail.Store(true)
	servedFallback, status, err := svc.ServeSubscription(ctx, "router", "secret-token", "clash.meta", false)
	if err != nil || status != 200 {
		t.Fatalf("expected fallback 200, got status=%d err=%v", status, err)
	}
	if servedFallback.Headers["subscription-userinfo"] != "upload=30; download=40; total=100; expire=1800000000" {
		t.Fatalf("expected cached userinfo on upstream failure, got %+v", servedFallback.Headers)
	}
	upstreamFail.Store(false)

	// 5. UploadActive rejects broken YAML and accepts valid YAML clearing UpstreamChanged.
	if _, err := svc.UploadActive(ctx, rule.ID, []byte("```yaml\nbroken\n```")); err == nil {
		t.Fatal("expected broken YAML to be rejected")
	}
	activeV2 := []byte("mixed-port: 7890\nproxies:\n  - name: node-a-custom\n  - name: node-b-custom\n")
	updated, err := svc.UploadActive(ctx, rule.ID, activeV2)
	if err != nil {
		t.Fatalf("expected valid active upload, got %v", err)
	}
	if updated.UpstreamChanged {
		t.Fatal("expected UpstreamChanged cleared after uploading active file")
	}

	// 6. External VFS update auto-clears UpstreamChanged.
	now = now.Add(10 * time.Minute)
	upstreamBody.Store("proxies:\n  - name: node-c\n")
	if res3, err := svc.CheckUpstream(ctx, rule.ID, false); err != nil || !res3.Changed {
		t.Fatalf("expected third check change, got %+v err=%v", res3, err)
	}
	now = now.Add(2 * time.Minute)
	_ = vfs.WriteFile(ctx, "/clash/config.yaml", []byte("mixed-port: 7890\nproxies:\n  - name: node-c-manual\n"), "text/yaml")
	rAfterCheck, _ := store.GetSubRuleByID(rule.ID)
	view := svc.BuildStatusView(ctx, rAfterCheck)
	if view.UpstreamChanged {
		t.Fatal("expected external VFS update to auto-clear UpstreamChanged")
	}

	// 7. AckUpstreamChange clears UpstreamChanged.
	now = now.Add(10 * time.Minute)
	upstreamBody.Store("proxies:\n  - name: node-d\n")
	if res4, err := svc.CheckUpstream(ctx, rule.ID, false); err != nil || !res4.Changed {
		t.Fatalf("expected fourth check change, got %+v err=%v", res4, err)
	}
	acked, err := svc.AckUpstreamChange(ctx, rule.ID)
	if err != nil || acked.UpstreamChanged {
		t.Fatalf("expected ack to clear UpstreamChanged, got %+v err=%v", acked, err)
	}

	// 8. Live proxy mode returns upstream body directly.
	rLive, _ := store.GetSubRuleByID(rule.ID)
	rLive.Mode = model.SubModeLiveProxy
	_ = store.UpdateSubRule(rLive)
	liveRes, status, err := svc.ServeSubscription(ctx, "router", "secret-token", "clash.meta", false)
	if err != nil || status != 200 || !strings.Contains(string(liveRes.Body), "node-d") {
		t.Fatalf("unexpected live proxy result: status=%d err=%v body=%s", status, err, string(liveRes.Body))
	}

	// 9. Auth & not-found guards.
	if _, status, _ := svc.ServeSubscription(ctx, "router", "wrong-token", "clash.meta", false); status != 403 {
		t.Fatalf("expected 403 for wrong token, got %d", status)
	}
	if _, status, _ := svc.ServeSubscription(ctx, "missing", "secret-token", "clash.meta", false); status != 404 {
		t.Fatalf("expected 404 for missing slug, got %d", status)
	}
	rLive.Enabled = false
	_ = store.UpdateSubRule(rLive)
	if _, status, _ := svc.ServeSubscription(ctx, "router", "secret-token", "clash.meta", false); status != 404 {
		t.Fatalf("expected 404 for disabled rule, got %d", status)
	}
}
