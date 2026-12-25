package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A random local handle, never a provider ID, is the only reference in the
// web view. The encrypted independent checkpoint survives interrupted cleanup.
type reportStore struct{ windowStore }

func (s windowStore) reports() reportStore {
	return reportStore{windowStore{localVault{filepath.Join(filepath.Dir(s.dir), "Reports")}}}
}

// Check both levels; a swapped ModelChecks symlink must never redirect
// archive reads, deletion or creation into an unrelated directory.
func (s reportStore) checkDirectory(create bool) error {
	parent := localVault{dir: filepath.Dir(s.dir)}
	if e := parent.checkDirectory(create); e != nil {
		return e
	}
	return s.localVault.checkDirectory(create)
}

type storedAudit struct {
	Cursor                   *auditCursor `json:",omitempty"`
	Snapshot                 modelReport
	Data                     json.RawMessage
	Base, Task, Report, Link string
	Binding                  *auditBinding `json:",omitempty"`
	Indexed                  bool
}

var errReport = errors.New("本地报告不可用或无法安全保存，请检查检测历史目录与权限")

func (s reportStore) path(ref string) string { return filepath.Join(s.dir, ref+".v1") }
func (s reportStore) writeReport(x *storedAudit) error {
	ref := x.Snapshot.Audit.Ref
	if !reportPattern.MatchString(ref) || s.checkDirectory(true) != nil {
		return errReport
	}
	box, e := s.box(true)
	if e != nil {
		return errReport
	}
	plain, e := json.Marshal(x)
	if e != nil || len(plain) > 24<<20 {
		return errReport
	}
	defer clear(plain)
	path := s.path(ref)
	buf := box.Seal(nil, nil, plain, []byte(path))
	if s.write(path, buf, false) != nil || s.sync() != nil {
		return errReport
	}
	return nil
}
func (s reportStore) loadReport(ref string) (*storedAudit, error) {
	if !reportPattern.MatchString(ref) || s.checkDirectory(false) != nil {
		return nil, errReport
	}
	path := s.path(ref)
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, errReport
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || !privateOwner(st) || st.Size() > 25<<20 {
		return nil, errReport
	}
	buf, e := io.ReadAll(io.LimitReader(f, 25<<20))
	if e != nil {
		return nil, errReport
	}
	box, e := s.box(false)
	if e != nil {
		return nil, errReport
	}
	raw, e := box.Open(nil, nil, buf, []byte(path))
	if e != nil {
		return nil, errReport
	}
	defer clear(raw)
	var x storedAudit
	if json.Unmarshal(raw, &x) != nil || x.Snapshot.Audit == nil || x.Snapshot.Audit.Ref != ref || x.Snapshot.Audit.Document == nil || len(x.Data) == 0 {
		return nil, errReport
	}
	return &x, nil
}
func (s reportStore) capture(r *modelReport, base string, job, result auditResponse, data json.RawMessage) error {
	a := r.Audit
	a.Ref = identity("report", rand.Text())
	x := &storedAudit{Snapshot: *r, Data: data, Base: base, Task: job.ID, Report: result.Report}
	if result.URL == "/history?id="+job.ID && job.URL == result.URL {
		x.Link = result.URL
	}
	x.Snapshot.Fault = "已保存独立报告；账号核验或恢复未完成"
	if e := s.writeReport(x); e != nil {
		a.Ref = ""
		return e
	}
	return nil
}
func (x *storedAudit) trustedLink(now time.Time) string {
	a := x.Snapshot.Audit
	if a == nil || a.Document == nil || a.Document.Expires != 0 && a.Document.Expires <= now.Unix() || !reportPattern.MatchString(x.Task) || x.Task != x.Report || x.Link != "/history?id="+x.Task {
		return ""
	}
	engine := x.Snapshot.Engine
	if engine != "public" && engine != "local" || a.Public != (engine == "public") {
		return ""
	}
	base, e := auditBase(windowOptions{Address: x.Base, Engine: engine, Transfer: true})
	if e != nil || base != x.Base {
		return ""
	}
	return base + x.Link
}
func (b *modelBook) archive() reportStore { return recoveryStore(b.path).reports() }
func (b *modelBook) reportIndex(ref string) int {
	return slices.IndexFunc(b.history, func(r modelReport) bool { return ref != "" && r.Audit != nil && r.Audit.Ref == ref })
}
func (b *modelBook) report(ref string) (*storedAudit, error) {
	i := b.reportIndex(ref)
	if i < 0 {
		return nil, errReport
	}
	x, e := b.archive().loadReport(ref)
	if e != nil {
		return nil, e
	}
	r := b.history[i]
	if r.At != x.Snapshot.At || r.Platform != x.Snapshot.Platform || r.Target != x.Snapshot.Target || r.Model != x.Snapshot.Model || r.Protocol != x.Snapshot.Protocol || r.Engine != x.Snapshot.Engine {
		return nil, errReport
	}
	return x, nil
}
func (b *modelBook) finalizeAudit(r modelReport) {
	if r.Audit == nil || r.Audit.Ref == "" {
		return
	}
	s := b.archive()
	x, e := s.loadReport(r.Audit.Ref)
	if e == nil {
		x.Indexed = true
		x.Snapshot = r
		if r.Audit.Verification.RetryUntil == 0 {
			x.Binding = nil
		}
		e = s.writeReport(x)
	}
	if e != nil {
		b.message = errReport.Error()
	}
}
func (b *modelBook) removeReport(r modelReport) {
	if r.Audit == nil || !reportPattern.MatchString(r.Audit.Ref) {
		return
	}
	s := b.archive()
	if s.checkDirectory(false) != nil {
		return
	}
	if e := os.Remove(s.path(r.Audit.Ref)); e != nil && !os.IsNotExist(e) {
		b.message = "独立报告删除失败，请检查目录权限"
	}
}
func (b *modelBook) reconcileReports(clearAll bool) {
	s := b.archive()
	if e := s.checkDirectory(false); e != nil {
		if !os.IsNotExist(e) {
			b.message = errReport.Error()
		}
		return
	}
	files, e := os.ReadDir(s.dir)
	if e != nil {
		b.message = errReport.Error()
		return
	}
	var recovered []modelReport
	for _, f := range files {
		ref, ok := strings.CutSuffix(f.Name(), ".v1")
		if !ok || !reportPattern.MatchString(ref) {
			continue
		}
		if clearAll {
			if os.Remove(s.path(ref)) != nil {
				b.message = "部分独立报告未能删除"
			}
			continue
		}
		x, e := s.loadReport(ref)
		if e != nil {
			b.message = errReport.Error()
			continue
		}
		i := b.reportIndex(ref)
		if i < 0 && x.Indexed && len(b.history) >= historyLimit {
			b.removeReport(x.Snapshot)
			continue
		}
		if x.Cursor != nil && x.Cursor.Until <= time.Now().Unix() {
			x.Cursor = nil
			x.Snapshot.Audit.ReadUntil = 0
			if i >= 0 {
				b.history[i].Audit.ReadUntil = 0
			}
			if s.writeReport(x) != nil {
				b.message = errReport.Error()
			}
		}
		if x.Binding != nil && x.Binding.Until <= time.Now().Unix() {
			x.Binding = nil
			x.Snapshot.Audit.Verification.RetryUntil = 0
			if i >= 0 {
				b.history[i].Audit.Verification.RetryUntil = 0
			}
			if s.writeReport(x) != nil {
				b.message = errReport.Error()
			}
		}
		if i < 0 && x.Indexed {
			continue
		}
		if i < 0 {
			recovered = append(recovered, x.Snapshot)
		} else if !x.Indexed {
			b.finalizeAudit(b.history[i])
		}
	}
	if len(recovered) > 0 {
		b.history = append(b.history, recovered...)
		slices.SortStableFunc(b.history, func(a, c modelReport) int { return int(a.At - c.At) })
		var dropped []modelReport
		if n := len(b.history) - historyLimit; n > 0 {
			dropped = b.history[:n]
			b.history = b.history[n:]
		}
		if b.persist() {
			for _, r := range dropped {
				b.removeReport(r)
			}
			for _, r := range recovered {
				if b.reportIndex(r.Audit.Ref) >= 0 {
					b.finalizeAudit(r)
				}
			}
		}
	}
}

