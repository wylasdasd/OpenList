package sub

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdpath "path"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
)

// RuleStore abstracts database persistence for testability.
type RuleStore interface {
	ListSubRules() ([]model.SubRule, error)
	ListEnabledSubRules() ([]model.SubRule, error)
	GetSubRuleByID(id uint) (*model.SubRule, error)
	GetSubRuleBySlug(slug string) (*model.SubRule, error)
	CreateSubRule(rule *model.SubRule) error
	UpdateSubRule(rule *model.SubRule) error
	DeleteSubRule(id uint) error
}

type dbRuleStore struct{}

func (dbRuleStore) ListSubRules() ([]model.SubRule, error)        { return db.ListSubRules() }
func (dbRuleStore) ListEnabledSubRules() ([]model.SubRule, error) { return db.ListEnabledSubRules() }
func (dbRuleStore) GetSubRuleByID(id uint) (*model.SubRule, error) {
	return db.GetSubRuleByID(id)
}
func (dbRuleStore) GetSubRuleBySlug(slug string) (*model.SubRule, error) {
	return db.GetSubRuleBySlug(slug)
}
func (dbRuleStore) CreateSubRule(rule *model.SubRule) error { return db.CreateSubRule(rule) }
func (dbRuleStore) UpdateSubRule(rule *model.SubRule) error { return db.UpdateSubRule(rule) }
func (dbRuleStore) DeleteSubRule(id uint) error             { return db.DeleteSubRule(id) }

type Service struct {
	store       RuleStore
	vfs         VFSStore
	snapshotDir string
	fetcher     func(ctx context.Context, rule *model.SubRule, clientUA string) (*UpstreamResponse, error)
	ruleLocks   sync.Map // map[uint]*sync.Mutex
	nowFn       func() time.Time
}

var (
	defaultOnce sync.Once
	defaultSvc  *Service
)

func Default() *Service {
	defaultOnce.Do(func() {
		defaultSvc = NewService(dbRuleStore{}, OpenListVFSStore{}, "")
	})
	return defaultSvc
}

func NewService(store RuleStore, vfs VFSStore, snapshotDir string) *Service {
	return &Service{
		store:       store,
		vfs:         vfs,
		snapshotDir: snapshotDir,
		fetcher:     FetchUpstream,
		nowFn:       time.Now,
	}
}

