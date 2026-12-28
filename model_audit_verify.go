package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// Stored only inside the report vault, only after the batch lease and
// isolation were verified. No API key, JWT, account label, raw request IDs,
// address or time-window matching. A local relay additionally pins every ID.
type auditBinding struct {
	Version, Seconds, Workers int
	Authority                 string `json:",omitempty"`
	CostOnly, Unknown         bool
	Proofs                    map[string]string `json:",omitempty"`
	checkpoint                func() error
	Prior                     *batchInventory `json:",omitempty"`
	next                      *batchInventory

	Origin                       string
	KeyID, Group, Account, Until int64
	Expected                     int
	Local                        []string `json:",omitempty"`
}

func auditOrigin(w windowConn) string {
	return identity("audit-site", w.Site.ID, w.Site.Root, w.Site.Platform, w.Version)
}
func (q *auditBinding) authorized(w windowConn, ref string) bool {
	return q.Origin == auditOrigin(w) && (q.Version == 0 || q.Version == 12 && q.Authority == identity("cost-authority", q.Origin, ref, w.Admin))
}
func (p *recoveryPlan) auditProof(r modelReport, ids []string) (*auditBinding, error) {
	if p.Key == nil || !p.Key.Created || p.Key.ID <= 0 || p.Conn.Group <= 0 || p.Before[p.Target].ID <= 0 || r.Requests < 1 || r.Requests > 100 || r.Requests != r.Audit.Reported {
		return nil, errReceipt
	}
	q := &auditBinding{Origin: auditOrigin(p.Conn), KeyID: p.Key.ID, Group: p.Conn.Group, Account: p.Before[p.Target].ID, Expected: r.Requests, Until: time.Now().Add(24 * time.Hour).Unix()}
	if !r.Audit.Public {
		for _, id := range ids {
			h := identity(r.Audit.Ref, "client:"+id)
			if !receiptID.MatchString(id) || slices.Contains(q.Local, h) {
				return nil, errReceipt
			}
			q.Local = append(q.Local, h)
		}
		if len(q.Local) != r.Requests {
			return nil, errReceipt
		}
	}
	return q, nil
}

type auditPage struct {
	Page, Pages, Total *int
	Items              []probeReceipt
}

func (p auditPage) valid(page int) bool {
	return p.Total != nil && p.Page != nil && p.Pages != nil && *p.Total >= 0 && *p.Page == page && *p.Pages >= 0 && *p.Pages <= 100 && p.Items != nil && (*p.Total == 0 && *p.Pages <= 1 && len(p.Items) == 0 || *p.Total > 0 && *p.Pages >= page && len(p.Items) > 0 && len(p.Items) <= 100)
}

var errAuditMissing = errors.New("用量尚不完整；未补发推理")
var errMixed = errors.New("发现其他账号或本轮以外的请求，不能归入目标账号")
var errDuplicate = errors.New("用量存在重复或不唯一的请求，不能归入目标账号")

