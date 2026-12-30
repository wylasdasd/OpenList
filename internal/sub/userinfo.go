package sub

import (
	"strconv"
	"strings"
	"time"
)

type SubscriptionUserinfo struct {
	Raw         string     `json:"raw"`
	Upload      int64      `json:"upload"`
	Download    int64      `json:"download"`
	Total       int64      `json:"total"`
	Expire      int64      `json:"expire"`
	HasUpload   bool       `json:"has_upload"`
	HasDownload bool       `json:"has_download"`
	HasTotal    bool       `json:"has_total"`
	HasExpire   bool       `json:"has_expire"`
	Used        int64      `json:"used"`
	Remaining   int64      `json:"remaining"`
	UsedPercent float64    `json:"used_percent"`
	ExpireTime  *time.Time `json:"expire_time,omitempty"`
}

// ParseSubscriptionUserinfo parses standard subscription-userinfo headers:
// "upload=123; download=456; total=789; expire=1735689600"
func ParseSubscriptionUserinfo(raw string) *SubscriptionUserinfo {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	info := &SubscriptionUserinfo{Raw: raw}
	matched := false
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		valStr := strings.TrimSpace(v)
		val, err := parseFlexibleInt64(valStr)
		if err != nil {
			continue
		}
		switch key {
		case "upload":
			info.Upload = val
			info.HasUpload = true
			matched = true
		case "download":
			info.Download = val
			info.HasDownload = true
			matched = true
		case "total":
			info.Total = val
			info.HasTotal = true
			matched = true
		case "expire":
			info.Expire = val
			info.HasExpire = true
			matched = true
			if val > 0 {
				t := time.Unix(val, 0).UTC()
				info.ExpireTime = &t
			}
		}
	}
	if !matched {
		return info
	}
	info.Used = info.Upload + info.Download
	if info.HasTotal && info.Total > 0 {
		rem := info.Total - info.Used
		if rem < 0 {
			rem = 0
		}
		info.Remaining = rem
		pct := float64(info.Used) / float64(info.Total) * 100
		if pct > 100 {
			pct = 100
		}
		if pct < 0 {
			pct = 0
		}
		info.UsedPercent = pct
	}
	return info
}

func parseFlexibleInt64(s string) (int64, error) {
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}
