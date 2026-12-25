package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Only the dashboard can initiate a login. The return path contains neither
// the login request nor a bearer/refresh token. All state is owned by AppKit;
// workers get immutable copies and cannot install a stale credential.
type browseRequest struct {
	Seq, Previous              int64
	Remember, CheckGuard       bool
	Root, Email, Password, OTP string
}
type windowSession struct {
	pending                          *pendingLogin
	binding, token, challenge, email string
	expires                          time.Time
}
type windowGroup struct {
	ID       int64
	Name     string
	evidence windowAdminGroup
}
type windowDiscovery struct {
	Seq                                int64
	Site                               string
	Group                              int64
	Groups                             []windowGroup
	Models                             []string
	Preview                            *windowPreview
	Authorized, MFA, GuardReady        bool
	GuardNote                          string
	Until                              int64
	AdminNote, UserNote                string
	Notice, Problem, ModelNote         string
	ActiveEmail, Remembered, LoginNote string
}
type browseEvent struct {
	save       siteLogin
	result     windowDiscovery
	generation uint64
	binding    string
	session    windowSession
	pool       windowPool
	conn       windowConn
}
type windowBrowser struct {
	logins             loginStore
	loginTail          <-chan struct{}
	generation         uint64
	cancel             context.CancelFunc
	sessions           map[string]windowSession
	result             *windowDiscovery
	binding, poolScope string
}

func (s probeSite) windowBinding() string {
	return identity(s.site.ID, s.site.Root, s.site.Platform, s.site.Disabled, s.site.HTTPConsent, s.site.Manage, s.site.ManageRoute, s.version, s.key)
}
func (h *windowBrowser) invalidate() {
	h.generation++
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.result = nil
	h.binding = ""
	h.poolScope = ""
}
func (b *modelBook) browse(action string, p probeInput) {
	h := &b.browser
	previous, binding := h.result, h.binding
	h.invalidate()
	b.preview = nil
	if h.sessions == nil {
		h.sessions = make(map[string]windowSession)
	}
	d := b.sites()
	for id, s := range h.sessions {
		if s.binding != d[id].windowBinding() || !time.Now().Before(s.expires) || (s.challenge != "" && (id != p.Site || action != "windowOTP")) {
			s.pending.take()
			delete(h.sessions, id)
		}
	}
	if action == "windowDismiss" {
		return
	}
	t := d[p.Site]
	s := t.site
	cred := h.sessions[p.Site]
	ev := &browseEvent{generation: h.generation, binding: t.windowBinding(), result: windowDiscovery{Seq: p.Browse.Seq, Site: p.Site}}
	fail := func(msg string) { h.result = &windowDiscovery{Seq: p.Browse.Seq, Site: p.Site, Problem: msg} }
	if b.cancel != nil || b.blocked || recoveryStore(b.path).pending() {
		fail("请先完成当前操作、恢复待处理项或修复历史权限")
		return
	}
	clean, e := cleanSiteRoot(s.Root, s.Platform)
	if p.Site == "" || s.ID != p.Site || p.Browse.Root != s.Root || e != nil || clean != s.Root || s.Disabled || !s.approved() || t.key == "" {
		fail("站点地址、授权或管理密钥不可用，请重新连接站点")
		return
	}
	if strings.HasPrefix(s.Root, "http://") && !p.PlainHTTP {
		fail("请先确认本站明文 HTTP 风险")
		return
	}
	w := windowConn{Site: Site{ID: s.ID, Root: s.Root, Platform: s.Platform, HTTPConsent: s.HTTPConsent}, Admin: t.key, Version: t.version, Group: p.Window.Group}
	if w.cpa() {
		if action != "windowBrowse" || !s.Manage || w.route() == "" || w.Group != 0 {
			fail("请允许 CPA 账号管理并刷新管理版本")
			return
		}
		w.Model = safeSlug(p.Model)
		if p.Model != w.Model || strings.Contains(w.Model, t.key) {
			fail("请填写合法的精确模型 ID")
			return
		}
	} else if platform(s.Platform) != subPlatform || !s.ManageRoute || w.Group < 0 || w.Group >= 1<<53 {
		fail("请在站点设置允许 Sub2API 调度管理并刷新")
		return
	}
	var expected string
	q := p.Browse
	if action == "windowSavedLogin" || action == "windowEraseLogin" || action == "windowOTP" {
		valid := previous != nil && previous.Site == s.ID && binding == ev.binding && q.Seq == previous.Seq+1
		if action == "windowOTP" {
			valid = valid && previous.MFA
		} else {
			valid = valid && !previous.MFA && q.Previous == previous.Seq && previous.Remembered != ""
		}
		if !valid {
			fail("登录状态已变化，请刷新后重试")
			return
		}
		expected = previous.Remembered
	}
	if action != "windowBrowse" && action != "windowCheckAdmin" && action != "windowCheckUser" {
		delete(h.sessions, p.Site)
	}
	if action == "windowForget" || action == "windowEraseLogin" {
		cred = windowSession{}
		ev.result.Notice = "已清除本站会话。"
	}
	if action != "windowLogin" {
		q.Email, q.Password, q.Remember = "", "", false
	}
	if action == "windowOTP" {
		l := cred.pending.take()
		q.Email, q.Password, q.Remember = l.email, l.password, l.valid() && cred.pending.remember
	} else {
		q.OTP = ""
	}
	ev.conn = w
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	h.cancel = cancel
	var turn func(func(loginStore))
	if !w.cpa() {
		turn = h.loginTurn()
	}
	go func() {
		defer cancel()
		proceed := true
		if turn != nil {
			turn(func(store loginStore) {
				if ctx.Err() == nil || action == "windowEraseLogin" {
					proceed = ev.prepareLogin(store, action, expected, &q)
				}
			})
		}
		if proceed && ctx.Err() == nil && b.sites()[s.ID].windowBinding() == ev.binding {
			ev.discover(ctx, action, q, cred, d)
			ev.redact(q)
			if (q.Remember || action == "windowSavedLogin") && ctx.Err() == nil {
				l := siteLogin{strings.TrimSpace(q.Email), q.Password}
				if ev.result.MFA {
					ev.session.pending = holdLogin(l, q.Remember, ev.session.expires)
				} else if q.Remember && ev.result.Authorized && l.valid() {
					ev.save = l
				}
			}
		}

		select {
		case b.events <- probeEvent{browse: ev}:
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				ev.pool = nil
				ev.result.Problem = "读取超时，请刷新重试"
				b.events <- probeEvent{browse: ev}
			}
		}
	}()
}