func (s *Service) lockRule(ruleID uint) func() {
	v, _ := s.ruleLocks.LoadOrStore(ruleID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func NormalizedSHA256(data []byte) string {
	norm := normalizeLineEndings(data)
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

type CheckResult struct {
	Rule     *model.SubRule        `json:"rule"`
	Changed  bool                  `json:"changed"`
	Headers  map[string]string     `json:"headers"`
	Userinfo *SubscriptionUserinfo `json:"userinfo,omitempty"`
	Diff     *DiffResult           `json:"diff,omitempty"`
}

type ServeResult struct {
	Body        []byte
	Headers     map[string]string
	ContentType string
	Filename    string
	Rule        *model.SubRule
}

type RuleStatusView struct {
	model.SubRule
	ActiveExists  bool                  `json:"active_exists"`
	ActiveSize    int64                 `json:"active_size"`
	ActiveModTime *time.Time            `json:"active_mod_time"`
	RawExists     bool                  `json:"raw_exists"`
	Userinfo      *SubscriptionUserinfo `json:"userinfo,omitempty"`
	CachedHeaders map[string]string     `json:"cached_headers"`
	SubPath       string                `json:"sub_path"`
}

func (s *Service) BuildStatusView(ctx context.Context, rule *model.SubRule) RuleStatusView {
	view := RuleStatusView{
		SubRule:       *rule,
		CachedHeaders: parseJSONStringMap(rule.CachedHeadersJSON),
		SubPath:       fmt.Sprintf("/@sub/%s?token=%s", rule.Slug, rule.Token),
	}
	if view.CachedHeaders == nil {
		view.CachedHeaders = map[string]string{}
	}
	if ui := view.CachedHeaders["subscription-userinfo"]; ui != "" {
		view.Userinfo = ParseSubscriptionUserinfo(ui)
	}
	if strings.TrimSpace(rule.ActiveVFSPath) != "" {
		exists, size, mt := s.SyncActiveState(ctx, rule)
		view.SubRule = *rule
		view.ActiveExists = exists
		view.ActiveSize = size
		view.ActiveModTime = mt
	}
	if strings.TrimSpace(rule.RawVFSPath) != "" {
		if _, _, ok, err := s.vfs.Stat(ctx, rule.RawVFSPath); err == nil && ok {
			view.RawExists = true
		}
	}
	if !view.RawExists {
		if _, err := s.ReadSnapshot(rule.ID, snapshotLatestName); err == nil {
			view.RawExists = true
		}
	}
	return view
}

func (s *Service) applyUpstreamResponse(ctx context.Context, rule *model.SubRule, resp *UpstreamResponse, forceSaveRaw bool) (bool, *DiffResult, error) {
	now := s.nowFn().UTC()
	headersJSON, _ := json.Marshal(resp.Headers)
	rule.CachedHeadersJSON = string(headersJSON)
	rule.CachedHeadersAt = &now
	rule.LastCheckAt = &now
	rule.LastCheckError = ""

	newHash := NormalizedSHA256(resp.Body)
	var diff *DiffResult
	changed := false

	rawMime := mimeForRule(rule, rule.RawVFSPath)
	writeRawIfConfigured := func() error {
		if strings.TrimSpace(rule.RawVFSPath) == "" {
			return nil
		}
		return s.vfs.WriteFile(ctx, rule.RawVFSPath, resp.Body, rawMime)
	}

	if rule.BaselineHash == "" {
		// First check ever: establish baseline and save raw snapshot (never touch active file).
		if err := s.WriteSnapshot(rule.ID, snapshotBaselineName, resp.Body); err != nil {
			return false, nil, fmt.Errorf("保存基线快照失败: %w", err)
		}
		if err := s.WriteSnapshot(rule.ID, snapshotLatestName, resp.Body); err != nil {
			return false, nil, fmt.Errorf("保存最新快照失败: %w", err)
		}
		rule.BaselineHash = newHash
		rule.LatestUpstreamHash = newHash
		rule.UpstreamChanged = false
		if err := writeRawIfConfigured(); err != nil {
			return false, nil, fmt.Errorf("写入源头原版文件失败: %w", err)
		}
	} else if newHash != rule.BaselineHash {
		// Upstream changed! Record latest snapshot & raw file, leave active file untouched.
		changed = true
		if err := s.WriteSnapshot(rule.ID, snapshotLatestName, resp.Body); err != nil {
			return false, nil, fmt.Errorf("保存最新快照失败: %w", err)
		}
		if !rule.UpstreamChanged || rule.LatestUpstreamHash != newHash {
			rule.UpstreamChangedAt = &now
		}
		rule.LatestUpstreamHash = newHash
		rule.UpstreamChanged = true
		if err := writeRawIfConfigured(); err != nil {
			return false, nil, fmt.Errorf("更新源头原版文件失败: %w", err)
		}
		if baseBytes, err := s.ReadSnapshot(rule.ID, snapshotBaselineName); err == nil {
			d := ComputeLineDiff(baseBytes, resp.Body)
			diff = &d
		}
	} else {
		// Unchanged relative to baseline.
		rule.LatestUpstreamHash = newHash
		rule.UpstreamChanged = false
		if _, err := s.ReadSnapshot(rule.ID, snapshotLatestName); err != nil {
			_ = s.WriteSnapshot(rule.ID, snapshotLatestName, resp.Body)
		}
		if strings.TrimSpace(rule.RawVFSPath) != "" {
			if forceSaveRaw {
				if err := writeRawIfConfigured(); err != nil {
					return false, nil, fmt.Errorf("写入源头原版文件失败: %w", err)
				}
			} else if _, _, exists, err := s.vfs.Stat(ctx, rule.RawVFSPath); err == nil && !exists {
				if err := writeRawIfConfigured(); err != nil {
					return false, nil, fmt.Errorf("写入源头原版文件失败: %w", err)
				}
			}
		}
	}

	if err := s.store.UpdateSubRule(rule); err != nil {
		return changed, diff, err
	}
	return changed, diff, nil
}

func (s *Service) CheckUpstream(ctx context.Context, ruleID uint, forceSaveRaw bool) (*CheckResult, error) {
	unlock := s.lockRule(ruleID)
	defer unlock()

	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, err
	}

	resp, err := s.fetcher(ctx, rule, "")
	if err != nil {
		now := s.nowFn().UTC()
		rule.LastCheckAt = &now
		rule.LastCheckError = err.Error()
		_ = s.store.UpdateSubRule(rule)
		return nil, err
	}

	changed, diff, err := s.applyUpstreamResponse(ctx, rule, resp, forceSaveRaw)
	if err != nil {
		return nil, err
	}
	res := &CheckResult{
		Rule:    rule,
		Changed: changed,
		Headers: resp.Headers,
		Diff:    diff,
	}
	if ui := resp.Headers["subscription-userinfo"]; ui != "" {
		res.Userinfo = ParseSubscriptionUserinfo(ui)
	}
	return res, nil
}

// SyncActiveState inspects ActiveVFSPath and clears UpstreamChanged automatically
// when a newer modified active file is detected after UpstreamChangedAt.
func (s *Service) SyncActiveState(ctx context.Context, rule *model.SubRule) (bool, int64, *time.Time) {
	if rule == nil || strings.TrimSpace(rule.ActiveVFSPath) == "" {
		return false, 0, nil
	}
	size, modTime, exists, err := s.vfs.Stat(ctx, rule.ActiveVFSPath)
	if err != nil || !exists {
		return false, 0, nil
	}
	mt := modTime.UTC()
	if rule.UpstreamChanged && rule.UpstreamChangedAt != nil && mt.After(*rule.UpstreamChangedAt) {
		if data, _, rErr := s.vfs.ReadFile(ctx, rule.ActiveVFSPath, MaxSubFileBytes); rErr == nil {
			activeHash := NormalizedSHA256(data)
			if rule.LastActiveHash == "" || activeHash != rule.LastActiveHash {
				if err := s.PromoteLatestToBaseline(rule.ID); err != nil {
					log.Warnf("sub rule [%s]: promote snapshot failed: %v", rule.Slug, err)
				}
				if rule.LatestUpstreamHash != "" {
					rule.BaselineHash = rule.LatestUpstreamHash
				}
				rule.UpstreamChanged = false
				rule.LastActiveHash = activeHash
				rule.LastActiveModTime = &mt
				_ = s.store.UpdateSubRule(rule)
			}
		}
	}
	return true, size, &mt
}

func (s *Service) UploadActive(ctx context.Context, ruleID uint, data []byte) (*model.SubRule, error) {
	unlock := s.lockRule(ruleID)
	defer unlock()

	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rule.ActiveVFSPath) == "" {
		return nil, errors.New("未配置生效文件路径 (active_vfs_path)")
	}
	if rule.ValidateYAML {
		if err := ValidateYAMLContent(data); err != nil {
			return nil, err
		}
	}
	if err := s.vfs.WriteFile(ctx, rule.ActiveVFSPath, data, mimeForRule(rule, rule.ActiveVFSPath)); err != nil {
		return nil, fmt.Errorf("写入生效文件失败: %w", err)
	}
	now := s.nowFn().UTC()
	rule.LastActiveHash = NormalizedSHA256(data)
	rule.LastActiveModTime = &now
	if rule.UpstreamChanged || rule.LatestUpstreamHash != "" {
		if err := s.PromoteLatestToBaseline(rule.ID); err != nil {
			log.Debugf("sub rule [%s]: promote latest snapshot skipped: %v", rule.Slug, err)
		}
		if rule.LatestUpstreamHash != "" {
			rule.BaselineHash = rule.LatestUpstreamHash
		}
		rule.UpstreamChanged = false
	}
	if err := s.store.UpdateSubRule(rule); err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *Service) AckUpstreamChange(ctx context.Context, ruleID uint) (*model.SubRule, error) {
	unlock := s.lockRule(ruleID)
	defer unlock()

	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, err
	}
	if rule.LatestUpstreamHash != "" {
		if err := s.PromoteLatestToBaseline(rule.ID); err != nil {
			log.Warnf("sub rule [%s]: promote snapshot on ack failed: %v", rule.Slug, err)
		}
		rule.BaselineHash = rule.LatestUpstreamHash
	}
	rule.UpstreamChanged = false
	if err := s.store.UpdateSubRule(rule); err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *Service) GetDiff(ctx context.Context, ruleID uint) (*DiffResult, error) {
	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, err
	}
	base, err := s.ReadSnapshot(rule.ID, snapshotBaselineName)
	if err != nil {
		return nil, errors.New("尚未建立基线快照，请先执行一次「检查上游」")
	}
	latest, err := s.ReadSnapshot(rule.ID, snapshotLatestName)
	if err != nil {
		if strings.TrimSpace(rule.RawVFSPath) != "" {
			latest, _, err = s.vfs.ReadFile(ctx, rule.RawVFSPath, MaxSubFileBytes)
		}
		if err != nil {
			return nil, errors.New("未找到最新上游快照，请先执行一次「检查上游」")
		}
	}
	d := ComputeLineDiff(base, latest)
	return &d, nil
}

