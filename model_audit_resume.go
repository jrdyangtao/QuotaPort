package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Only public or loopback audit origins, never a gateway URL, opaque control
// token, provider-supplied fetch path, cookie or management credential.
type auditCursor struct {
	Until    int64
	Read     int
	Terminal bool
}

var errAuditExpired = errors.New("原任务已过期或缺少可信续取绑定；未重新创建")
var errAuditIdentity = errors.New("原任务的来源、编号、模型或报告地址不匹配；已拒绝更新")
var errAuditWaiting = errors.New("原任务仍在执行；已保存进度，可稍后只读续取")

func auditPath(api, id string) string {
	if api == "web" {
		return "/api/detect/" + id
	}
	return "/api/v1/audits/" + id
}
func (s reportStore) beginAudit(r *modelReport, base string, o windowOptions, job auditResponse) (*storedAudit, error) {
	until := time.Now().Add(24 * time.Hour).Unix()
	if job.Expires != 0 {
		until = min(until, job.Expires)
	}
	if until <= time.Now().Unix() {
		return nil, errAuditExpired
	}
	a := &auditSummary{API: o.API, Public: o.Engine == "public", Pelican: o.Pelican, Profile: o.Preset, Sections: slices.Clone(o.Sections), Concurrency: o.Concurrency, Ref: identity("report", rand.Text()), ReadUntil: until, Document: &auditDocument{Status: job.Status, Expires: job.Expires, Received: time.Now().Unix()}, Verification: auditVerification{State: "unverified"}}
	if o.Pelican {
		a.Drawing = &pelicanInfo{Stage: "queued"}
	}
	r.Audit = a
	x := &storedAudit{Snapshot: *r, Data: json.RawMessage(`{}`), Base: base, Task: job.ID, Report: job.ID, Cursor: &auditCursor{Until: until, Read: o.Times.defaults().Read}}
	x.Snapshot.Fault = "已受理，尚未确认检测、撤权恢复及核验结果"
	if e := s.writeReport(x); e != nil {
		a.Ref = ""
		return nil, e
	}
	return x, nil
}
func (x *storedAudit) validCursor() error {
	a := x.Snapshot.Audit
	c := x.Cursor
	if c == nil || a == nil || c.Until <= time.Now().Unix() || c.Until != a.ReadUntil || c.Read < 5 || c.Read > 90 || a.Document == nil || a.Document.Expires != 0 && a.Document.Expires <= time.Now().Unix() {
		return errAuditExpired
	}
	base, e := auditBase(windowOptions{Engine: x.Snapshot.Engine, Address: x.Base, Transfer: a.Public})
	if e != nil || base != x.Base || a.Public != (x.Snapshot.Engine == "public") || !reportPattern.MatchString(x.Task) || x.Report != x.Task || x.Snapshot.Model == "" || a.API != "web" && a.API != "v1" {
		return errAuditIdentity
	}
	return nil
}
func retryAuditRead(e error) bool {
	var code windowHTTPError
	if errors.As(e, &code) {
		return code == 408 || code == 502 || code == 503 || code == 504
	}
	return errors.Is(e, errAuditWaiting) || strings.Contains(e.Error(), "超时") || strings.Contains(e.Error(), "连接中断")
}
func auditGET(ctx context.Context, c *http.Client, url string, seconds int, out any) error {
	return boundedJSON(ctx, c, http.MethodGet, url, nil, nil, 200, out, time.Duration(seconds)*time.Second)
}

