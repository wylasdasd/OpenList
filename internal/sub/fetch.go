package sub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdnet "net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"golang.org/x/net/proxy"
)

// Hop-by-hop and body-dependent headers must never be copied from upstream responses.
var blockedRespHeaders = map[string]struct{}{
	"content-length":      {},
	"content-encoding":    {},
	"transfer-encoding":   {},
	"etag":                {},
	"set-cookie":          {},
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"upgrade":             {},
}

type UpstreamResponse struct {
	StatusCode int
	Body       []byte
	Headers    map[string]string
}

func safeLogURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func buildTransport(proxyRaw string, insecureSkipVerify bool) (*http.Transport, error) {
	dialer := &stdnet.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: insecureSkipVerify,
		},
	}

	proxyRaw = strings.TrimSpace(proxyRaw)
	if proxyRaw == "" && conf.Conf != nil {
		proxyRaw = strings.TrimSpace(conf.Conf.ProxyAddress)
	}
	if proxyRaw == "" {
		return tr, nil
	}
	u, err := url.Parse(proxyRaw)
	if err != nil {
		return nil, fmt.Errorf("无效的代理地址: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(u)
	case "socks5", "socks5h":
		sd, err := proxy.FromURL(u, dialer)
		if err != nil {
			return nil, fmt.Errorf("SOCKS5 代理配置错误: %w", err)
		}
		if ctxDialer, ok := sd.(proxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(_ context.Context, network, addr string) (stdnet.Conn, error) {
				return sd.Dial(network, addr)
			}
		}
	default:
		return nil, fmt.Errorf("不支持的代理协议: %s", u.Scheme)
	}
	return tr, nil
}

func parseJSONStringMap(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

// FetchUpstream fetches the upstream URL with configured UA, headers, proxy, and timeout.
// It intentionally does NOT set Accept-Encoding so Go transparently decompresses gzip bodies.
func FetchUpstream(ctx context.Context, rule *model.SubRule, clientUA string) (*UpstreamResponse, error) {
	if rule == nil || strings.TrimSpace(rule.UpstreamURL) == "" {
		return nil, errors.New("上游源头链接为空")
	}
	parsed, err := url.Parse(strings.TrimSpace(rule.UpstreamURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("上游源头链接必须为有效的 http/https URL")
	}

	timeoutSec := rule.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	if timeoutSec < 3 {
		timeoutSec = 3
	}
	if timeoutSec > 120 {
		timeoutSec = 120
	}

	tr, err := buildTransport(rule.ProxyURL, rule.InsecureSkipVerify)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   time.Duration(timeoutSec) * time.Second,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("构建上游请求失败 (%s): %w", safeLogURL(rule.UpstreamURL), err)
	}

	ua := strings.TrimSpace(rule.UpstreamUA)
	if ua == "" {
		ua = strings.TrimSpace(clientUA)
	}
	if ua == "" {
		ua = GetPreset(rule.Preset).DefaultUA
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}

	for k, v := range parseJSONStringMap(rule.CustomReqHeaders) {
		k = strings.TrimSpace(k)
		if k == "" || strings.EqualFold(k, "accept-encoding") {
			continue
		}
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求上游失败 (%s): %w", safeLogURL(rule.UpstreamURL), sanitizeURLErr(err, rule.UpstreamURL))
	}
	defer resp.Body.Close()

	body, err := readAllWithLimit(resp.Body, MaxSubFileBytes)
	if err != nil {
		return nil, fmt.Errorf("读取上游响应失败 (%s): %w", safeLogURL(rule.UpstreamURL), err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("上游返回 HTTP %d (%s)", resp.StatusCode, safeLogURL(rule.UpstreamURL))
	}

	passList := ParsePassHeaders(rule.PassHeaders)
	extracted := make(map[string]string, len(passList))
	for _, h := range passList {
		if _, blocked := blockedRespHeaders[h]; blocked {
			continue
		}
		if val := resp.Header.Get(h); val != "" {
			extracted[h] = val
		}
	}

	return &UpstreamResponse{
		StatusCode: resp.StatusCode,
		Body:       body,
		Headers:    extracted,
	}, nil
}

func sanitizeURLErr(err error, rawURL string) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	if rawURL != "" && strings.Contains(err.Error(), rawURL) {
		return errors.New(strings.ReplaceAll(err.Error(), rawURL, safeLogURL(rawURL)))
	}
	return err
}