func (s *Service) GetRawBytes(ctx context.Context, ruleID uint) ([]byte, string, error) {
	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, "", err
	}
	filename := rule.Slug + ".raw"
	if strings.TrimSpace(rule.RawVFSPath) != "" {
		filename = stdpath.Base(utils.FixAndCleanPath(rule.RawVFSPath))
		if data, _, rErr := s.vfs.ReadFile(ctx, rule.RawVFSPath, MaxSubFileBytes); rErr == nil {
			return data, filename, nil
		}
	}
	if data, rErr := s.ReadSnapshot(rule.ID, snapshotLatestName); rErr == nil {
		if rule.Preset == model.SubPresetProxySub && !strings.Contains(filename, ".") {
			filename += ".yaml"
		}
		return data, filename, nil
	}
	return nil, "", errors.New("尚未下载源头原版文件，请先执行「检查上游」")
}

func (s *Service) ValidateActive(ctx context.Context, ruleID uint) (map[string]any, error) {
	rule, err := s.store.GetSubRuleByID(ruleID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rule.ActiveVFSPath) == "" {
		return nil, errors.New("未配置生效文件路径")
	}
	data, modTime, err := s.vfs.ReadFile(ctx, rule.ActiveVFSPath, MaxSubFileBytes)
	if err != nil {
		return nil, fmt.Errorf("读取生效文件失败: %w", err)
	}
	res := map[string]any{
		"size":     len(data),
		"mod_time": modTime,
		"sha256":   NormalizedSHA256(data),
		"valid":    true,
		"message":  "文件可正常读取",
	}
	if rule.ValidateYAML || rule.Preset == model.SubPresetProxySub {
		if vErr := ValidateYAMLContent(data); vErr != nil {
			res["valid"] = false
			res["message"] = vErr.Error()
		} else {
			res["message"] = "YAML 格式校验通过"
		}
	}
	return res, nil
}