// One validated snapshot. Decode into a copy so a mismatching or malformed
// response cannot overwrite the last trusted checkpoint. Never promote here.
func (x *storedAudit) poll(ctx context.Context, c *http.Client, s reportStore, job auditResponse, r *modelReport, progress func(string), late bool) (bool, error) {
	if e := x.validCursor(); e != nil {
		return false, e
	}
	a := r.Audit
	var raw json.RawMessage
	if e := auditGET(ctx, c, x.Base+auditPath(a.API, x.Task), x.Cursor.Read, &raw); e != nil {
		if errors.Is(e, windowHTTPError(410)) {
			a.ReadUntil = 0
			return false, errAuditExpired
		}
		return false, fmt.Errorf("读取检测报告：%w", e)
	}
	var env struct {
		ID, Model, Status string
		Report            string `json:"report_id"`
		Task              string `json:"task_id"`
		Job               string `json:"job_id"`
		Link              string `json:"report_url"`
	}
	link := "/history?id=" + x.Task
	if json.Unmarshal(raw, &env) != nil || env.ID != x.Task || env.Model != r.Model || env.Report != "" && env.Report != x.Task || env.Task != "" && env.Task != x.Task || env.Job != "" && env.Job != x.Task || env.Link != "" && env.Link != link || a.API == "web" && (env.Task != x.Task || env.Job != x.Task || env.Report != x.Task) || !slices.Contains([]string{"queued", "running", "done", "failed", "error", "aborted", "cancelled", "canceled"}, env.Status) {
		return false, errAuditIdentity
	}
	var result auditResponse
	decodeErr := json.Unmarshal(raw, &result)
	if a.API == "web" {
		result.URL = link
	}
	if result.Expires != 0 {
		if result.Expires <= time.Now().Unix() {
			a.ReadUntil = 0
			return false, errAuditExpired
		}
		x.Cursor.Until = min(x.Cursor.Until, result.Expires)
	}
	if x.Cursor.Until <= time.Now().Unix() {
		return false, errAuditExpired
	}
	o := windowOptions{Engine: r.Engine, API: a.API, Preset: a.Profile, Concurrency: a.Concurrency, Pelican: a.Pelican, Sections: a.Sections}
	trial := *r
	trial.Audit = nil
	data, ready := normalizeAudit(raw, job, result, o, &trial)
	if trial.Audit == nil {
		return false, errAudit
	}
	next := trial.Audit
	next.Ref = a.Ref
	next.ReadUntil = x.Cursor.Until
	next.Verification = a.Verification
	running := env.Status == "running" || env.Status == "queued"
	if next.Completed < a.Completed || running && decodeErr != nil {
		return false, errAudit
	}
	drawn := false
	if a.Pelican {
		next.Drawing = pelicanResult(raw)
	}
	for _, p := range result.Probes {
		if p.ID == "pelican" {
			drawn = p.Status == "done"
			if a.Pelican {
				next.Drawing.Stage = auditString("status", p.Status)
			}
		}
	}
	if progress != nil {
		progress(fmt.Sprintf("Chanshui · 已完成 %d/%d 项", next.Completed, next.Total))
	}
	if late {
		if x.Binding != nil && x.Binding.CostOnly && !running && next.Reported > 0 && next.Reported <= 100 && (next.Public || len(x.Binding.Local) == next.Reported) {
			x.Binding.Expected = next.Reported
			x.Binding.Unknown = false
		}
		trial.Account = ""
		trial.Receipts = nil
		trial.Incomplete = true
		trial.Fault = "撤权后只读续取，未补账号评分"
		if trial.Requests == 0 {
			trial.Requests = r.Requests
		}
	}
	if result.URL == link && env.Report == x.Task {
		x.Link = link
	}
	x.Cursor.Terminal = !running && decodeErr == nil && result.Report == x.Task && result.URL == link
	if x.Cursor.Terminal && (!a.Pelican || !drawn) {
		next.ReadUntil = 0
	}
	// Do not repeatedly fsync an unchanged queued/running representation.
	if running && next.Completed == a.Completed && next.Total == a.Total && next.ReadUntil == a.ReadUntil && string(x.Data) == string(data) {
		return false, errAuditWaiting
	}
	x.Data = data
	x.Snapshot = trial
	if !late {
		x.Snapshot.Fault = "已保存独立报告；账号核验或恢复未完成"
	}
	if e := s.writeReport(x); e != nil {
		x.Cursor.Terminal = false
		return false, e
	}
	*r = trial
	if running {
		return false, errAuditWaiting
	}
	if o.Pelican != drawn {
		return false, errors.New("绘图探针未按请求完成；已保留检测报告，完整性未通过")
	}
	if r.Platform == cpaPlatform && o.Engine == "public" {
		protocol := "chat"
		if r.Protocol == responsesProtocol {
			protocol = "openai"
		}
		if !guardReport(raw, job, o, protocol) {
			return false, errAudit
		}
	}
	if !x.Cursor.Terminal {
		return false, errAudit
	}
	if len(o.Sections) == 1 && o.Sections[0] == "pelican" {
		if len(result.Probes) != 1 || !drawn || env.Status != "done" {
			return false, errAudit
		}
		return true, nil
	}
	if !ready {
		return false, errAudit
	}
	return true, nil
}

