package handles

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/sub"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

//go:embed sub_ui.html
var subAdminUIHTML []byte

// SubAdminUI serves the built-in self-contained admin UI page for remote file hosting rules.
func SubAdminUI(c *gin.Context) {
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/html; charset=utf-8", subAdminUIHTML)
}

// ServeSub serves the fixed public subscription/file endpoint: GET/HEAD /@sub/:slug?token=...
func ServeSub(c *gin.Context) {
	slug := strings.TrimSpace(c.Param("slug"))
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		token = strings.TrimSpace(c.Query("key"))
	}
	if token == "" {
		token = strings.TrimSpace(c.GetHeader("X-Sub-Token"))
	}
	forceRefresh := c.Query("refresh") == "1"

	res, status, err := sub.Default().ServeSubscription(
		c.Request.Context(),
		slug,
		token,
		c.GetHeader("User-Agent"),
		forceRefresh,
	)
	if err != nil {
		c.Header("Cache-Control", "no-store")
		c.String(status, err.Error())
		return
	}

	c.Header("Cache-Control", "no-store")
	for k, v := range res.Headers {
		if v == "" || strings.EqualFold(k, "content-type") {
			continue
		}
		c.Header(k, v)
	}
	if res.ContentType != "" {
		c.Header("Content-Type", res.ContentType)
	}
	c.Header("Content-Length", strconv.Itoa(len(res.Body)))
	if c.Request.Method == http.MethodHead {
		c.Status(status)
		return
	}
	c.Data(status, res.ContentType, res.Body)
}

func ListSubPresets(c *gin.Context) {
	common.SuccessResp(c, sub.ListPresets())
}

func ListSubRules(c *gin.Context) {
	rules, err := db.ListSubRules()
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	svc := sub.Default()
	views := make([]sub.RuleStatusView, 0, len(rules))
	for i := range rules {
		views = append(views, svc.BuildStatusView(c.Request.Context(), &rules[i]))
	}
	common.SuccessResp(c, views)
}

func GetSubRule(c *gin.Context) {
	id, err := parseSubRuleIDQuery(c)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	rule, err := db.GetSubRuleByID(id)
	if err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = 404
		}
		common.ErrorResp(c, err, code)
		return
	}
	common.SuccessResp(c, sub.Default().BuildStatusView(c.Request.Context(), rule))
}