// Display fields are untrusted even on successful API responses. Never
// reflect credentials via a malicious account label or model suggestion.
func (ev *browseEvent) redact(q browseRequest) {
	sensitive := func(v string) bool {
		for _, secret := range []string{ev.conn.Admin, ev.session.token, ev.session.challenge, q.Password, q.OTP} {
			if secret != "" && strings.Contains(v, secret) {
				return true
			}
		}
		return false
	}
	for i, g := range ev.result.Groups {
		if sensitive(g.Name) {
			ev.result.Groups[i].Name = "OpenAI 分组"
		}
		ev.result.Groups[i].evidence = windowAdminGroup{}
	}
	ev.result.Models = slices.DeleteFunc(ev.result.Models, sensitive)
	if len(ev.result.Models) > 512 {
		ev.result.Models = ev.result.Models[:512]
		ev.result.ModelNote = "仅显示前 512 个候选，可自填精确 ID"
	}
	for id, m := range ev.pool {
		if sensitive(m.Name) || len(m.Name) > 512 {
			m.Name = "账号"
			ev.pool[id] = m
		}
	}
}
func (b *modelBook) finishBrowse(ev *browseEvent) {
	h := &b.browser
	if ev.generation != h.generation {
		ev.session.pending.take()
		return
	}
	h.cancel = nil
	r := &ev.result
	if b.sites()[r.Site].windowBinding() != ev.binding || b.cancel != nil || b.blocked || recoveryStore(b.path).pending() {
		ev.session.pending.take()
		h.result = &windowDiscovery{Seq: r.Seq, Site: r.Site, Problem: "站点授权或运行状态已变化，请刷新"}
		return
	}
	if ev.save.valid() {
		b.commitLogin(ev)
		return
	}
	if ev.session.binding != "" {
		h.sessions[r.Site] = ev.session
	} else {
		delete(h.sessions, r.Site)
	}
	if ev.pool != nil && r.Problem != "" {
		// Display-only inventory: no ticket and no mutation of the last good "seen" set.
		r.Preview = inventoryPreview(ev.conn, ev.pool, nil)
	} else if ev.pool != nil {
		v, e := recoveryStore(b.path).preview(ev.conn, ev.pool)
		if e != nil {
			r.Problem = e.Error()
		} else {
			// Issue a new ticket per read. Sub membership is model independent; the
			// chosen exact model is bound at confirmation, before the live recheck.
			v.Scope = identity(v.Scope, ev.generation, v.At)
			r.Preview = v
			h.poolScope = ev.conn.admission(ev.pool)
		}
	}
	result := *r
	h.result = &result
	h.binding = ev.binding
}
func (b *modelBook) bindBrowse(p *probeInput, w windowConn) bool {
	h := &b.browser
	r := h.result
	if r == nil || r.Preview == nil || r.Preview.Scope == "" || h.poolScope == "" || r.Seq != p.Browse.Seq || r.Site != p.Site || r.Group != w.Group || p.Browse.Root != w.Site.Root || h.binding != w.snapshotBinding(b.sites()[p.Site]) || r.Problem != "" || p.Window.UserToken != "" || p.Window.Scope != r.Preview.Scope || time.Since(time.UnixMilli(r.Preview.At)) > 5*time.Minute {
		return false
	}
	if w.cpa() {
		if r.Preview.Model != p.Model || p.Window.Engine == "public" && !r.GuardReady {
			return false
		}
	} else {
		cred := h.sessions[p.Site]
		if !r.Authorized || cred.binding != h.binding || cred.token == "" || !time.Now().Before(cred.expires) {
			return false
		}
		p.Window.UserToken = cred.token
		p.sessionUntil = cred.expires
	}
	p.Window.Scope = w.consentScope(h.poolScope)
	return true
}
func (w windowConn) snapshotBinding(t probeSite) string {
	if w.Site.ID != t.site.ID || w.Site.Root != t.site.Root || w.Admin != t.key || w.Version != t.version {
		return ""
	}
	return t.windowBinding()
}
func (w windowConn) login(ctx context.Context, q browseRequest, prior windowSession, otp bool, d probeDirectory) (windowSession, error) {
	path := "/api/v1/auth/login"
	body := Fields{"email": strings.TrimSpace(q.Email), "password": q.Password}
	invalid := errors.New("登录失败：检查邮箱、密码或验证码；如需人机验证、扫码或单点登录，本客户端不支持，不能跳过校验")
	if otp {
		if prior.challenge == "" || !time.Now().Before(prior.expires) || len(q.OTP) != 6 || strings.Trim(q.OTP, "0123456789") != "" {
			return windowSession{}, errors.New("二次验证已失效或格式不正确，请重新登录")
		}
		path += "/2fa"
		body = Fields{"temp_token": prior.challenge, "totp_code": q.OTP}
	} else if !(siteLogin{strings.TrimSpace(q.Email), q.Password}).valid() {
		return windowSession{}, invalid
	}
	var doc struct {
		Code *int
		Data struct {
			MFA       bool   `json:"requires_2fa"`
			Challenge string `json:"temp_token"`
			Token     string `json:"access_token"`
			TTL       int    `json:"expires_in"`
			User      struct{ ID int64 }
		}
	}
	c := probeClient()
	defer c.CloseIdleConnections()
	if e := windowJSON(ctx, c, "POST", w.Site.Root+path, http.Header{}, body, 200, &doc); e != nil {
		if status, ok := e.(windowHTTPError); ok {
			return windowSession{}, fmt.Errorf("用户认证 HTTP %d · %w", status, invalid)
		}
		return windowSession{}, fmt.Errorf("用户认证未完成 · %w", e)
	}
	if doc.Code == nil || *doc.Code != 0 {
		return windowSession{}, invalid
	}
	v := doc.Data
	// Do not accept a reflected login secret as a bearer or MFA token.
	for _, secret := range []string{q.Password, q.OTP} {
		if secret != "" && (v.Token == secret || v.Challenge == secret || len(secret) >= 6 && (strings.Contains(v.Token, secret) || strings.Contains(v.Challenge, secret))) {
			return windowSession{}, invalid
		}
	}
	for _, site := range d {
		if site.key != "" && (v.Token == site.key || v.Challenge == site.key) {
			return windowSession{}, invalid
		}
	}
	if v.MFA {
		if otp || v.Challenge == "" || len(v.Challenge) > 4096 || v.Token != "" {
			return windowSession{}, invalid
		}
		return windowSession{challenge: v.Challenge, expires: time.Now().Add(3 * time.Minute)}, nil
	}
	if v.User.ID < 1 || len(v.Token) < 8 || len(v.Token) > 4096 || v.TTL < 0 || v.Challenge != "" {
		return windowSession{}, invalid
	}
	for _, r := range v.Token {
		if r < 33 || r > 126 {
			return windowSession{}, invalid
		}
	}
	if v.TTL == 0 {
		v.TTL = 900
	}
	return windowSession{token: v.Token, expires: time.Now().Add(time.Duration(min(v.TTL, 1800)) * time.Second)}, nil
}
func (ev *browseEvent) discover(ctx context.Context, action string, q browseRequest, cred windowSession, d probeDirectory) {
	w := ev.conn
	r := &ev.result
	var group windowAdminGroup
	if !w.cpa() {
		if action == "windowLogin" || action == "windowSavedLogin" || action == "windowOTP" {
			var e error
			email := strings.TrimSpace(q.Email)
			if action == "windowOTP" {
				email = cred.email
			}
			cred, e = w.login(ctx, q, cred, action == "windowOTP", d)
			if e != nil {
				r.Notice = e.Error()
			} else {
				cred.binding, cred.email = ev.binding, email
			}
		}
		ev.session = cred
		r.MFA = cred.challenge != ""
		if r.MFA {
			r.Notice = "需要二次验证，请输入本站动态验证码"
		}
		var ids map[int64]int
		if action != "windowCheckAdmin" && cred.token != "" {
			w.User = cred.token
			var allowed []struct {
				ID               int64
				Platform, Status string
			}
			e := w.request(ctx, "GET", "/api/v1/groups/available", nil, &allowed)
			if e != nil || allowed == nil {
				ev.session = windowSession{}
				r.Notice = "用户会话无效或授权读取失败，请重新登录"
				if e == windowHTTPError(403) {
					r.Notice = "用户端 HTTP 403：无权读取可绑定分组，请换账号授权"
				} else if e == windowHTTPError(401) {
					r.Notice = "用户端 HTTP 401：会话已过期，请重新登录"
				}
			} else {
				ids = map[int64]int{}
				for _, g := range allowed {
					if g.Platform == "openai" && g.Status == "active" {
						ids[g.ID]++
					}
				}
				r.Authorized = true
				r.ActiveEmail = cred.email
				r.Until = cred.expires.UnixMilli()
				r.UserNote = "用户会话核验通过（不代表有管理权限）"
			}
		}
		if action == "windowCheckUser" {
			if cred.token == "" {
				r.UserNote = "无有效会话，请登录后再检查"
			}
			return
		}
		if action == "windowCheckAdmin" {
			r.UserNote = "本次未核验用户会话，完整刷新后才可开始"
			if cred.token != "" {
				r.Notice = "仍保留原会话，未发送用户令牌"
			}
		}
		groups, e := w.adminGroups(ctx)
		if e != nil {
			r.Problem = "分组读取失败，请检查管理权限并刷新：" + e.Error()
			r.AdminNote = "管理分组读取未通过"
			return
		}
		r.AdminNote = "管理分组读取通过"
		if len(groups) == 0 {
			r.Problem = "无可用普通 OpenAI 分组：请确认分组活动、account_count 大于零、模型路由关闭且两项回退均为空；精简版缺少路由证据时不允许停流"
			return
		}
		if action == "windowCheckAdmin" {
			return
		}
		if ids != nil {
			groups = slices.DeleteFunc(groups, func(g windowGroup) bool { return ids[g.ID] != 1 })
			if len(groups) == 0 {
				r.Problem = "当前用户无可绑定的普通 OpenAI 分组，请换账号或联系管理员"
				return
			}
		}
		r.Groups = groups
		if w.Group == 0 && len(groups) == 1 {
			w.Group = groups[0].ID
		}
		idx := slices.IndexFunc(groups, func(g windowGroup) bool { return g.ID == w.Group })
		if idx < 0 {
			if w.Group != 0 {
				r.Problem = "原分组不可用，请核对绑定权限、成员总数、模型路由及两项回退后重新选组"
			}
			return
		}
		group = groups[idx].evidence
		r.Group = w.Group
		ev.conn.Group = w.Group
	}
	var pool windowPool
	var e error
	if w.cpa() {
		pool, e = w.cpaPoolModels(ctx, true, nil, &r.Models)
	} else {
		// Model suggestions are independent of maintenance readiness. Use the
		// same fresh group evidence for this preview, never a previous browse.
		var choices struct{ Models []string }
		short, cancel := context.WithTimeout(ctx, 4*time.Second)
		if w.request(short, "GET", fmt.Sprintf("/api/v1/admin/groups/%d/model-allowlist-candidates?platform=openai", w.Group), nil, &choices) == nil {
			r.Models = group.Allow.candidates(choices.Models)
		}
		cancel()
		pool, e = w.subMembers(ctx, &group, true)
	}
	r.Models = slices.DeleteFunc(r.Models, func(m string) bool {
		return safeSlug(m) == "" || strings.Contains(m, w.Admin) || w.User != "" && strings.Contains(m, w.User)
	})
	slices.Sort(r.Models)
	r.Models = slices.Compact(r.Models)
	if len(r.Models) == 0 {
		r.ModelNote = "无模型候选或列表不可读，可自填精确 ID"
	}
	if e != nil {
		r.Problem = "账号读取失败：" + e.Error()
		if pool != nil {
			r.Problem = "仅供预览：" + e.Error()
			ev.pool = pool
		}
		return
	}
	if w.cpa() && q.CheckGuard && w.Model != "" && e == nil {
		short, done := context.WithTimeout(ctx, 8*time.Second)
		_, err := w.guardReady(short, pool)
		done()
		if err != nil {
			r.GuardNote = err.Error()
		} else {
			r.GuardReady = true
			r.GuardNote = "已核验限时组件。公网仅支持自定义：指纹、注入、工具、分词；默认只选指纹。"
		}
	}
	if w.cpa() && w.Model == "" {
		return
	}
	if e = w.quiet(ctx, pool); e != nil {
		r.Problem = "仅供预览：" + e.Error()
	} else if !w.cpa() && len(pool.order()) == 0 {
		r.Problem = "仅供预览：无可用成员，请核对调度开关、有效期及限流或冷却状态后刷新"
	}
	ev.pool = pool
}