func (s *Service) ServeSubscription(ctx context.Context, slug, token, clientUA string, forceRefresh bool) (*ServeResult, int, error) {
	rule, err := s.store.GetSubRuleBySlug(slug)
	if err != nil || rule == nil || !rule.Enabled {
		return nil, 404, errors.New("subscription not found")
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(rule.Token)) != 1 {
		return nil, 403, errors.New("forbidden")
	}

	if rule.Mode == model.SubModeLiveProxy {
		resp, err := s.fetcher(ctx, rule, clientUA)
		if err != nil {
			log.Warnf("sub live proxy [%s] upstream error: %v", rule.Slug, err)
			return nil, 502, errors.New("upstream fetch failed")
		}
		headers := buildOutgoingHeaders(rule, resp.Headers)
		ct := resolveContentType(rule, headers, rule.OutputFilename)
		return &ServeResult{
			Body:        resp.Body,
			Headers:     headers,
			ContentType: ct,
			Filename:    strings.TrimSpace(rule.OutputFilename),
			Rule:        rule,
		}, 200, nil
	}

	// Managed local mode: serve user-modified ActiveVFSPath + live/cached upstream headers.
	if strings.TrimSpace(rule.ActiveVFSPath) == "" {
		return nil, 404, errors.New("active file path not configured")
	}
	s.SyncActiveState(ctx, rule)

	data, _, err := s.vfs.ReadFile(ctx, rule.ActiveVFSPath, MaxSubFileBytes)
	if err != nil {
		log.Warnf("sub rule [%s] read active file failed: %v", rule.Slug, err)
		return nil, 404, errors.New("active file not found")
	}
	if rule.ValidateYAML {
		if err := ValidateYAMLContent(data); err != nil {
			log.Warnf("sub rule [%s] active YAML invalid: %v", rule.Slug, err)
			return nil, 500, fmt.Errorf("active config validation failed: %w", err)
		}
	}

	cachedHeaders := parseJSONStringMap(rule.CachedHeadersJSON)
	if cachedHeaders == nil {
		cachedHeaders = map[string]string{}
	}
	ttl := time.Duration(rule.HeaderCacheTTLSec) * time.Second
	needRefresh := forceRefresh || rule.CachedHeadersAt == nil || (ttl > 0 && s.nowFn().Sub(*rule.CachedHeadersAt) >= ttl) || (ttl == 0 && len(cachedHeaders) == 0)
	if needRefresh {
		unlock := s.lockRule(rule.ID)
		// Re-read rule after lock in case another request just refreshed it.
		if freshRule, rErr := s.store.GetSubRuleByID(rule.ID); rErr == nil {
			rule = freshRule
			cachedHeaders = parseJSONStringMap(rule.CachedHeadersJSON)
			if cachedHeaders == nil {
				cachedHeaders = map[string]string{}
			}
			stillNeed := forceRefresh || rule.CachedHeadersAt == nil || (ttl > 0 && s.nowFn().Sub(*rule.CachedHeadersAt) >= ttl) || (ttl == 0 && len(cachedHeaders) == 0)
			if stillNeed {
				if resp, fErr := s.fetcher(ctx, rule, clientUA); fErr == nil {
					if _, _, uErr := s.applyUpstreamResponse(ctx, rule, resp, false); uErr != nil {
						log.Warnf("sub rule [%s] save upstream state failed: %v", rule.Slug, uErr)
					}
					cachedHeaders = resp.Headers
				} else {
					now := s.nowFn().UTC()
					rule.LastCheckAt = &now
					rule.LastCheckError = fErr.Error()
					_ = s.store.UpdateSubRule(rule)
					log.Warnf("sub rule [%s] header refresh failed, falling back to cache: %v", rule.Slug, fErr)
				}
			}
		}
		unlock()
	}

	headers := buildOutgoingHeaders(rule, cachedHeaders)
	filename := strings.TrimSpace(rule.OutputFilename)
	if filename == "" {
		filename = stdpath.Base(utils.FixAndCleanPath(rule.ActiveVFSPath))
	}
	ct := resolveContentType(rule, headers, filename)
	return &ServeResult{
		Body:        data,
		Headers:     headers,
		ContentType: ct,
		Filename:    filename,
		Rule:        rule,
	}, 200, nil
}

