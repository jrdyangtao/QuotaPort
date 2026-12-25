package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	cpaPlatform = "cpa"
	subPlatform = "sub"
)

func platform(s string) string {
	if s == "" {
		return subPlatform
	}
	return s
}

type cpaRoutes struct{ version, list, call string }

var routes = []cpaRoutes{
	{"v8", "/v8/management/credentials", "/v8/management/requests/api-call"},
	{"v0", "/v0/management/auth-files", "/v0/management/api-call"},
}

// These references never cross the native bridge or enter the preferences file.
type cpaRef struct {
	index, name, workspace string
	writable               bool
}

func (ref cpaRef) id() int64 {
	// Keep IDs stable across order changes and exact in JavaScript.
	b := sha256.Sum256([]byte(ref.index + "\x00" + ref.name + "\x00" + ref.workspace))
	return 1 + int64(binary.BigEndian.Uint64(b[:])>>12)
}

var errRoute = errors.New("未找到 CPA 管理接口，请检查地址、管理密钥配置与反向代理")
var errLimited = errors.New("429 · 站点限流，已延长刷新间隔")

func (api *API) cpaRequest(ctx context.Context, method, endpoint string, payload Fields) (Fields, error) {
	if api.limited.Load() {
		return nil, errLimited
	}
	var body io.Reader
	if payload != nil {
		b, e := json.Marshal(payload)
		if e != nil {
			return nil, errors.New("无法生成管理请求")
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, api.root+endpoint, body)
	if e != nil {
		return nil, errors.New("CPA 站点地址无效")
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+api.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", clientUserAgent())
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, e := api.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, errors.New("查询已取消或超时")
		}
		if strings.Contains(e.Error(), "certificate") {
			return nil, errors.New("CPA 站点 HTTPS 证书验证失败")
		}
		return nil, errors.New("CPA 连接失败，请检查地址、网络和超时设置")
	}
	defer res.Body.Close()
	if endpoint == verifyCPAPath && res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("CPA v8 定向自检 HTTP %d · 请检查版本、测试权限和上游授权，不会改用其他接口", res.StatusCode)
	}
	switch res.StatusCode {
	case 404, 405:
		return nil, errRoute
	case 401:
		return nil, errors.New("401 · 请使用 CPA 管理密钥")
	case 403:
		return nil, errors.New("403 · 请检查 CPA 远程管理权限与来源限制")
	case 429:
		api.limited.Store(true)
		return nil, errLimited
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("CPA 管理接口返回 HTTP %d", res.StatusCode)
	}
	if method == http.MethodGet && strings.Contains(res.Header.Get("Content-Type"), "text/html") {
		return nil, errRoute
	}
	if method == http.MethodPatch && res.StatusCode == http.StatusNoContent {
		return Fields{}, nil
	}
	var reader io.Reader = io.LimitReader(res.Body, 16<<20)
	if api.strictList && method == http.MethodGet && endpoint == api.routes.list {
		// A truncated list or duplicate JSON key could hide a conflicting index.
		raw, e := readLimitedProbeBody(res, 16<<20)
		if e != nil {
			return nil, e
		}
		if !uniqueJSON(raw) {
			return nil, errAccountChanged
		}
		reader = bytes.NewReader(raw)
	}
	dec := json.NewDecoder(reader)
	dec.UseNumber()
	var out Fields
	if dec.Decode(&out) != nil || out == nil {
		return nil, errors.New("CPA 管理接口响应无效")
	}
	return out, nil
}

