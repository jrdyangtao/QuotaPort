package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Only this projection crosses the bridge. Matched positions refer to the
// actual send order, never to the order of the usage list.
type nativeVerification struct {
	State, Ref             string
	Attempted, Plain       bool
	Found, Checked, Passed int
	Matched                []int `json:",omitempty"`
	RetryUntil             int64 `json:",omitempty"`
}

func (r modelReport) nativeStep(i int) string {
	v := r.NativeCheck
	switch {
	case i >= r.Requests:
		return "未转发"
	case slices.Contains(v.Matched, i+1):
		return "精确匹配用量"
	case !v.Attempted:
		return "未执行核验"
	default:
		return "已尝试，归属未知"
	}
}

var errNativePartial = fmt.Errorf("原生核验未完整匹配 · %w", errAuditMissing)

// The short-lived binding contains no token, endpoint, raw request ID, prompt
// or response. Local hashes are salted per run. A missing header is never
// filled from the remaining rows, their order or their timestamps.
type nativeBinding struct {
	auditBinding
	Seal string
}

func nativeSeal(r modelReport, ref string) string {
	if r.Quick != nil {
		return identity("quick-1", ref, r.At, r.SiteScope, r.Model, r.Protocol, r.Target, r.Requests, r.Engine, r.Quick.quickOptions, r.Quick.Planned)
	}
	return identity("native-v5", ref, r.At, r.SiteScope, r.Model, r.Protocol, r.Target, r.Requests)
}
func (p *recoveryPlan) pinNative(r *modelReport, ids []string) {
	v := &nativeVerification{State: "unverified", Plain: strings.HasPrefix(p.Conn.Site.Root, "http://")}
	r.NativeCheck = v
	if p.Key == nil || !p.Key.Created || p.Key.ID <= 0 || p.Conn.Group <= 0 || p.Before[p.Target].ID <= 0 || r.Requests < 1 || r.Requests > 18 || len(ids) > r.Requests {
		return
	}
	v.Ref = identity("native", rand.Text())
	q := &nativeBinding{auditBinding: auditBinding{Origin: auditOrigin(p.Conn), KeyID: p.Key.ID, Group: p.Conn.Group, Account: p.Before[p.Target].ID, Expected: r.Requests, Until: time.Now().Add(time.Hour).Unix()}, Seal: nativeSeal(*r, v.Ref)}
	for _, id := range ids {
		d := identity(v.Ref, "client:"+id)
		if !receiptID.MatchString(id) || slices.Contains(q.Local, d) {
			return
		}
		q.Local = append(q.Local, d)
	}
	r.proof = q
}
func (q *nativeBinding) valid(w windowConn, r modelReport) bool {
	v := r.NativeCheck
	return v != nil && reportPattern.MatchString(v.Ref) && q != nil && q.Seal == nativeSeal(r, v.Ref) &&
		q.Until > time.Now().Unix() && q.Origin == auditOrigin(w) && !w.cpa() && q.Group == w.Group && q.KeyID > 0 && q.Account > 0 &&
		q.Expected == r.Requests && r.Requests > 0 && r.Requests <= 18 && len(q.Local) <= r.Requests &&
		siteScope(w.Site) == r.SiteScope && w.Model == r.Model && (r.Engine == "native" && r.Quick == nil || r.Engine == quickEngine && r.Quick != nil) && r.Binding == "window" &&
		r.Target != "" && (r.Protocol == chatProtocol || r.Protocol == responsesProtocol)
}
func (q *nativeBinding) verifyNative(parent context.Context, w windowConn, r *modelReport, live func() bool) (err error) {
	if !q.valid(w, *r) || !live() {
		return errAccountChanged
	}
	ctx, stop := context.WithDeadline(parent, minTime(time.Now().Add(8*time.Second), time.Unix(q.Until, 0)))
	defer stop()
	v := r.NativeCheck
	*v = nativeVerification{Ref: v.Ref, Plain: v.Plain, Attempted: true}
	r.Receipts = nil
	r.Cost = 0
	r.CostReports = 0
	r.Account = ""
	var cost float64
	var matched []int
	defer func() {
		v.State = verificationState(err, auditVerification{Found: len(matched)})
		if v.State == "missing" && v.Found > 0 {
			v.State = "unknown"
		}
		if err == nil || err == errNativePartial {
			v.Matched = matched
			v.Passed = len(matched)
			r.CostReports = len(matched)
			r.Cost = cost
		}
		if err != nil && v.State != "mixed" && v.State != "duplicate" && v.State != "fields" && q.Until > time.Now().Unix() {
			v.RetryUntil = q.Until
		}
	}()
	// Exact per-key inventory, then an unfiltered unique ID lookup, then a
	// second stable inventory. No use of live inference or key-management APIs.
	list := q.auditBinding
	list.Local = nil
	var rows map[string]probeReceipt
	var av auditVerification
	for _, delay := range []time.Duration{0, 200 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond} {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		rows, err = list.list(ctx, w, v.Ref, &av, live)
		v.Found = av.Found
		if err != nil {
			return err
		}
		if len(rows) >= len(q.Local) {
			break
		}
	}
	want := "/v1/chat/completions"
	if r.Protocol == responsesProtocol {
		want = "/v1/responses"
	}
	effective := ""
	unknown := 0
	for _, id := range slices.Sorted(maps.Keys(rows)) {
		rec := rows[id]
		suffix, ok := strings.CutPrefix(id, "client:")
		if !ok || !receiptID.MatchString(suffix) || rec.Model != r.Model || rec.Endpoint != want || rec.Mismatch {
			return errReceipt
		}
		idx := slices.Index(q.Local, identity(v.Ref, id))
		if idx < 0 {
			unknown++
			if unknown > q.Expected-len(q.Local) {
				return errMixed
			}
			continue
		}
		if !live() || ctx.Err() != nil || q.Until <= time.Now().Unix() {
			return errAccountChanged
		}
		var page auditPage
		if e := w.request(ctx, "GET", "/api/v1/admin/usage?exact_total=true&page=1&page_size=2&request_id="+url.QueryEscape(id), nil, &page); e != nil {
			return e
		}
		v.Checked++
		if !page.valid(1) {
			return errReceipt
		}
		if *page.Total == 0 {
			continue
		}
		if *page.Total != 1 || *page.Pages != 1 || len(page.Items) != 1 {
			return errDuplicate
		}
		if !reflect.DeepEqual(page.Items[0], rec) {
			return errMixed
		}
		mapping := identity("sub-model", first(rec.Upstream, r.Model), rec.ResponseModel, rec.Channel)
		if effective != "" && mapping != effective {
			return errMixed
		}
		effective = mapping
		if rec.Cost == nil {
			continue
		}
		if *rec.Cost < 0 || *rec.Cost >= 1e7 {
			return errReceipt
		}
		cost += *rec.Cost
		matched = append(matched, idx+1)
	}
	end, e := list.list(ctx, w, v.Ref, &av, live)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(end, rows) || !live() || ctx.Err() != nil || q.Until <= time.Now().Unix() {
		return errReceipt
	}
	if len(matched) != r.Requests {
		return errNativePartial
	}
	q.next = list.next
	// A later lookup must never undo an interrupted run or restore a score.
	if r.Fault == "" && r.RecoveryFault == "" && !r.Incomplete {
		r.Account = r.Target
		for range r.Requests {
			r.Receipts = append(r.Receipts, r.Target)
		}
		r.Channel = identity(r.Channel, effective)
	}
	return nil
}
func (s reportStore) nativePath(ref string) string { return filepath.Join(s.dir, ref+".nv5") }
func (s reportStore) saveNative(ref string, q *nativeBinding) error {
	if !reportPattern.MatchString(ref) || s.checkDirectory(true) != nil {
		return errReport
	}
	box, e := s.box(true)
	if e != nil {
		return errReport
	}
	plain, e := json.Marshal(q)
	if e != nil {
		return errReport
	}
	defer clear(plain)
	path := s.nativePath(ref)
	if s.write(path, box.Seal(nil, nil, plain, []byte(path)), true) != nil || s.sync() != nil {
		return errReport
	}
	return nil
}
func (s reportStore) loadNative(ref string) *nativeBinding {
	if !reportPattern.MatchString(ref) || s.checkDirectory(false) != nil {
		return nil
	}
	path := s.nativePath(ref)
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || !privateOwner(st) || st.Size() > 16384 {
		return nil
	}
	enc, e := io.ReadAll(io.LimitReader(f, 16385))
	if e != nil {
		return nil
	}
	box, e := s.box(false)
	if e != nil {
		return nil
	}
	plain, e := box.Open(nil, nil, enc, []byte(path))
	if e != nil {
		return nil
	}
	defer clear(plain)
	var q nativeBinding
	if json.Unmarshal(plain, &q) != nil || q.Until <= time.Now().Unix() {
		return nil
	}
	return &q
}
func (b *modelBook) forgetNative(ref string) bool {
	s := b.archive()
	if !reportPattern.MatchString(ref) {
		return false
	}
	if e := s.checkDirectory(false); e != nil {
		return os.IsNotExist(e)
	}
	if e := os.Remove(s.nativePath(ref)); e != nil && !os.IsNotExist(e) {
		b.message = "复核绑定清除失败，请检查目录权限"
		return false
	}
	return true
}