func buildOutgoingHeaders(rule *model.SubRule, upstream map[string]string) map[string]string {
	out := make(map[string]string, len(upstream)+4)
	passSet := make(map[string]struct{})
	for _, h := range ParsePassHeaders(rule.PassHeaders) {
		passSet[h] = struct{}{}
	}
	for k, v := range upstream {
		lk := strings.ToLower(strings.TrimSpace(k))
		if _, blocked := blockedRespHeaders[lk]; blocked {
			continue
		}
		if len(passSet) > 0 {
			if _, allowed := passSet[lk]; !allowed {
				continue
			}
		}
		if v != "" {
			out[lk] = v
		}
	}
	for k, v := range parseJSONStringMap(rule.StaticRespHeaders) {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		if _, blocked := blockedRespHeaders[lk]; blocked {
			continue
		}
		out[lk] = v
	}
	if fn := strings.TrimSpace(rule.OutputFilename); fn != "" {
		out["content-disposition"] = utils.GenerateContentDisposition(fn)
	}
	return out
}

func resolveContentType(rule *model.SubRule, headers map[string]string, filename string) string {
	if ct := strings.TrimSpace(rule.OutputContentType); ct != "" {
		return ct
	}
	if ct := strings.TrimSpace(headers["content-type"]); ct != "" {
		return ct
	}
	if filename != "" {
		return utils.GetMimeType(filename)
	}
	return "application/octet-stream"
}

func mimeForRule(rule *model.SubRule, vfsPath string) string {
	if ct := strings.TrimSpace(rule.OutputContentType); ct != "" {
		return ct
	}
	if rule.Preset == model.SubPresetProxySub {
		return "text/yaml; charset=utf-8"
	}
	if vfsPath != "" {
		return utils.GetMimeType(stdpath.Base(vfsPath))
	}
	return "application/octet-stream"
}