// Probe only the read endpoint. Never retry a write against a different version.
func (api *API) cpaFiles(ctx context.Context) ([]Fields, error) {
	start := time.Now()
	candidates := routes
	if api.routes.version != "" {
		candidates = []cpaRoutes{api.routes}
	}
	for _, rt := range candidates {
		raw, e := api.cpaRequest(ctx, http.MethodGet, rt.list, nil)
		if errors.Is(e, errRoute) {
			continue
		}
		if e != nil {
			return nil, e
		}
		entries, ok := raw["files"].([]any)
		if !ok {
			return nil, errors.New("CPA 未返回有效的账号列表")
		}
		api.routes = rt
		api.latencyMS = max(1, time.Since(start).Milliseconds())
		result := make([]Fields, 0, len(entries))
		names, indices := map[string]int{}, map[string]int{}
		for _, ent := range entries {
			m, _ := ent.(map[string]any)
			a := Fields(m)
			if api.strictList && (a == nil || a.str("authIndex") != "" && a.str("authIndex") != a.str("auth_index")) {
				return nil, errAccountChanged
			}
			names[strings.ToLower(a.str("name"))]++
			indices[first(a.str("auth_index"), a.str("authIndex"))]++
			provider := strings.ToLower(first(a.str("provider"), a.str("type")))
			typ := strings.ToLower(a.str("account_type"))
			if provider != "codex" || typ == "api_key" || typ == "api-key" || typ == "apikey" {
				continue
			}
			result = append(result, a)
		}
		seen := map[int64]bool{}
		for _, a := range result {
			ref := fileRef(a)
			if seen[ref.id()] {
				return nil, errors.New("CPA 账号标识冲突，请检查重复凭据")
			}
			seen[ref.id()] = true
			a["_unique"] = names[strings.ToLower(ref.name)] == 1 && indices[ref.index] == 1
		}
		return result, nil
	}
	return nil, errRoute
}
func fileRef(a Fields) cpaRef {
	index, name := first(a.str("auth_index"), a.str("authIndex")), a.str("name")
	workspace := first(a.obj("id_token").str("chatgpt_account_id"), a.str("chatgpt_account_id"))
	_, known := a["disabled"].(bool)
	return cpaRef{index: index, name: name, workspace: workspace, writable: a.flag("_unique") && known && index != "" && name != "" && !a.flag("runtime_only")}
}

// The CPA server supplies the OAuth token locally. The app does not accept
// arbitrary destinations, request methods or forwarded headers from WebKit.
type cpaQuery int

const (
	usageQuery cpaQuery = iota
	subscriptionQuery
	cardsQuery
)

func (api *API) query(ctx context.Context, ref cpaRef, kind cpaQuery) (Fields, error) {
	if ref.index == "" {
		return nil, errors.New("CPA 未提供账号索引，无法读取额度")
	}
	const base = "https://chatgpt.com/backend-api/"
	headers, err := codexHeaders(ref)
	if err != nil {
		return nil, err
	}
	var target string
	switch kind {
	case usageQuery:
		target = base + "wham/usage"
	case subscriptionQuery:
		target = base + "subscriptions?account_id=" + url.QueryEscape(ref.workspace)
	case cardsQuery:
		target = base + "wham/rate-limit-reset-credits"
		headers["OpenAI-Beta"] = "codex-1"
		headers["Originator"] = "Codex Desktop"
	default:
		return nil, errors.New("不支持的 CPA 查询")
	}
	result, e := api.cpaRequest(ctx, http.MethodPost, api.routes.call, Fields{"auth_index": ref.index, "method": "GET", "url": target, "header": headers})
	if e != nil {
		return nil, e
	}
	code, _ := result.num("status_code")
	if code == 0 {
		code, _ = result.num("statusCode")
	}
	switch int(code) {
	case 429:
		api.limited.Store(true)
		return nil, errLimited
	case 401:
		return nil, errors.New("401 · ChatGPT 授权失效，请在 CPA 中检查登录状态")
	case 403:
		return nil, errors.New("403 · ChatGPT 拒绝额度查询，请检查账号权限")
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("上游查询失败 · HTTP %d", int(code))
	}
	if m := result.obj("body"); m != nil {
		return m, nil
	}
	var m Fields
	dec := json.NewDecoder(strings.NewReader(result.str("body")))
	dec.UseNumber()
	if dec.Decode(&m) != nil || m == nil {
		return nil, errors.New("上游未返回有效数据")
	}
	return m, nil
}

func cpaStatus(a Fields) string {
	if a.flag("disabled") || a.str("status") == "disabled" {
		return "disabled"
	}
	if a.obj("quota").flag("exceeded") {
		return "rate_limited"
	}
	switch a.str("status") {
	case "expired", "error", "inactive", "paused":
		return a.str("status")
	}
	if a.flag("unavailable") {
		return "unavailable"
	}
	return "active"
}