func (q *auditBinding) list(ctx context.Context, w windowConn, ref string, v *auditVerification, live func() bool) (map[string]probeReceipt, error) {
	q.next = nil
	rows := map[string]probeReceipt{}
	all := map[string]probeReceipt{}
	previous := map[string]probeReceipt{}
	limit := q.Expected
	if q.Prior != nil {
		if q.Prior.Count < 1 || q.Prior.Count > (maxProbeBatch-1)*100 || q.Prior.Digest == "" {
			return nil, errReceipt
		}
		limit += q.Prior.Count
	}
	pages, total := 1, 0
	duplicate := false
	bad := false
	mixed := false
	for page := 1; page <= pages; page++ {
		if !live() || q.Until <= time.Now().Unix() {
			return nil, errAccountChanged
		}
		path := fmt.Sprintf("/api/v1/admin/usage?api_key_id=%d&exact_total=true&page=%d&page_size=100", q.KeyID, page)
		var d auditPage
		if e := w.request(ctx, "GET", path, nil, &d); e != nil {
			return nil, fmt.Errorf("读取账单列表：%w", e)
		}
		if !d.valid(page) {
			return nil, errReceipt
		}
		if page == 1 {
			pages = *d.Pages
			total = *d.Total
		} else if *d.Pages != pages || *d.Total != total {
			return nil, errAuditMissing
		}
		v.Listed = true
		for _, rec := range d.Items {
			if !receiptID.MatchString(rec.Request) {
				bad = true
				continue
			}
			if _, ok := all[rec.Request]; ok {
				duplicate = true
			}
			all[rec.Request] = rec
			if rec.Key != q.KeyID || rec.Group != q.Group || rec.Account <= 0 {
				bad = true
			} else if rec.Account != q.Account {
				if q.Prior == nil {
					mixed = true
				}
				previous[rec.Request] = rec
				continue
			} else if len(q.Local) > 0 && !slices.Contains(q.Local, identity(ref, rec.Request)) {
				mixed = true
			}
			rows[rec.Request] = rec
		}
		v.Found = len(rows)
		if mixed {
			return nil, errMixed
		}
		if bad {
			return nil, errReceipt
		}
		if q.Prior != nil && len(previous) > q.Prior.Count {
			return nil, errMixed
		}
		if total > limit || len(rows) > q.Expected {
			return nil, errDuplicate
		}
	}
	if duplicate {
		return nil, errDuplicate
	}
	if len(all) != total {
		return nil, errAuditMissing
	}
	if q.Prior != nil && inventoryOf(previous) != *q.Prior {
		return nil, errMixed
	}
	if len(rows) == q.Expected && q.Expected > 0 {
		next := inventoryOf(all)
		q.next = &next
	}
	return rows, nil
}
func verificationState(e error, v auditVerification) string {
	switch {
	case e == nil:
		return "complete"
	case errors.Is(e, errMixed):
		return "mixed"
	case errors.Is(e, errDuplicate):
		return "duplicate"
	case errors.Is(e, errAuditMissing):
		if v.Found > 0 {
			return "partial"
		}
		return "missing"
	case errors.Is(e, windowHTTPError(401)), errors.Is(e, windowHTTPError(403)), errors.Is(e, errAccountChanged):
		return "permission"
	case errors.Is(e, errReceipt), errors.Is(e, errPool):
		return "fields"
	default:
		return "interrupted"
	}
}

