package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Keep the server's payload on the Go side. Only Row values reach the web view.
type Fields map[string]any

func (m Fields) obj(k string) Fields { v, _ := m[k].(map[string]any); return Fields(v) }
func (m Fields) str(k string) string {
	switch v := m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return string(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}
func (m Fields) num(k string) (float64, bool) {
	s := m.str(k)
	if !json.Valid([]byte(s)) {
		return 0, false
	}
	x, e := strconv.ParseFloat(s, 64)
	return x, e == nil
}
func (m Fields) flag(k string) bool { return m[k] == true || m.str(k) == "1" || m.str(k) == "true" }
func first(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}
func stamp(v string) int64 {
	if f, e := strconv.ParseFloat(v, 64); e == nil {
		if f > 1e11 {
			f /= 1000
		}
		if f > 0 && f < 32503680000 {
			return int64(f)
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, e := time.ParseInLocation(layout, v, time.Local); e == nil {
			return t.Unix()
		}
	}
	return 0
}
func dateField(sources []Fields, keys ...string) int64 {
	for _, m := range sources {
		for _, k := range keys {
			if v := stamp(m.str(k)); v > 0 {
				return v
			}
		}
	}
	return 0
}

type Window struct {
	Left  float64 `json:"left"`
	Reset int64   `json:"reset"`
}
type Cards struct {
	Count  int     `json:"count"`
	Dates  []int64 `json:"dates"`
	Cached bool    `json:"cached"`
}
type Row struct {
	Limited                              bool   `json:"limited,omitempty"`
	BaseStatus                           string `json:"baseStatus,omitempty"`
	Schedulable                          *bool  `json:"schedulable,omitempty"`
	ValidUntil                           int64  `json:"validUntil,omitempty"`
	CanRoute                             bool   `json:"canRoute,omitempty"`
	OperationNote                        string `json:"operationNote,omitempty"`
	OperationMark                        string `json:"operationMark,omitempty"`
	accountRef                           string
	statusNonce                          string
	creationRef, credentialRef, extraRef string
	StatusOnce                           string `json:"statusOnce,omitempty"`

	CardMark  string `json:"cardMark,omitempty"`
	CardBlock string `json:"cardBlock,omitempty"`
	creditIDs []creditRef
	autoCards bool
	Reason    string  `json:"reason,omitempty"`
	Retry     int64   `json:"retry,omitempty"`
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Plan      string  `json:"plan"`
	Status    string  `json:"status"`
	Five      *Window `json:"five"`
	Week      *Window `json:"week"`
	Renew     int64   `json:"renew"`
	Ends      int64   `json:"ends"`
	Cards     *Cards  `json:"cards"`
	Sample    int64   `json:"sample"`
	Problem   string  `json:"problem"`
	Duplicate bool    `json:"duplicate"`
	Site      string  `json:"site"`
	Group     int     `json:"group"`
	Local     int     `json:"local"`
	Unknown   bool    `json:"unknown"`
	Offline   bool    `json:"offline"`
	Platform  string  `json:"platform"`
	Disabled  bool    `json:"disabled"`
	Excluded  bool    `json:"excluded"`
	CanManage bool    `json:"canManage"`
	identity  string
	remote    cpaRef
}

func getWindow(m Fields, used, reset string, at int64) *Window {
	v, ok := m.num(used)
	if !ok || v < 0 || v > 100 {
		return nil
	}
	t := stamp(m.str(reset))
	if t == 0 && used == "used_percent" {
		if delta, ok := m.num("reset_after_seconds"); ok && delta > 0 && delta < 365*86400 {
			t = at + int64(delta)
		}
	}
	return &Window{100 - v, t}
}

// Sub2API and CPA may include historical credits next to the available count.
// Normalize them before the UI counts cards or schedules an expiry warning.
func cards(m Fields, cached bool, now int64) *Cards {
	n, known := m.num("available_count")
	if !known {
		n, known = m.num("applicable_available_count")
	}
	items, listed := m["credits"].([]any)
	if !known && !listed {
		return nil
	}
	var dates []int64
	valid, expired := 0, 0
	for _, item := range items {
		raw, _ := item.(map[string]any)
		if raw == nil {
			continue
		}
		a := Fields(raw)
		if first(a.str("status"), "available") != "available" || first(a.str("reset_type"), "codex_rate_limits") != "codex_rate_limits" {
			continue
		}
		t := stamp(a.str("expires_at"))
		if t > 0 && t <= now {
			expired++
			continue
		}
		if t > 0 {
			dates = append(dates, t)
		}
		valid++
	}
	if !known || (expired > 0 && int(n) == valid+expired) {
		n = float64(valid)
	}
	if n < 0 || n > 100000 || n != float64(int(n)) {
		return nil
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i] < dates[j] })
	return &Cards{Count: int(n), Cached: cached, Dates: dates[:min(len(dates), int(n))]}
}