type subRuleInput struct {
	ID                 uint   `json:"id"`
	Name               string `json:"name"`
	Slug               string `json:"slug"`
	Token              string `json:"token"`
	Enabled            *bool  `json:"enabled"`
	Preset             string `json:"preset"`
	Mode               string `json:"mode"`
	UpstreamURL        string `json:"upstream_url"`
	UpstreamUA         string `json:"upstream_ua"`
	CustomReqHeaders   string `json:"custom_req_headers"`
	ProxyURL           string `json:"proxy_url"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	TimeoutSec         int    `json:"timeout_sec"`
	RawVFSPath         string `json:"raw_vfs_path"`
	ActiveVFSPath      string `json:"active_vfs_path"`
	PassHeaders        string `json:"pass_headers"`
	StaticRespHeaders  string `json:"static_resp_headers"`
	OutputFilename     string `json:"output_filename"`
	OutputContentType  string `json:"output_content_type"`
	ValidateYAML       *bool  `json:"validate_yaml"`
	HeaderCacheTTLSec  *int   `json:"header_cache_ttl_sec"`
	CheckIntervalMin   *int   `json:"check_interval_min"`
}

func validateSubRuleInput(in *subRuleInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Slug = strings.TrimSpace(in.Slug)
	in.Token = strings.TrimSpace(in.Token)
	in.UpstreamURL = strings.TrimSpace(in.UpstreamURL)
	in.ProxyURL = strings.TrimSpace(in.ProxyURL)
	in.RawVFSPath = strings.TrimSpace(in.RawVFSPath)
	in.ActiveVFSPath = strings.TrimSpace(in.ActiveVFSPath)
	in.CustomReqHeaders = strings.TrimSpace(in.CustomReqHeaders)
	in.StaticRespHeaders = strings.TrimSpace(in.StaticRespHeaders)

	if in.Name == "" {
		return errors.New("规则名称不能为空")
	}
	if err := sub.ValidateSlug(in.Slug); err != nil {
		return err
	}
	u, err := url.Parse(in.UpstreamURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("上游源头链接必须为有效的 http/https URL")
	}
	if in.ProxyURL != "" {
		pu, pErr := url.Parse(in.ProxyURL)
		if pErr != nil || pu.Host == "" {
			return errors.New("代理地址格式无效")
		}
		switch strings.ToLower(pu.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return errors.New("代理协议仅支持 http / https / socks5 / socks5h")
		}
	}
	if in.CustomReqHeaders != "" {
		var m map[string]string
		if err := json.Unmarshal([]byte(in.CustomReqHeaders), &m); err != nil {
			return errors.New("自定义请求头必须是合法的 JSON 对象（例如 {\"X-Key\":\"val\"}）")
		}
	}
	if in.StaticRespHeaders != "" {
		var m map[string]string
		if err := json.Unmarshal([]byte(in.StaticRespHeaders), &m); err != nil {
			return errors.New("固定附加响应头必须是合法的 JSON 对象")
		}
	}
	if in.Mode != "" && in.Mode != model.SubModeManagedLocal && in.Mode != model.SubModeLiveProxy {
		return errors.New("模式仅支持 managed_local 或 live_proxy")
	}
	if in.RawVFSPath != "" {
		in.RawVFSPath = utils.FixAndCleanPath(in.RawVFSPath)
		if in.RawVFSPath == "/" {
			return errors.New("源头原版路径不能为根目录 /")
		}
	}
	if in.ActiveVFSPath != "" {
		in.ActiveVFSPath = utils.FixAndCleanPath(in.ActiveVFSPath)
		if in.ActiveVFSPath == "/" {
			return errors.New("生效文件路径不能为根目录 /")
		}
	}
	if in.RawVFSPath != "" && in.ActiveVFSPath != "" && in.RawVFSPath == in.ActiveVFSPath {
		return errors.New("源头原版路径和生效文件路径不能相同，避免拉取上游时覆盖你的修改")
	}
	return nil
}

func CreateSubRule(c *gin.Context) {
	var in subRuleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		common.ErrorStrResp(c, "请求参数无效: "+err.Error(), 400)
		return
	}
	if err := validateSubRuleInput(&in); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if in.Token == "" {
		in.Token = sub.GenerateToken()
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	rule := &model.SubRule{
		Name:               in.Name,
		Slug:               in.Slug,
		Token:              in.Token,
		Enabled:            enabled,
		Preset:             in.Preset,
		Mode:               in.Mode,
		UpstreamURL:        in.UpstreamURL,
		UpstreamUA:         strings.TrimSpace(in.UpstreamUA),
		CustomReqHeaders:   in.CustomReqHeaders,
		ProxyURL:           in.ProxyURL,
		InsecureSkipVerify: in.InsecureSkipVerify,
		TimeoutSec:         in.TimeoutSec,
		RawVFSPath:         in.RawVFSPath,
		ActiveVFSPath:      in.ActiveVFSPath,
		PassHeaders:        strings.TrimSpace(in.PassHeaders),
		StaticRespHeaders:  in.StaticRespHeaders,
		OutputFilename:     strings.TrimSpace(in.OutputFilename),
		OutputContentType:  strings.TrimSpace(in.OutputContentType),
	}
	sub.ApplyPresetDefaults(rule)
	if in.ValidateYAML != nil {
		rule.ValidateYAML = *in.ValidateYAML
	} else {
		rule.ValidateYAML = sub.GetPreset(rule.Preset).DefaultValidateYAML
	}
	if in.HeaderCacheTTLSec != nil {
		rule.HeaderCacheTTLSec = *in.HeaderCacheTTLSec
	} else {
		rule.HeaderCacheTTLSec = 300
	}
	if in.CheckIntervalMin != nil {
		rule.CheckIntervalMin = *in.CheckIntervalMin
	}
	if rule.Mode == model.SubModeManagedLocal && rule.ActiveVFSPath == "" {
		common.ErrorStrResp(c, "本地托管模式下必须填写生效文件路径 (active_vfs_path)", 400)
		return
	}
	if err := db.CreateSubRule(rule); err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, sub.Default().BuildStatusView(c.Request.Context(), rule))
}

func UpdateSubRule(c *gin.Context) {
	var in subRuleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		common.ErrorStrResp(c, "请求参数无效: "+err.Error(), 400)
		return
	}
	if in.ID == 0 {
		common.ErrorStrResp(c, "缺少规则 ID", 400)
		return
	}
	rule, err := db.GetSubRuleByID(in.ID)
	if err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = 404
		}
		common.ErrorResp(c, err, code)
		return
	}
	if err := validateSubRuleInput(&in); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	rule.Name = in.Name
	rule.Slug = in.Slug
	if in.Token != "" {
		rule.Token = in.Token
	}
	if in.Enabled != nil {
		rule.Enabled = *in.Enabled
	}
	if in.Preset != "" {
		rule.Preset = in.Preset
	}
	if in.Mode != "" {
		rule.Mode = in.Mode
	}
	rule.UpstreamURL = in.UpstreamURL
	rule.UpstreamUA = strings.TrimSpace(in.UpstreamUA)
	rule.CustomReqHeaders = in.CustomReqHeaders
	rule.ProxyURL = in.ProxyURL
	rule.InsecureSkipVerify = in.InsecureSkipVerify
	if in.TimeoutSec > 0 {
		rule.TimeoutSec = in.TimeoutSec
	}
	rule.RawVFSPath = in.RawVFSPath
	rule.ActiveVFSPath = in.ActiveVFSPath
	rule.PassHeaders = strings.TrimSpace(in.PassHeaders)
	rule.StaticRespHeaders = in.StaticRespHeaders
	rule.OutputFilename = strings.TrimSpace(in.OutputFilename)
	rule.OutputContentType = strings.TrimSpace(in.OutputContentType)
	if in.ValidateYAML != nil {
		rule.ValidateYAML = *in.ValidateYAML
	}
	if in.HeaderCacheTTLSec != nil {
		rule.HeaderCacheTTLSec = *in.HeaderCacheTTLSec
	}
	if in.CheckIntervalMin != nil {
		rule.CheckIntervalMin = *in.CheckIntervalMin
	}
	sub.ApplyPresetDefaults(rule)
	if rule.Mode == model.SubModeManagedLocal && rule.ActiveVFSPath == "" {
		common.ErrorStrResp(c, "本地托管模式下必须填写生效文件路径 (active_vfs_path)", 400)
		return
	}
	if err := db.UpdateSubRule(rule); err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, sub.Default().BuildStatusView(c.Request.Context(), rule))
}

type subIDReq struct {
	ID        uint `json:"id"`
	ForceSave bool `json:"force_save"`
}

func DeleteSubRule(c *gin.Context) {
	var req subIDReq
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		if id, qErr := parseSubRuleIDQuery(c); qErr == nil {
			req.ID = id
		} else {
			common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
			return
		}
	}
	if err := db.DeleteSubRule(req.ID); err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	_ = sub.Default().RemoveSnapshots(req.ID)
	common.SuccessResp(c)
}

func CheckSubRule(c *gin.Context) {
	var req subIDReq
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
		return
	}
	res, err := sub.Default().CheckUpstream(c.Request.Context(), req.ID, req.ForceSave)
	if err != nil {
		common.ErrorResp(c, err, 502)
		return
	}
	common.SuccessResp(c, res)
}

func AckSubRule(c *gin.Context) {
	var req subIDReq
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
		return
	}
	rule, err := sub.Default().AckUpstreamChange(c.Request.Context(), req.ID)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, sub.Default().BuildStatusView(c.Request.Context(), rule))
}

func DiffSubRule(c *gin.Context) {
	id, err := parseSubRuleIDQuery(c)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	diff, err := sub.Default().GetDiff(c.Request.Context(), id)
	if err != nil {
		common.ErrorResp(c, err, 404)
		return
	}
	common.SuccessResp(c, diff)
}

func DownloadSubRaw(c *gin.Context) {
	id, err := parseSubRuleIDQuery(c)
	if err != nil {
		common.ErrorPage(c, err, 400)
		return
	}
	data, filename, err := sub.Default().GetRawBytes(c.Request.Context(), id)
	if err != nil {
		common.ErrorPage(c, err, 404)
		return
	}
	c.Header("Content-Disposition", utils.GenerateContentDisposition(filename))
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/octet-stream", data)
}

type uploadActiveJSONReq struct {
	ID      uint   `json:"id"`
	Content string `json:"content"`
}

func UploadSubActive(c *gin.Context) {
	var id uint
	var data []byte

	ct := c.GetHeader("Content-Type")
	if strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		parsedID, err := parseSubRuleIDQuery(c)
		if err != nil {
			formID := c.PostForm("id")
			v, pErr := strconv.ParseUint(strings.TrimSpace(formID), 10, 64)
			if pErr != nil || v == 0 {
				common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
				return
			}
			parsedID = uint(v)
		}
		id = parsedID
		fh, err := c.FormFile("file")
		if err != nil {
			common.ErrorStrResp(c, "未找到上传文件 (file 字段)", 400)
			return
		}
		if fh.Size > sub.MaxSubFileBytes {
			common.ErrorStrResp(c, "文件大小超过 20MB 上限", 400)
			return
		}
		f, err := fh.Open()
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, sub.MaxSubFileBytes+1))
		if err != nil {
			common.ErrorResp(c, err, 500)
			return
		}
		if int64(len(data)) > sub.MaxSubFileBytes {
			common.ErrorStrResp(c, "文件大小超过 20MB 上限", 400)
			return
		}
	} else {
		var req uploadActiveJSONReq
		if err := c.ShouldBindJSON(&req); err != nil {
			common.ErrorStrResp(c, "请求参数无效: "+err.Error(), 400)
			return
		}
		if req.ID == 0 {
			common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
			return
		}
		id = req.ID
		data = []byte(req.Content)
	}

	rule, err := sub.Default().UploadActive(c.Request.Context(), id, data)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	common.SuccessResp(c, sub.Default().BuildStatusView(c.Request.Context(), rule))
}

func ValidateSubActive(c *gin.Context) {
	var req subIDReq
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		common.ErrorStrResp(c, "缺少有效的规则 ID", 400)
		return
	}
	res, err := sub.Default().ValidateActive(c.Request.Context(), req.ID)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	common.SuccessResp(c, res)
}

func parseSubRuleIDQuery(c *gin.Context) (uint, error) {
	raw := strings.TrimSpace(c.Query("id"))
	if raw == "" {
		return 0, errors.New("缺少参数 id")
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || v == 0 {
		return 0, errors.New("无效的参数 id")
	}
	return uint(v), nil
}
