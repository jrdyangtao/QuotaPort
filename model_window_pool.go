package main

// Maintenance windows never use the dashboard's filtered/sorted rows to infer
// isolation. A membership query precedes consent and is repeated on execution.
import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	errPool      = errors.New("调度池成员、权限、状态或回退证据不完整；请检查普通分组、版本与路由")
	errDrift     = errors.New("成员、调度或管理员版本已变化；已停止，未覆盖冲突，请重新预检")
	errActive    = errors.New("存在在途请求或无法确认流量已排空，请先暂停业务入口")
	errWindowKey = errors.New("临时 Key 所有权、分组、额度、到期或撤销未获确认；请检查用户令牌及权限")
	errPending   = errors.New("仍有待恢复项：禁止继续检测。请检查网络、权限和管理员变更，使用紧急恢复；冲突项需人工核对")
	errJournal   = errors.New("无法安全保存或读取加密恢复记录，已阻止调度操作")
)

type windowOptions struct {
	Quick                                              *quickOptions `json:",omitempty"`
	Times                                              auditLimits
	API                                                string
	Concurrency                                        int
	Pelican, DrawConsent                               bool
	Embedded                                           embeddedOptions `json:",omitempty"`
	Engine, Address, Preset, Scope, UserToken          string
	Group                                              int64
	Quota                                              float64
	Limit                                              int
	Sections                                           []string
	Drained, Billing, Transfer, Metadata, GuardConsent bool
}

type poolMember struct {
	ID                                                int64
	Mark, Name, Index, File, Version, Revision, State string
	Eligible, Off, Relevant                           bool
	Active                                            int
	Success, Failed                                   int64
}
type windowPool map[string]poolMember