// Each worker returns evidence for one exact ID. Only the coordinator updates
// counters, the replay guard and the encrypted checkpoint, in stable ID order.
func (q *auditBinding) detail(ctx context.Context, w windowConn, id string, want probeReceipt, live func() bool) error {
	path := "/api/v1/admin/usage?exact_total=true&page=1&page_size=2&request_id=" + url.QueryEscape(id)
	for _, delay := range []time.Duration{0, 250 * time.Millisecond, 750 * time.Millisecond} {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if !live() || q.Until <= time.Now().Unix() {
			return errAccountChanged
		}
		var page auditPage
		if e := w.request(ctx, "GET", path, nil, &page); e != nil {
			return fmt.Errorf("核对账单明细：%w", e)
		}
		if !page.valid(1) {
			return errReceipt
		}
		if *page.Total == 0 {
			continue
		}
		if *page.Total != 1 || *page.Pages != 1 || len(page.Items) != 1 {
			return errDuplicate
		}
		got := page.Items[0]
		if got.Account > 0 && got.Account != q.Account {
			return errMixed
		}
		if !reflect.DeepEqual(got, want) {
			return errReceipt
		}
		return nil
	}
	return errAuditMissing
}
func (q *auditBinding) verify(parent context.Context, w windowConn, r *modelReport, live func() bool, seen *receiptWindow) (err error) {
	v := auditLimits{Verify: q.Seconds, Workers: q.Workers}.defaults()
	if !v.valid() {
		return errAuditLimits
	}
	w.usageRead = 60 * time.Second
	ctx, stop := context.WithTimeout(parent, time.Duration(v.Verify)*time.Second)
	defer stop()
	ctx, expire := context.WithDeadline(ctx, time.Unix(q.Until, 0))
	defer expire()
	a := r.Audit
	check := auditVerification{RetryUntil: q.Until, Plain: strings.HasPrefix(w.Site.Root, "http://")}
	r.Cost = 0
	r.CostReports = 0
	r.Receipts = nil
	r.Account = ""
	r.Metered = 0
	defer func() {
		if err != nil && context.Cause(ctx) == context.DeadlineExceeded {
			err = fmt.Errorf("只读核费达到时限：%w", err)
		}
		check.State = verificationState(err, check)
		if err == nil || check.State == "mixed" || check.State == "duplicate" || q.Until <= time.Now().Unix() {
			check.RetryUntil = 0
		}
		if check.State == "mixed" || check.State == "duplicate" || check.State == "fields" {
			q.Proofs = nil
			check.Passed = 0
			check.TokenRows = 0
			check.Input = 0
			check.Output = 0
			check.CacheRead = 0
			check.CacheWrite = 0
			r.Cost = 0
			r.CostReports = 0
		}
		a.Verification = check
	}()
	if w.cpa() || !q.authorized(w, r.Audit.Ref) || (!q.CostOnly || !q.Unknown) && (q.Expected != a.Reported || q.Expected != r.Requests) || q.Expected < 1 || q.Expected > 100 || q.Account <= 0 || q.KeyID <= 0 || q.Group <= 0 || q.Group != w.Group || !a.Public && len(q.Local) != q.Expected || len(q.Proofs) > q.Expected {
		return errReceipt
	}
	var rows map[string]probeReceipt
	for _, delay := range []time.Duration{0, 250 * time.Millisecond, 750 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second} {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		check.Listed = false
		check.Found = 0
		rows, err = q.list(ctx, w, a.Ref, &check, live)
		if err != nil && !errors.Is(err, errAuditMissing) {
			return err
		}
		if err == nil && (len(rows) == q.Expected || q.Unknown && len(rows) > 0) {
			break
		}
	}
	if err != nil {
		return err
	}
	want := "/v1/responses"
	if r.Protocol == chatProtocol {
		want = "/v1/chat/completions"
	}
	effective := ""
	ids := make([]string, 0, len(rows))
	fingerprints := map[string]string{}
	digests := map[string]string{}
	for id, rec := range rows {
		if rec.Model != r.Model || rec.Endpoint != want || rec.Mismatch || rec.Cost == nil || *rec.Cost < 0 || *rec.Cost >= 1e7 {
			return errReceipt
		}
		mapping := identity("sub-model", first(rec.Upstream, r.Model), rec.ResponseModel, rec.Channel)
		if effective != "" && effective != mapping {
			return errReceipt
		}
		effective = mapping
		digest := identity("audit-id", a.Ref, q.Origin, q.KeyID, q.Account, q.Group, id)
		digests[id] = digest
		fingerprints[digest] = identity("audit-row", digest, rec)
		ids = append(ids, id)
	}
	// A lost or mutated row invalidates the previous pass. Rebuild from the
	// newly fetched list only after each exact detail is checked again.
	for k, h := range q.Proofs {
		if fingerprints[k] != h {
			q.Proofs = nil
			break
		}
	}
	if q.Proofs == nil {
		q.Proofs = map[string]string{}
	}
	if len(rows) == 0 {
		return errAuditMissing
	}
	slices.Sort(ids)
	candidate := slices.Clone(*seen)
	collect := func(id string) error {
		rec := rows[id]
		if a.Public && !candidate.take(w.Site.Root, strings.TrimPrefix(id, "client:")) {
			return errDuplicate
		}
		check.Checked++
		check.Passed++
		if validTokens(rec.Input, rec.Output, rec.CacheRead, rec.CacheWrite) {
			check.TokenRows++
			check.Input += *rec.Input
			check.Output += *rec.Output
			check.CacheRead += *rec.CacheRead
			check.CacheWrite += *rec.CacheWrite
		}
		r.Cost += *rec.Cost
		r.CostReports++
		q.Proofs[digests[id]] = fingerprints[digests[id]]
		return nil
	}
	var pending []string
	for _, id := range ids {
		if q.Proofs[digests[id]] != "" {
			if e := collect(id); e != nil {
				return e
			}
		} else {
			pending = append(pending, id)
		}
	}
	for len(pending) > 0 {
		n := min(v.Workers, len(pending))
		group := pending[:n]
		pending = pending[n:]
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i, id := range group {
			wg.Add(1)
			go func() { defer wg.Done(); errs[i] = q.detail(ctx, w, id, rows[id], live) }()
		}
		wg.Wait()
		if !live() || q.Until <= time.Now().Unix() {
			return errAccountChanged
		}
		var firstErr error
		for i, id := range group {
			if e := errs[i]; e != nil {
				if errors.Is(e, errDuplicate) || errors.Is(e, errMixed) || errors.Is(e, errReceipt) {
					return e
				}
				if firstErr == nil {
					firstErr = e
				}
				continue
			}
			if e := collect(id); e != nil {
				return e
			}
		}
		if q.checkpoint != nil {
			check.State = "interrupted"
			a.Verification = check
			if e := q.checkpoint(); e != nil {
				return e
			}
		}
		if firstErr != nil {
			return firstErr
		}
	}
	// Always check the full set, including partial subtotals and resumed passes.
	end, e := q.list(ctx, w, a.Ref, &check, live)
	if e != nil {
		return e
	}
	if !live() || q.Until <= time.Now().Unix() {
		return errAccountChanged
	}
	if !reflect.DeepEqual(rows, end) {
		for id, rec := range rows {
			if !reflect.DeepEqual(rec, end[id]) {
				return errReceipt
			}
		}
		return errAuditMissing
	}
	if q.Unknown || check.Passed != q.Expected {
		return errAuditMissing
	}
	if a.Public {
		*seen = candidate
	}
	if q.CostOnly {
		return nil
	}
	for range q.Expected {
		r.Receipts = append(r.Receipts, r.Target)
	}
	r.Account = r.Target
	r.Channel = identity(r.Channel, effective)
	r.Fault = ""
	r.Incomplete = false
	r.Metered = check.TokenRows
	if !a.solo() {
		a.promote()
	}
	return nil
}
func (a *auditSummary) solo() bool {
	return a.Pelican && len(a.Sections) == 1 && a.Sections[0] == "pelican"
}
func (s reportStore) verifyBound(ctx context.Context, x *storedAudit, w windowConn, r *modelReport, live func() bool, seen *receiptWindow, auto bool) error {
	q := x.Binding
	// A crash never turns an interrupted run into a new chance to rate an account.
	q.checkpoint = func() error {
		x.Snapshot = *r
		if x.Snapshot.Fault == "" {
			x.Snapshot.Fault = "费用核验未完成，已保存只读断点"
		}
		return s.writeReport(x)
	}
	defer func() { q.checkpoint = nil }()
	for pass := 0; ; pass++ {
		err := q.verify(ctx, w, r, live, seen)
		if err == nil {
			return nil
		}
		if q.Version == 12 || r.Audit.API != "" {
			q.CostOnly = true
		}
		if e := q.checkpoint(); e != nil {
			return e
		}
		if !auto || pass > 0 || ctx.Err() != nil || r.Audit.Verification.RetryUntil == 0 || !(errors.Is(err, errAuditMissing) || retryAuditRead(err) || errors.Is(err, context.DeadlineExceeded)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}
func (b *modelBook) verifySaved(p probeInput) {
	if b.cancel != nil || b.blocked || !p.Confirm {
		return
	}
	x, e := b.report(p.ReportRef)
	if e != nil || x.Binding == nil || x.Binding.Until <= time.Now().Unix() || x.Snapshot.Audit.Verification.RetryUntil == 0 {
		b.message = "没有可用的本轮绑定，不能按时间猜测归属"
		return
	}
	q := x.Binding
	r := x.Snapshot
	var w windowConn
	for id, t := range b.sites() {
		if auditOrigin(windowConn{Site: t.site, Version: t.version}) != q.Origin {
			continue
		}
		w, e = b.windowConn(probeInput{Site: id, Model: r.Model, PlainHTTP: p.PlainHTTP, Window: windowOptions{Group: q.Group}})
		break
	}
	if e != nil || w.Admin == "" || w.cpa() || !q.authorized(w, r.Audit.Ref) {
		b.message = "原站点未连接、授权变化或明文传输未确认；未发起查询"
		return
	}
	live := func() bool {
		t := b.sites()[w.Site.ID]
		return t.key == w.Admin && !t.site.Disabled && t.site.ManageRoute && t.site.approved() && auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin && t.rows[r.Target].ID == q.Account
	}
	if !live() {
		b.message = "原站点或账号标识不可用，请先刷新并核实原站点"
		return
	}
	store := recoveryStore(b.path)
	if store.pending() {
		b.message = errPending.Error()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.step = 0
	b.message = "仅查询原站点已有用量，不补发推理…"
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
		if q.Version == 12 || r.Audit.API != "" {
			q.CostOnly = true
		}
		e = store.reports().verifyBound(ctx, x, w, &r, live, &b.receipts, p.Window.Times.AutoVerify)
		msg := "本轮用量全部核验通过"
		if q.CostOnly && e == nil {
			r.Fault = "仅补核费用，未补账号评分"
			msg = r.Fault
		}
		if e != nil {
			r.Fault = e.Error()
			msg = "复核未通过，独立报告仍可查看"
		}
		b.events <- probeEvent{replace: true, result: r, message: msg}
	}()
}

func validTokens(counts ...*int) bool {
	for _, n := range counts {
		if n == nil || *n < 0 || *n > 1e10 {
			return false
		}
	}
	return true
}

// A lost terminal report is not a zero bill. After verified revocation and
// restoration, look up only the just-issued key. No score, retry or inference.
func (b *modelBook) interruptedCost(parent context.Context, w windowConn, q *auditBinding, r *modelReport) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 8*time.Second)
	defer cancel()
	live := func() bool {
		t := b.sites()[w.Site.ID]
		return t.key == w.Admin && !t.site.Disabled && t.site.ManageRoute && t.site.approved() && auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin
	}
	trial := *r
	trial.Audit = &auditSummary{Public: r.Engine == "public", Ref: r.Channel}
	if trial.Audit.Public {
		rows, e := q.list(ctx, w, r.Channel, &auditVerification{}, live)
		if e != nil || len(rows) == 0 || len(rows) > 100 {
			return
		}
		q.Expected = len(rows)
		trial.Requests = len(rows)
	}
	trial.Audit.Reported = q.Expected
	if q.verify(ctx, w, &trial, live, &b.receipts) == nil {
		r.Cost = trial.Cost
		r.CostReports = trial.CostReports
		r.Requests = trial.Requests
	}
}