var renewKeys = []string{"next_billing_at", "next_billing_date", "subscription_renews_at", "subscription_renewal_at", "next_renewal_at", "renews_at"}

func readRow(a, q Fields, issue string, now int64) Row {
	extra, cred := a.obj("extra"), a.obj("credentials")
	id, _ := strconv.ParseInt(a.str("id"), 10, 64)
	sources := []Fields{q, cred, extra, a}
	r := Row{ID: id, Name: first(a.str("name"), "账号 "+a.str("id")), Plan: first(q.str("plan_type"), cred.str("plan_type"), extra.str("plan_type"), a.str("plan_type")),
		Status: a.str("status"), Problem: issue,
		// Neither account.expires_at nor credentials.expires_at represents a subscription.
		Renew: dateField(sources, renewKeys...),
		Ends:  dateField(sources, "subscription_expires_at", "subscription_end_at", "current_period_end"),
		Cards: cards(q.obj("rate_limit_reset_credits"), false, now)}
	r.autoCards = extra.flag("auto_reset_credit_enabled")
	if id > 0 {
		applySubState(&r, a, now)
	}
	if r.Cards == nil {
		r.Cards = cards(extra.obj("codex_reset_credit_snapshot"), true, now)
	}
	if key, user := q.str("account_id"), q.str("user_id"); key != "" && user != "" {
		r.identity = key + "\x00" + user
	}
	if issue != "" {
		r.Sample = stamp(extra.str("codex_usage_updated_at"))
		r.Five = getWindow(extra, "codex_5h_used_percent", "codex_5h_reset_at", r.Sample)
		r.Week = getWindow(extra, "codex_7d_used_percent", "codex_7d_reset_at", r.Sample)
		return r
	}
	r.Sample = stamp(q.str("fetched_at"))
	if r.Sample == 0 {
		r.Sample = now
	}
	limit := q.obj("rate_limit")
	r.Limited = limit.flag("limit_reached") || limit["allowed"] == false
	for _, key := range []string{"primary_window", "secondary_window"} {
		w := limit.obj(key)
		length, _ := w.num("limit_window_seconds")
		switch length {
		case 18000:
			r.Five = getWindow(w, "used_percent", "reset_at", r.Sample)
		case 604800:
			r.Week = getWindow(w, "used_percent", "reset_at", r.Sample)
		}
	}
	if r.Week == nil && r.Five == nil {
		r.Problem = "未返回 5h 或 7d 窗口"
	}
	return r
}

type API struct {
	routes    cpaRoutes
	limited   atomic.Bool
	latencyMS int64 // First account list page, including TLS setup and decoding.
	root, key string
	http      *http.Client
}