// Stable marks include site + origin and immutable upstream references. An
// administrator changing a name, type, owner or group invalidates consent.
func (p windowPool) scope() string {
	shape := map[string]any{}
	for k, m := range p {
		shape[k] = []any{m.ID, m.Eligible, m.Off, m.Relevant, m.State, m.Version}
	}
	return identity(shape)
}
func (p windowPool) order() []string {
	var out []string
	for k, m := range p {
		if m.Eligible {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

type windowConn struct {
	usageRead                   time.Duration
	isolation                   time.Duration
	restoring                   bool // relax target eligibility only; never relax identity/write ownership
	Site                        Site
	Version, Admin, User, Model string
	Group                       int64
}

func (w windowConn) cpa() bool { return w.Site.Platform == cpaPlatform }
func (w windowConn) route() string {
	for _, r := range routes {
		if r.version == w.Version {
			return r.list
		}
	}
	return ""
}
func (w windowConn) snapshot() probeSite {
	return probeSite{site: w.Site, key: w.Admin, version: w.Version}
}

// Do not return provider response bodies, URLs or raw client errors to callers.
type windowHTTPError int

func (e windowHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d · 请核对服务版本、路径与权限；禁止跳转", int(e))
}

var sendWindow = sendProbe

func windowJSON(ctx context.Context, client *http.Client, method, endpoint string, headers http.Header, body any, code int, out any) error {
	return boundedJSON(ctx, client, method, endpoint, headers, body, code, out, 15*time.Second)
}
func boundedJSON(ctx context.Context, client *http.Client, method, endpoint string, headers http.Header, body any, code int, out any, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var buf bytes.Buffer
	if body != nil {
		if json.NewEncoder(&buf).Encode(body) != nil {
			return errPool
		}
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, &buf)
	if e != nil {
		return errAddress
	}
	req.GetBody = nil
	for k, v := range headers {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	if strings.Contains(req.URL.Path, "/api/v1/admin/") && headers.Get("X-API-Key") != "" {
		req.Header.Set("User-Agent", clientUserAgent())
	}
	req.Header.Set("Cache-Control", "no-store")
	fresh := method == http.MethodGet && (strings.HasSuffix(req.URL.Path, "/api/v1/admin/usage") || strings.HasSuffix(req.URL.Path, "/api/v1/admin/accounts") || strings.HasSuffix(req.URL.Path, "/api/v1/admin/groups") || strings.HasSuffix(req.URL.Path, "/api/v1/groups/available") || strings.HasSuffix(req.URL.Path, "/model-allowlist-candidates"))
	if fresh {
		req.Header.Set("Cache-Control", "no-store, no-cache, max-age=0")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, e := sendWindow(client, req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != code {
		if res.StatusCode == 429 {
			return errors.New("HTTP 429 · 服务限流，未重试；请稍后重新预检")
		}
		return windowHTTPError(res.StatusCode)
	}
	if age := res.Header.Get("Age"); fresh && age != "" && age != "0" {
		return errors.New("管理接口返回缓存副本，请禁用管理路径缓存后刷新")
	}
	raw, e := readLimitedProbeBody(res, 8<<20)
	if e != nil {
		return e
	}
	if !uniqueJSON(raw) {
		return errPool
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(out) != nil {
		return errPool
	}
	return nil
}
func (w windowConn) request(ctx context.Context, method, path string, body, out any) error {
	h := http.Header{}
	switch {
	case w.cpa():
		h.Set("Authorization", "Bearer "+w.Admin)
	case strings.HasPrefix(path, "/api/v1/admin/"):
		if w.Admin == "" {
			return errPool
		}
		h.Set("X-API-Key", w.Admin)
	default:
		if w.User == "" || w.User == w.Admin {
			return errWindowKey
		}
		h.Set("Authorization", "Bearer "+w.User)
	}
	c := probeClient()
	defer c.CloseIdleConnections()
	// Match the dashboard's management client without enabling redirects,
	// alternate credentials, automatic replay of mutations or a proxy.
	if !w.cpa() && h.Get("X-API-Key") != "" && method == http.MethodGet {
		tr := c.Transport.(*http.Transport)
		tr.ForceAttemptHTTP2 = true
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if w.cpa() {
		return windowJSON(ctx, c, method, w.Site.Root+path, h, body, 200, out)
	}
	var doc struct {
		Code *int
		Data json.RawMessage
	}
	limit := 15 * time.Second
	if w.usageRead > 0 && method == http.MethodGet && strings.HasPrefix(path, "/api/v1/admin/usage?") {
		limit = w.usageRead
	}
	if e := boundedJSON(ctx, c, method, w.Site.Root+path, h, body, 200, &doc, limit); e != nil {
		return e
	}
	if doc.Code == nil || *doc.Code != 0 || len(doc.Data) == 0 || string(doc.Data) == "null" {
		return errPool
	}
	d := json.NewDecoder(bytes.NewReader(doc.Data))
	d.UseNumber()
	if d.Decode(out) != nil {
		return errPool
	}
	return nil
}
func (w windowConn) cpaPool(ctx context.Context, discover bool, known windowPool) (windowPool, error) {
	return w.cpaPoolModels(ctx, discover, known, nil)
}
func (w windowConn) cpaPoolModels(ctx context.Context, discover bool, known windowPool, candidates *[]string) (windowPool, error) {
	if w.route() == "" {
		return nil, errPool
	}
	var list struct {
		Files []Fields
		Total *int
		More  bool `json:"has_more"`
	}
	if e := w.request(ctx, "GET", w.route(), nil, &list); e != nil {
		return nil, e
	}
	if len(list.Files) == 0 || list.More || list.Total != nil && *list.Total != len(list.Files) {
		return nil, errPool
	}
	pool := windowPool{}
	names, indices := map[string]bool{}, map[string]bool{}
	for _, a := range list.Files {
		a["_unique"] = true
		ref := fileRef(a)
		name := strings.ToLower(ref.name)
		off, ok := a["disabled"].(bool)
		provider := strings.ToLower(first(a.str("provider"), a.str("type")))
		if !ok || names[name] || indices[ref.index] || name == "" || ref.index == "" || provider == "" || a.str("authIndex") != "" && a.str("authIndex") != ref.index {
			return nil, errPool
		}
		names[name] = true
		indices[ref.index] = true
		m := poolMember{ID: ref.id(), File: ref.name, Index: ref.index, Name: first(a.str("email"), a.str("label"), ref.name), State: cpaStatus(a), Off: off, Revision: first(a.str("updated_at"), a.str("modtime"))}
		m.Mark = probeMark(w.Site, Row{ID: m.ID, remote: ref})
		if m.Mark == "" {
			m.Mark = identity("cpa-excluded", w.Site.ID, w.Site.Root, ref.id())
		}
		m.Version = identity(provider, a.str("id"), ref.id(), a.str("account_type"), a.str("email"), a.str("created_at"), a.flag("runtime_only"))
		if _, exists := pool[m.Mark]; exists {
			return nil, errPool
		}
		m.Relevant = known[m.Mark].Relevant
		if discover && !off {
			m.Relevant = false
			var models struct{ Models []struct{ ID string } }
			if e := w.request(ctx, "GET", w.route()+"/models?name="+url.QueryEscape(ref.name), nil, &models); e != nil {
				return nil, e
			}
			if models.Models == nil {
				return nil, errPool
			}
			for _, model := range models.Models {
				if candidates != nil && !off && provider == "codex" {
					*candidates = append(*candidates, model.ID)
				}
				if strings.EqualFold(model.ID, w.Model) {
					m.Relevant = true
				}
			}
		}
		if m.Relevant {
			var e error
			m.Success, e = strconv.ParseInt(a.str("success"), 10, 64)
			if e != nil || m.Success < 0 {
				return nil, errPool
			}
			m.Failed, e = strconv.ParseInt(a.str("failed"), 10, 64)
			if e != nil || m.Failed < 0 || provider != "codex" || !ref.writable || ref.workspace == "" || m.Revision == "" || !codexID.MatchString(ref.index) || a.str("account_type") != "" && !strings.EqualFold(a.str("account_type"), "oauth") || a.str("chatgpt_account_id") != "" && a.str("chatgpt_account_id") != ref.workspace {
				return nil, errPool
			}
			if !off && w.restoring && (a.str("status") != "active" || a["unavailable"] != false || m.State != "active") {
				pool[m.Mark] = m
				continue
			}
			if !off && (a.str("status") == "expired" || stamp(a.str("next_retry_after")) >= time.Now().Add(10*time.Minute).Unix()) {
				pool[m.Mark] = m
				continue
			}
			if !off && (a.str("status") != "active" || a["unavailable"] != false || m.State != "active" || stamp(a.str("next_retry_after")) > time.Now().Unix()) {
				return nil, errPool
			}
			if off && a.str("status") != "disabled" {
				return nil, errDrift
			}
			m.Eligible = !off
		}
		pool[m.Mark] = m
	}
	return pool, nil
}
func (w windowConn) read(ctx context.Context, full bool, known windowPool) (windowPool, error) {
	if w.cpa() {
		return w.cpaPool(ctx, full, known)
	}
	return w.subPool(ctx, full)
}
func (w windowConn) quiet(ctx context.Context, p windowPool) error {
	if w.cpa() {
		var v struct {
			N  *int           `json:"in_flight"`
			By map[string]int `json:"by_provider"`
		}
		// Some old gateways backport this read-only capability. Never probe
		// another version for a write, or infer zero load from missing data.
		path := "/" + w.Version + "/management/observability/requests/in-flight"
		if w.request(ctx, "GET", path, nil, &v) != nil || v.N == nil || *v.N != 0 || v.By == nil {
			return errActive
		}
		for _, n := range v.By {
			if n != 0 {
				return errActive
			}
		}
	}
	for _, m := range p {
		if m.Active != 0 {
			return errActive
		}
	}
	return nil
}
func (w windowConn) change(ctx context.Context, m poolMember, off bool) error {
	var res Fields
	if w.cpa() {
		if e := w.request(ctx, "PATCH", w.route()+"/status", Fields{"name": m.File, "auth_index": m.Index, "disabled": off}, &res); e != nil {
			return e
		}
		if res["disabled"] != off || res.str("status") != "ok" {
			return errDrift
		}
		return nil
	}
	if e := w.request(ctx, "POST", fmt.Sprintf("/api/v1/admin/accounts/%d/schedulable", m.ID), Fields{"schedulable": !off}, &res); e != nil {
		return e
	}
	if res.str("id") != strconv.FormatInt(m.ID, 10) || res["schedulable"] != !off || res.str("status") != "active" {
		return errDrift
	}
	return nil
}