func (b *modelBook) checkAuditCost(ctx context.Context, s reportStore, w windowConn, q *auditBinding, r *modelReport, t auditLimits, interrupted bool) error {
	x, e := s.loadReport(r.Audit.Ref)
	if e != nil {
		return e
	}
	q.Version = 12
	q.Authority = identity("cost-authority", q.Origin, r.Audit.Ref, w.Admin)
	q.Seconds = t.defaults().Verify
	q.Workers = t.defaults().Workers
	if interrupted {
		q.CostOnly = true
		q.Until = time.Now().Add(24 * time.Hour).Unix()
		q.Unknown = true
		if n := r.Audit.Reported; n > 0 && n <= 100 && n == r.Requests && (r.Audit.Public || len(q.Local) == n) && r.Audit.Document.Status == "done" {
			q.Expected = n
			q.Unknown = false
		}
	}
	x.Binding = q
	r.Audit.Verification.RetryUntil = q.Until
	r.Audit.Verification.Plain = strings.HasPrefix(w.Site.Root, "http://")
	x.Snapshot = *r
	if e = s.writeReport(x); e != nil {
		return e
	}
	live := func() bool {
		t := b.sites()[w.Site.ID]
		return t.key == w.Admin && !t.site.Disabled && t.site.ManageRoute && t.site.approved() && auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin
	}
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		t.AutoVerify = false
	}
	if e = s.verifyBound(ctx, x, w, r, live, &b.receipts, t.AutoVerify); e != nil {
		return fmt.Errorf("只读核费：%w", e)
	}
	if q.CostOnly {
		return errors.New("已补核费用，未补账号评分")
	}
	return nil
}