func cleanRoot(raw string) (string, error) { return validatedRoot(raw, true) }
func validatedRoot(raw string, sub bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" || strings.Contains(u.Path, "\\") {
		return "", errors.New("请填写完整的站点地址，不包含登录信息、查询参数或锚点")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("远程站点必须使用 HTTPS，仅本机允许 HTTP")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if sub {
		for _, suffix := range []string{"/api/v1/admin", "/api/v1", "/admin/accounts", "/admin", "/v1", "/login"} {
			if strings.HasSuffix(u.Path, suffix) {
				u.Path = strings.TrimSuffix(u.Path, suffix)
				break
			}
		}
	} else {
		u.Path = strings.TrimSuffix(u.Path, "/v1")
	}
	u.RawPath = ""
	return u.String(), nil
}
func newAPI(root, key string) *API {
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, IdleConnTimeout: 40 * time.Second, MaxIdleConnsPerHost: 4, ForceAttemptHTTP2: true}
	return &API{root: root, key: key, http: &http.Client{Transport: tr, Timeout: 35 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (api *API) get(ctx context.Context, path string) (Fields, error) {
	return api.subRequest(ctx, http.MethodGet, path, nil)
}

func (api *API) subRequest(ctx context.Context, method, path string, body io.Reader) (Fields, error) {
	if api.limited.Load() {
		return nil, errLimited
	}
	req, e := http.NewRequestWithContext(ctx, method, api.root+"/api/v1/admin/"+path, body)
	if e != nil {
		return nil, errors.New("站点地址无效")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	req.Header.Set("X-API-Key", api.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "QuotaPort/1.0.0")
	resp, e := api.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, errors.New("已取消或超时")
		}
		if strings.Contains(e.Error(), "certificate") {
			return nil, errors.New("站点 HTTPS 证书未通过验证")
		}
		return nil, errors.New("连接失败，请检查地址、网络或超时设置")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		switch resp.StatusCode {
		case 401:
			return nil, errors.New("401 · 密钥无效或已过期")
		case 403:
			if method != http.MethodGet {
				return nil, errors.New("403 · 请检查 accounts.status 权限和账号范围")
			}
			return nil, errors.New("403 · 请检查管理密钥的读取权限和账号范围")
		case 404:
			return nil, errors.New("404 · 检查站点地址或服务端版本")
		case 429:
			api.limited.Store(true)
			return nil, errLimited
		}
		if resp.StatusCode/100 == 3 {
			return nil, errors.New("拒绝重定向，请填写最终站点地址")
		}
		return nil, fmt.Errorf("服务端返回 HTTP %d", resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	dec.UseNumber()
	var raw Fields
	if dec.Decode(&raw) != nil || raw == nil {
		return nil, errors.New("响应格式异常，请检查站点地址")
	}
	if c := raw.str("code"); c != "" && c != "0" && c != "200" {
		return nil, errors.New("服务端拒绝请求，请检查账号或密钥权限")
	}
	if _, ok := raw["data"]; ok {
		if raw.obj("data") == nil {
			return nil, errors.New("未返回数据")
		}
		return raw.obj("data"), nil
	}
	return raw, nil
}
func (api *API) accounts(ctx context.Context) ([]Fields, error) {
	var out []Fields
	seen := map[int64]bool{}
	start := time.Now()
	for page := 1; page <= 1000; page++ {
		data, err := api.get(ctx, fmt.Sprintf("accounts?platform=openai&type=oauth&page=%d&page_size=100&lite=1", page))
		if page == 1 {
			api.latencyMS = max(1, time.Since(start).Milliseconds())
		}
		if err != nil {
			return nil, err
		}
		items, ok := data["items"].([]any)
		if !ok {
			return nil, errors.New("无法读取账号列表，请检查 Sub2API 版本")
		}
		for _, raw := range items {
			val, _ := raw.(map[string]any)
			a := Fields(val)
			if !strings.EqualFold(a.str("platform"), "openai") || !strings.EqualFold(a.str("type"), "oauth") {
				continue
			}
			id, err := strconv.ParseInt(a.str("id"), 10, 64)
			if err != nil || id < 1 || seen[id] || a.flag("is_shadow") || a.flag("is_spark_shadow") || a.obj("extra").flag("is_spark_shadow") {
				continue
			}
			if parent, _ := a.num("parent_account_id"); parent > 0 {
				continue
			}
			seen[id] = true
			out = append(out, a)
		}
		if pages, ok := data.num("pages"); ok {
			if float64(page) >= pages {
				return out, nil
			}
			continue
		}
		size, _ := data.num("page_size")
		if size <= 0 {
			size = 100
		}
		if total, ok := data.num("total"); ok {
			if float64(page)*size >= total {
				return out, nil
			}
			continue
		}
		if float64(len(items)) < size {
			return out, nil
		}
	}
	return nil, errors.New("账号分页异常，已中止同步")
}
func (api *API) read(ctx context.Context, progress func(int, int)) ([]Row, error) {
	defer api.http.CloseIdleConnections()
	list, e := api.accounts(ctx)
	if e != nil {
		return nil, e
	}
	return fetchRows(ctx, list, 4, func(ctx context.Context, a Fields) Row {
		q, err := api.get(ctx, "openai/accounts/"+a.str("id")+"/quota")
		issue := ""
		if err != nil {
			issue = err.Error()
		}
		return readRow(a, q, issue, time.Now().Unix())
	}, progress)
}

func fetchRows(ctx context.Context, list []Fields, limit int, read func(context.Context, Fields) Row, progress func(int, int)) ([]Row, error) {
	rows := make([]Row, len(list))
	jobs := make(chan int)
	var workers sync.WaitGroup
	var lock sync.Mutex
	done := 0
	progress(0, len(rows))
	for range min(len(list), limit) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				rows[i] = read(ctx, list[i])
				lock.Lock()
				done++
				progress(done, len(rows))
				lock.Unlock()
			}
		}()
	}
loop:
	for i := range list {
		select {
		case <-ctx.Done():
			break loop
		case jobs <- i:
		}
	}
	close(jobs)
	workers.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("本轮查询超时或已取消")
	}
	// Some restricted list responses omit parent_account_id. A confirmed
	// workspace + member pair is a safer identity than a shared email.
	seen := map[string]int{}
	for i, r := range rows {
		if r.identity != "" {
			if j, ok := seen[r.identity]; ok {
				if rows[j].Problem != "" && r.Problem == "" {
					rows[j].Duplicate = true
					seen[r.identity] = i
				} else {
					rows[i].Duplicate = true
				}
			} else {
				seen[r.identity] = i
			}
		}
	}
	return rows, nil
}