// Called only after the recovery lock is held and no maintenance is pending.
// A completed report only needs the gallery; never refetch it for artwork.
func (s reportStore) continueAudit(ctx context.Context, r *modelReport, auto bool) error {
	x, e := s.loadReport(r.Audit.Ref)
	if e != nil {
		return e
	}
	if e = x.validCursor(); e != nil {
		return e
	}
	if x.Snapshot.At != r.At || x.Snapshot.Model != r.Model || x.Snapshot.Target != r.Target || x.Snapshot.Engine != r.Engine || x.Snapshot.Audit.API != r.Audit.API {
		return errAuditIdentity
	}
	attempts := 1
	bound := time.Duration(x.Cursor.Read) * time.Second
	if auto {
		attempts = 6
		bound = 3 * time.Minute
	}
	end := time.Now().Add(bound)
	if expiry := time.Unix(x.Cursor.Until, 0); expiry.Before(end) {
		end = expiry
	}
	ctx, stop := context.WithDeadline(ctx, end)
	defer stop()
	c, e := auditClient(ctx, x.Base)
	if e != nil {
		return e
	}
	defer c.CloseIdleConnections()
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<i) * time.Second):
			}
		}
		if e = x.validCursor(); e != nil {
			return e
		}
		if !x.Cursor.Terminal {
			_, e = x.poll(ctx, c, s, auditResponse{ID: x.Task, Expires: r.Audit.Document.Expires}, r, nil, true)
			if e != nil && !x.Cursor.Terminal {
				if retryAuditRead(e) {
					continue
				}
				return e
			}
		}
		if r.Audit.ReadUntil == 0 || !r.Audit.Pelican {
			return e
		}
		e = fetchMine(ctx, c, x.Base, x.Task, r.Model, r, x.Cursor.Read)
		if e == nil {
			r.Audit.ReadUntil = 0
			return nil
		}
		if !retryAuditRead(e) {
			return e
		}
	}
	return e
}
func (b *modelBook) resumeAudit(p probeInput) {
	if b.cancel != nil || b.blocked || !p.Confirm {
		return
	}
	x, e := b.report(p.ReportRef)
	if e == nil {
		e = x.validCursor()
	}
	if e != nil {
		b.message = e.Error()
		return
	}
	store := recoveryStore(b.path)
	if store.pending() {
		b.message = errPending.Error()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.area = "window"
	b.message = "仅 GET 原任务或本人作品，不重发推理…"
	go func() {
		defer cancel()
		unlock, e := store.lock()
		if e != nil {
			b.events <- probeEvent{err: e}
			return
		}
		defer unlock()
		if store.pending() {
			b.events <- probeEvent{err: errPending}
			return
		}
		r := x.Snapshot
		e = store.reports().continueAudit(ctx, &r, p.Window.Times.AutoRead)
		msg := "已只读续取，未补发推理"
		if e != nil {
			msg = e.Error()
		}
		r.Audit.ReadNote = msg
		b.events <- probeEvent{replace: true, result: r, message: msg}
	}()
}