// Export a positive projection only. Never serialize storedAudit, Site,
// modelReport, IDs, references, receipts, secrets or arbitrary fault messages.
func (x *storedAudit) exportData(markdown bool) ([]byte, error) {
	r := x.Snapshot
	a := r.Audit
	v := a.Verification
	d := a.Document
	src := "本机 Chanshui"
	if a.Public {
		src = "官方公网 Chanshui"
	}
	meter := Fields{"state": v.State, "listed": v.Listed, "checked": v.Checked, "passed": v.Passed, "expected": d.Requests, "cost_reports": r.CostReports, "token_rows": v.TokenRows}
	if v.Listed {
		meter["found"] = v.Found
	}
	if r.CostReports > 0 {
		meter["verified_cost_usd"] = r.Cost
	}
	if v.TokenRows > 0 {
		meter["input_tokens"] = v.Input
		meter["output_tokens"] = v.Output
		meter["cache_read_tokens"] = v.CacheRead
		meter["cache_creation_tokens"] = v.CacheWrite
	}
	data, e := json.MarshalIndent(Fields{"source": src, "profile": a.Profile, "claimed_model": auditModel(r.Model), "protocol": r.Protocol, "normalized": d, "drawing": a.Drawing, "redacted_report": x.Data, "verification": meter}, "", "  ")
	if e != nil || !markdown {
		return data, e
	}
	f := d.Fingerprint
	requests := "未知"
	if d.Requests != nil {
		requests = fmt.Sprint(*d.Requests)
	}
	header := fmt.Sprintf("# Chanshui · 脱敏检测报告\n\n%s · %s\n\n声称模型：`%s`；最接近：`%s`。仅比较库内候选，数字权重与行为相似度（0–1）均非身份认证。\n\n账号核验：%s；逐条通过 %d，第三方报告 %s 次；未核验不等于零账单。\n\n## 归一化结果与脱敏原报告\n\n```json\n", src, a.Profile, first(auditModel(r.Model), "未知"), first(f.Top, "未知"), v.State, v.Passed, requests)
	return []byte(header + string(data) + "\n```\n"), nil
}
func (x *storedAudit) exportFile(dir string, md bool) (string, error) {
	data, e := x.exportData(md)
	if e != nil {
		return "", errReport
	}
	ext := "json"
	if md {
		ext = "md"
	}
	f, e := os.CreateTemp(dir, "QuotaPort-Chanshui-*."+ext)
	if e != nil {
		return "", errReport
	}
	_, e = f.Write(data)
	if f.Close() != nil || e != nil {
		os.Remove(f.Name())
		return "", errReport
	}
	return filepath.Base(f.Name()), nil
}