// A provider's raw status text can contain request details. Translate only
// recognized conditions and discard the rest.
func cpaReason(a Fields) string {
	status := cpaStatus(a)
	if status == "disabled" {
		return "此账号已在 CPA 中停用"
	}
	msg := strings.ToLower(a.str("status_message"))
	switch {
	case strings.Contains(msg, "401"), strings.Contains(msg, "expired_token"), strings.Contains(msg, "invalid_grant"):
		return "授权已失效，请在 CPA 中检查登录状态"
	case strings.Contains(msg, "403"):
		return "上游拒绝访问，请检查账号权限"
	case strings.Contains(msg, "429"), status == "rate_limited":
		return "触发上游限流，等待恢复"
	case strings.Contains(msg, "timeout"):
		return "上游请求超时"
	case status == "unavailable":
		return "CPA 暂时无法调度此账号"
	case status == "error":
		return "CPA 报告账号异常，请在管理面板查看详情"
	}
	return ""
}
func (api *API) cpaRow(ctx context.Context, a Fields) Row {
	ref := fileRef(a)
	display := first(a.str("email"), a.str("label"), strings.TrimSuffix(path.Base(ref.name), ".json"))
	claims := a.obj("id_token")
	q, e := api.query(ctx, ref, usageQuery)
	now := time.Now().Unix()
	issue := ""
	if e != nil {
		issue = e.Error()
	}
	if id := q.str("account_id"); id != "" && ref.workspace != "" && id != ref.workspace {
		issue = "返回的工作区与 CPA 账号不一致"
		q = nil
	}
	r := readRow(Fields{"name": display, "plan_type": first(claims.str("plan_type"), a.str("plan_type")), "status": cpaStatus(a)}, q, issue, now)
	r.ID = ref.id()
	r.remote = ref
	r.Reason = cpaReason(a)
	r.Retry = stamp(a.str("next_retry_after"))
	r.Disabled = r.Status == "disabled"
	r.Excluded = r.Disabled || r.Status == "inactive" || r.Status == "expired"
	r.Ends = max(0, firstDate(q, claims, a))
	r.Renew = dateField([]Fields{q, claims, a}, renewKeys...)
	if r.identity == "" && q.str("user_id") != "" && ref.workspace != "" {
		r.identity = ref.workspace + "\x00" + q.str("user_id")
	}
	if r.Problem != "" {
		return r
	}
	r.Cards = cards(q.obj("rate_limit_reset_credits"), false, now)
	// Optional data must not invalidate successful usage windows.
	optional := func(kind cpaQuery) Fields {
		child, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		data, _ := api.query(child, ref, kind)
		return data
	}
	if ref.workspace != "" {
		if sub := optional(subscriptionQuery); sub != nil {
			if t := firstDate(sub); t > 0 {
				r.Ends = t
			}
			if t := dateField([]Fields{sub}, renewKeys...); t > 0 {
				r.Renew = t
			}
		}
	}
	details := optional(cardsQuery)
	r.creditIDs = selectableCredits(details, now)
	if cards := cards(details, false, now); cards != nil {
		r.Cards = cards
	}
	return r
}
func firstDate(m ...Fields) int64 {
	return dateField(m, "active_until", "chatgpt_subscription_active_until", "subscription_expires_at", "subscription_end_at", "current_period_end")
}

func (api *API) readSite(ctx context.Context, kind string, progress func(int, int)) ([]Row, error) {
	if kind != cpaPlatform {
		return api.read(ctx, progress)
	}
	defer api.http.CloseIdleConnections()
	list, e := api.cpaFiles(ctx)
	if e != nil {
		return nil, e
	}
	return fetchRows(ctx, list, 3, api.cpaRow, progress)
}

func (api *API) testCPA(ctx context.Context) (string, error) {
	list, e := api.cpaFiles(ctx)
	if e != nil {
		return "", e
	}
	checked := ""
	if len(list) > 0 {
		sample := list[0]
		for _, item := range list {
			if cpaStatus(item) == "active" && fileRef(item).index != "" {
				sample = item
				break
			}
		}
		data, e := api.query(ctx, fileRef(sample), usageQuery)
		if e != nil {
			return "", fmt.Errorf("列表可读，抽查账号失败 · %w", e)
		}
		if readRow(nil, data, "", time.Now().Unix()).Problem != "" {
			return "", errors.New("列表可读，抽查账号未返回 5h 或 7d 窗口")
		}
		checked = " · 额度可读"
	}
	return fmt.Sprintf("CPA %s · %d 个 Codex 账号 · 延迟 %d ms%s", api.routes.version, len(list), api.latencyMS, checked), nil
}

func codexHeaders(ref cpaRef) (Fields, error) {
	headers := Fields{"Authorization": "Bearer $TOKEN$", "Accept": "application/json", "Content-Type": "application/json", "User-Agent": clientUserAgent() + " (macOS arm64)"}
	if ref.workspace != "" {
		if strings.ContainsAny(ref.workspace, "\r\n$") {
			return nil, errors.New("工作区信息无效")
		}
		headers["Chatgpt-Account-Id"] = ref.workspace
	}
	return headers, nil
}