// The management DTO, unlike the user DTO, proves routing and membership.
// Never treat absence of a fallback field as an explicit null.
type windowAdminGroup struct {
	ID                     int64
	Allow                  windowAllowlist `json:"model_allowlist"`
	Name, Platform, Status string
	Count                  int                `json:"account_count"`
	Members                []windowMembership `json:"account_groups"`
	Routing                *bool              `json:"model_routing_enabled"`
	Fallback               json.RawMessage    `json:"fallback_group_id"`
	Invalid                json.RawMessage    `json:"fallback_group_id_on_invalid_request"`
}

func (g windowAdminGroup) ordinary() bool {
	return g.Platform == "openai" && g.Status == "active" && g.Count > 0 && g.Routing != nil && !*g.Routing && string(g.Fallback) == "null" && string(g.Invalid) == "null"
}

// Candidate lists may contain wildcard patterns. Never turn a pattern into
// an inference model. Suggestions are deliberately conservative; a custom
// exact ID is still checked by the gateway against its own alias rules.
type windowAllowlist struct {
	Enabled bool
	Models  []string
}

func (a windowAllowlist) candidates(source []string) []string {
	if !a.Enabled {
		return source
	}
	var out []string
	if len(a.Models) > 1024 {
		return nil
	}
	for _, name := range source[:min(2048, len(source))] {
		if safeSlug(name) == "" {
			continue
		}
		for _, pattern := range a.Models {
			if len(pattern) > 192 {
				continue
			}
			tail := strings.ToLower(name)
			parts := strings.Split(strings.ToLower(strings.TrimSpace(pattern)), "*")
			if len(parts) == 1 {
				if tail == parts[0] {
					out = append(out, name)
					break
				}
				continue
			}
			if !strings.HasPrefix(tail, parts[0]) {
				continue
			}
			tail = tail[len(parts[0]):]
			matched := true
			for _, part := range parts[1 : len(parts)-1] {
				_, rest, found := strings.Cut(tail, part)
				if !found {
					matched = false
					break
				}
				tail = rest
			}
			if matched && strings.HasSuffix(tail, parts[len(parts)-1]) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}
func (w windowConn) adminGroups(ctx context.Context) ([]windowGroup, error) {
	var groups []windowGroup
	e := w.adminPages(ctx, "分组", "groups?platform=openai&", func(id int64, raw json.RawMessage) error {
		var g windowAdminGroup
		if json.Unmarshal(raw, &g) != nil {
			return errors.New("分组字段格式不兼容，请核对管理 API 版本")
		}
		if !g.ordinary() {
			return nil
		}
		name := strings.TrimSpace(g.Name)
		if name == "" || len(name) > 256 || strings.Contains(name, w.Admin) {
			name = "OpenAI 分组"
		}
		groups = append(groups, windowGroup{id, name, g})
		return nil
	})
	return groups, e
}
