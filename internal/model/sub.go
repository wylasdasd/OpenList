package model

import (
	"time"
)

const (
	SubPresetProxySub    = "proxy_sub"
	SubPresetGenericFile = "generic_file"

	SubModeManagedLocal = "managed_local"
	SubModeLiveProxy    = "live_proxy"
)

// SubRule represents a generic remote file hosting & proxy rule.
// Every indexed string column specifies an explicit size for MySQL compatibility.
type SubRule struct {
	ID        uint      `gorm:"primarykey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Name    string `gorm:"size:128;not null" json:"name"`
	Slug    string `gorm:"size:128;uniqueIndex;not null" json:"slug"`
	Token   string `gorm:"size:128;not null" json:"token"`
	Enabled bool   `gorm:"default:true" json:"enabled"`

	Preset string `gorm:"size:32;default:'proxy_sub'" json:"preset"`
	Mode   string `gorm:"size:32;default:'managed_local'" json:"mode"`

	UpstreamURL        string `gorm:"type:text;not null" json:"upstream_url"`
	UpstreamUA         string `gorm:"size:255" json:"upstream_ua"`
	CustomReqHeaders   string `gorm:"type:text" json:"custom_req_headers"`
	ProxyURL           string `gorm:"size:512" json:"proxy_url"`
	InsecureSkipVerify bool   `gorm:"default:false" json:"insecure_skip_verify"`
	TimeoutSec         int    `gorm:"default:20" json:"timeout_sec"`

	RawVFSPath    string `gorm:"size:512" json:"raw_vfs_path"`
	ActiveVFSPath string `gorm:"size:512" json:"active_vfs_path"`

	PassHeaders       string `gorm:"type:text" json:"pass_headers"`
	StaticRespHeaders string `gorm:"type:text" json:"static_resp_headers"`
	OutputFilename    string `gorm:"size:255" json:"output_filename"`
	OutputContentType string `gorm:"size:128" json:"output_content_type"`

	ValidateYAML      bool `gorm:"default:false" json:"validate_yaml"`
	HeaderCacheTTLSec int  `gorm:"default:300" json:"header_cache_ttl_sec"`
	CheckIntervalMin  int  `gorm:"default:0" json:"check_interval_min"`

	BaselineHash       string     `gorm:"size:64" json:"baseline_hash"`
	LatestUpstreamHash string     `gorm:"size:64" json:"latest_upstream_hash"`
	UpstreamChanged    bool       `gorm:"default:false" json:"upstream_changed"`
	UpstreamChangedAt  *time.Time `json:"upstream_changed_at"`
	LastCheckAt        *time.Time `json:"last_check_at"`
	LastCheckError     string     `gorm:"type:text" json:"last_check_error"`

	LastActiveHash    string     `gorm:"size:64" json:"last_active_hash"`
	LastActiveModTime *time.Time `json:"last_active_mod_time"`

	CachedHeadersJSON string     `gorm:"type:text" json:"cached_headers_json"`
	CachedHeadersAt   *time.Time `json:"cached_headers_at"`
}