// A suspended application prunes on wake or next open. The validity check
// above never relies on the timer for enforcing the binding expiry.
func (b *modelBook) expireNative(now int64) {
	if b.cancel != nil || b.blocked || now < b.nextPrune {
		return
	}
	b.nextPrune = now + 60
	for i := range b.history {
		v := b.history[i].NativeCheck
		if v != nil && v.RetryUntil > 0 && v.RetryUntil <= now && b.forgetNative(v.Ref) {
			v.RetryUntil = 0
		}
	}
}
func (b *modelBook) pruneNative() {
	s := b.archive()
	if s.checkDirectory(false) != nil {
		return
	}
	entries, e := os.ReadDir(s.dir)
	if e != nil {
		return
	}
	keep := map[string]bool{}
	for i := range b.history {
		v := b.history[i].NativeCheck
		if v != nil && v.RetryUntil > time.Now().Unix() {
			keep[v.Ref] = true
		}
	}
	for _, f := range entries {
		if ref, ok := strings.CutSuffix(f.Name(), ".nv5"); ok && !keep[ref] {
			b.forgetNative(ref)
		}
	}
}
func (b *modelBook) nativeIndex(ref string) int {
	for i, r := range b.history {
		if r.NativeCheck != nil && r.NativeCheck.Ref == ref && ref != "" {
			return i
		}
	}
	return -1
}
func (b *modelBook) nativeReview(action string, p probeInput) {
	if b.cancel != nil || b.blocked || !p.Confirm {
		return
	}
	i := b.nativeIndex(p.ReportRef)
	if i < 0 {
		return
	}
	b.area = "window"
	if action == "nativeForget" {
		if b.forgetNative(p.ReportRef) {
			b.history[i].NativeCheck.RetryUntil = 0
			b.message = "本轮复核绑定已清除"
			b.persist()
		}
		return
	}
	r := b.history[i]
	v := *r.NativeCheck
	r.NativeCheck = &v
	r.Steps = slices.Clone(r.Steps)
	q := b.archive().loadNative(p.ReportRef)
	store := recoveryStore(b.path)
	if q == nil || v.RetryUntil != q.Until || store.pending() {
		b.message = "绑定已失效或有待恢复项，未查询"
		return
	}
	var w windowConn
	for id, t := range b.sites() {
		if auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin {
			var e error
			w, e = b.windowConn(probeInput{Site: id, Model: r.Model, PlainHTTP: p.PlainHTTP, Window: windowOptions{Group: q.Group}})
			if e != nil {
				b.message = e.Error()
				return
			}
			break
		}
	}
	live := func() bool {
		t := b.sites()[w.Site.ID]
		return t.key == w.Admin && t.key != "" && !t.site.Disabled && t.site.ManageRoute && t.site.approved() && auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin && t.rows[r.Target].ID == q.Account
	}
	if !q.valid(w, r) || !live() {
		b.message = "原站点、管理权限或账号不符；请刷新后复核，未查询"
		return
	}
	ctx, cancel := interactiveContext()
	b.cancel = cancel
	b.step = 0
	b.message = "只读核对原站用量，不补发推理…"
	go func() {
		defer cancel()
		unlock, e := store.lock()
		if e != nil {
			b.events <- probeEvent{err: e}
			return
		}
		if store.pending() {
			unlock()
			b.events <- probeEvent{err: errPending}
			return
		}
		e = q.verifyNative(ctx, w, &r, live)
		unlock()
		msg := "用量已匹配，原检测结论不变"
		if e != nil {
			msg = "只读复核未完整通过，未补发推理"
			if ctx.Err() != nil {
				msg = stopped(ctx).Error() + " · 只读复核中止，未发推理"
			}
		}
		b.events <- probeEvent{replace: true, result: r, message: msg}
	}()
}
