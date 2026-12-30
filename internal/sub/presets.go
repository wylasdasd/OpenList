package sub

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

type PresetSpec struct {
	Key                string `json:"key"`
	Name               string `json:"name"`
	Description        string `json:"description"`
	DefaultMode        string `json:"default_mode"`
	DefaultPassHeaders string `json:"default_pass_headers"`
	DefaultUA          string `json:"default_ua"`
	DefaultValidateYAML bool  `json:"default_validate_yaml"`
	DefaultContentType string `json:"default_content_type"`
}

var builtInPresets = []PresetSpec{
	{
		Key:                 model.SubPresetProxySub,
		Name:                "代理订阅 (Clash / Mihomo / sing-box)",
		Description:         "透传流量额度、到期时间、更新间隔等订阅头信息，并默认开启 YAML 格式校验，防止改坏配置导致软路由断网。",
		DefaultMode:         model.SubModeManagedLocal,
		DefaultPassHeaders:  "subscription-userinfo,profile-update-interval,profile-web-page-url,content-disposition,content-type",
		DefaultUA:           "clash.meta",
		DefaultValidateYAML: true,
		DefaultContentType:  "text/yaml; charset=utf-8",
	},
	{
		Key:                 model.SubPresetGenericFile,
		Name:                "通用远程文件 (IPTV / 规则集 / 文本配置)",
		Description:         "适用于任意远程文件托管与变更比对，保留基本类型、文件名和修改时间信息。",
		DefaultMode:         model.SubModeManagedLocal,
		DefaultPassHeaders:  "content-type,content-disposition,last-modified",
		DefaultUA:           "OpenList/1.0",
		DefaultValidateYAML: false,
		DefaultContentType:  "",
	},
}

var slugRegexp = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func ListPresets() []PresetSpec {
	out := make([]PresetSpec, len(builtInPresets))
	copy(out, builtInPresets)
	return out
}

func GetPreset(key string) PresetSpec {
	for _, p := range builtInPresets {
		if p.Key == key {
			return p
		}
	}
	return builtInPresets[1]
}

// ApplyPresetDefaults fills empty fields on rule using its preset defaults.
func ApplyPresetDefaults(rule *model.SubRule) {
	if rule == nil {
		return
	}
	if rule.Preset == "" {
		rule.Preset = model.SubPresetProxySub
	}
	spec := GetPreset(rule.Preset)
	if rule.Mode == "" {
		rule.Mode = spec.DefaultMode
	}
	if strings.TrimSpace(rule.PassHeaders) == "" {
		rule.PassHeaders = spec.DefaultPassHeaders
	}
	if strings.TrimSpace(rule.UpstreamUA) == "" {
		rule.UpstreamUA = spec.DefaultUA
	}
	if strings.TrimSpace(rule.OutputContentType) == "" && spec.DefaultContentType != "" {
		rule.OutputContentType = spec.DefaultContentType
	}
	if rule.TimeoutSec <= 0 {
		rule.TimeoutSec = 20
	}
	if rule.HeaderCacheTTLSec < 0 {
		rule.HeaderCacheTTLSec = 0
	}
	if rule.CheckIntervalMin < 0 {
		rule.CheckIntervalMin = 0
	}
}

func GenerateToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic("sub: failed to generate random token: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func ValidateSlug(slug string) error {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return errors.New("slug 不能为空")
	}
	if strings.EqualFold(slug, "admin") {
		return errors.New("slug 不能为保留名称 admin")
	}
	if !slugRegexp.MatchString(slug) {
		return errors.New("slug 仅支持字母、数字、下划线和短横线，长度 1~64")
	}
	return nil
}

func ParsePassHeaders(raw string) []string {
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		h := strings.ToLower(strings.TrimSpace(p))
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}
