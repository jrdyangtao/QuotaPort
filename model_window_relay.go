package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errTrace = errors.New("CPA 追踪、目标或成功计数不符，无法确认实际命中；未评分")
var errRelay = errors.New("转发已关闭：请求超限、路径、参数或模型不符")
var traceStamp = regexp.MustCompile(`^[0-9]{14}$`)

// An ephemeral capability, not a transparent proxy. No forwarded headers,
// query strings, provider errors, arbitrary URLs, management API or redirects.
type auditRelay struct {
	slots                          chan struct{}
	check                          func() error
	embedded                       *embeddedBudget
	current                        atomic.Pointer[wireTrace]
	plan                           *recoveryPlan
	ctx                            context.Context
	cancel                         context.CancelFunc
	server                         *http.Server
	base, capability, secret, path string
	deadline                       int64
	limit                          int
	mu                             sync.Mutex
	active                         sync.WaitGroup
	stopped                        bool
	fault                          error
	requests                       int
	nativeCaps                     map[int]int
	quick                          bool
	ids                            []string
	seen                           *receiptWindow
}

func newRelay(ctx context.Context, p *recoveryPlan, in probeInput, secret string, seen *receiptWindow) (*auditRelay, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, errRelay
	}
	child, cancel := context.WithCancel(ctx)
	r := &auditRelay{plan: p, ctx: child, cancel: cancel, base: "http://" + l.Addr().String(), secret: secret, capability: "sk-qp-" + rand.Text() + rand.Text(), path: "/v1/chat/completions", deadline: time.Now().Add(in.Window.accountTime(p.Conn.cpa())).Unix(), limit: in.Window.Limit, seen: seen}

	if end, ok := ctx.Deadline(); ok {
		r.deadline = min(r.deadline, end.Unix())
	}
	if p.Key != nil && p.Key.Expires > 0 {
		r.deadline = min(r.deadline, p.Key.Expires)
	}
	if (in.Window.Engine == "local" || in.Window.Engine == quickEngine) && in.Window.API != "" {
		r.check = in.check
	}
	r.quick = in.Window.Engine == quickEngine
	if in.Window.API == "web" && in.Window.Concurrency >= 1 && in.Window.Concurrency <= 32 {
		r.slots = make(chan struct{}, in.Window.Concurrency)
	}
	if in.Window.Engine == embeddedEngine {
		r.embedded = newEmbeddedBudget(in.Window, func() bool { return in.check != nil && in.check() == nil })
	}
	if in.Window.Engine == "native" {

		n := in.Native
		c := n.counts()
		r.nativeCaps = map[int]int{bankOutputLimit: c[0] + c[2], fullOutputLimit: c[3] + c[4] + c[5]}
		if in.Native.Draw && in.Native.DrawConsent {
			r.nativeCaps[artOutputLimit] = 1
		}
	}
	if in.Protocol == responsesProtocol {
		r.path = "/v1/responses"
	}
	r.server = &http.Server{Handler: r, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: limits(ctx).outsideTotal + 5*time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
	go func() {
		if e := r.server.Serve(l); e != nil && !errors.Is(e, http.ErrServerClosed) {
			r.fail(errRelay)
		}
	}()
	return r, nil
}
func (r *auditRelay) fail(e error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fault == nil && !r.stopped && r.ctx.Err() == nil {
		if t := r.current.Load(); t != nil {
			if e = t.fail(e); e == nil {
				return
			}
		}
		r.fault = e
		r.cancel()
	}
}
func (r *auditRelay) close() {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.cancel()
	r.server.Close()
	r.active.Wait()
}
func (r *auditRelay) ServeHTTP(out http.ResponseWriter, req *http.Request) {
	if req.Method != "POST" || req.RequestURI != r.path || req.Host != strings.TrimPrefix(r.base, "http://") || len(req.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+r.capability)) != 1 || req.Header.Get("Origin") != "" || req.Header.Get("Content-Encoding") != "" {
		out.WriteHeader(403)
		return
	}
	r.mu.Lock()
	if r.stopped || r.ctx.Err() != nil || time.Now().Unix() >= r.deadline || r.requests >= r.limit {
		r.mu.Unlock()
		out.WriteHeader(429)
		return
	}
	r.active.Add(1)
	r.mu.Unlock()
	defer r.active.Done()
	if r.slots != nil {
		select {
		case r.slots <- struct{}{}:
			defer func() { <-r.slots }()
		case <-r.ctx.Done():
			return
		case <-req.Context().Done():
			return
		}
	}
	if b := r.embedded; b != nil {
		select {
		case b.slots <- struct{}{}:
			defer func() { <-b.slots }()
		case <-r.ctx.Done():
			return
		case <-req.Context().Done():
			r.fail(errRelay)
			return
		}
	}

	// An authenticated policy violation is fatal for this target. Unauthenticated
	// loopback traffic above cannot cancel a legitimate audit.
	badBody := func() {
		if r.embedded != nil {
			r.fail(errRelay)
		}
		out.WriteHeader(400)
	}
	raw, e := io.ReadAll(http.MaxBytesReader(out, req.Body, 2<<20))
	var fields Fields
	if e != nil || !uniqueJSON(raw) || json.Unmarshal(raw, &fields) != nil || fields["model"] != r.plan.Conn.Model || fields["store"] == true || r.nativeCaps != nil && fields["store"] != false || fields["background"] != nil || fields["webhook_url"] != nil || fields["n"] != nil && fields["n"] != float64(1) {
		badBody()
		return
	}
	caps, capValue := 0, 0
	for _, k := range []string{"max_tokens", "max_output_tokens", "max_completion_tokens"} {
		if v, ok := fields[k]; ok {
			n, ok := v.(float64)
			if !ok || n <= 0 || n > 32768 || n != float64(int(n)) {
				badBody()
				return
			}
			caps++
			capValue = int(n)
		}
	}
	if caps != 1 {
		badBody()
		return
	}
	if r.embedded != nil {
		raw, e = embeddedBody(fields)
		if e != nil || !r.embedded.enhanced && capValue > 16384 {
			badBody()
			return
		}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	stop := context.AfterFunc(req.Context(), func() {
		cancel()
		if r.embedded != nil {
			r.fail(errRelayWrite)
		}
	})
	defer stop()
	t := r.current.Load()
	if t == nil {
		t = &wireTrace{start: time.Now()}
	}
	// A closed downstream or an intentional shutdown is never an upstream fault.
	fail := func(e error) {
		if req.Context().Err() == nil && r.ctx.Err() == nil {
			r.fail(e)
		}
	}
	admit, finish := context.WithTimeoutCause(ctx, limits(ctx).admission, errAdmission)
	until, _ := admit.Deadline()
	leg := t.leg("中继准入", 0, limits(ctx).admission)
	t.phase(leg, "准入复核", until, 0)
	t.stage("中继 · 准入复核", until)
	e = r.plan.exclusive(admit, false)
	if e == nil && r.check != nil {
		e = r.check()
		if e == nil && !r.plan.Conn.cpa() {
			e = r.plan.checkLease(admit)
		}
	}
	if e == nil && r.embedded != nil {
		r.mu.Lock()
		n := r.requests
		r.mu.Unlock()
		e = r.embedded.debit(admit, r.plan, raw, r.limit, n)
	}
	if admit.Err() != nil {
		t.category(leg, deadlineClass(admit))
		e = stopped(admit)
	}
	finish()
	if e != nil {
		fail(e)
		out.WriteHeader(409)
		return
	}
	r.mu.Lock()
	if r.embedded != nil && time.Until(time.Unix(r.deadline, 0)) < 5*time.Second {
		r.mu.Unlock()
		r.fail(errEmbeddedLimit)
		out.WriteHeader(429)
		return
	}
	if r.embedded != nil && !r.embedded.live() {
		r.mu.Unlock()
		r.fail(errAccountChanged)
		out.WriteHeader(409)
		return
	}
	if r.requests >= r.limit || ctx.Err() != nil || req.Context().Err() != nil || r.stopped || time.Now().Unix() >= r.deadline {
		r.mu.Unlock()
		out.WriteHeader(429)
		return
	}
	if r.nativeCaps != nil {
		if r.nativeCaps[capValue] <= 0 {
			r.mu.Unlock()
			out.WriteHeader(400)
			return
		}
		r.nativeCaps[capValue]--
	}
	r.requests++
	r.mu.Unlock()
	h, e := http.NewRequestWithContext(ctx, "POST", r.plan.Conn.Site.Root+r.path, bytes.NewReader(raw))
	if e != nil {
		r.fail(errAddress)
		out.WriteHeader(502)
		return
	}
	h.Header.Set("Authorization", "Bearer "+r.secret)
	h.Header.Set("Content-Type", "application/json")
	if r.nativeCaps != nil || r.quick || fields.flag("stream") {
		h.Header.Set("Accept", acceptFormat(fields.flag("stream")))
	}
	client := inferenceClient(ctx, false)
	defer client.CloseIdleConnections()
	res, e := timedSend(ctx, client, h, t, false)
	if e != nil {
		fail(e)
		out.WriteHeader(502)
		return
	}
	defer res.Body.Close()
	// Pin an exact returned receipt even for a rejected/billed request. Do not
	// expose arbitrary provider headers, bodies or IDs to the downstream.
	captureErr := r.capture(res.Header)
	if res.StatusCode != 200 {
		fail(fmt.Errorf("站点上游 · %w", inferenceFault(res.StatusCode, false)))
		out.WriteHeader(502)
		return
	}
	if e = captureErr; e != nil {
		fail(e)
		out.WriteHeader(502)
		return
	}
	mime := "application/json"
	if strings.EqualFold(strings.TrimSpace(strings.SplitN(res.Header.Get("Content-Type"), ";", 2)[0]), "text/event-stream") {
		mime = "text/event-stream"
	}
	out.Header().Set("Content-Type", mime)
	out.Header().Set("Cache-Control", "no-store")
	out.Header().Set("X-Content-Type-Options", "nosniff")
	out.WriteHeader(http.StatusOK)
	if http.NewResponseController(out).Flush() != nil {
		fail(errRelayWrite)
		return
	}
	// Deliver SSE incrementally; retain only enough tail to catch a reflected
	// credential spanning two network reads. Never buffer an entire stream.
	if e = relayStream(out, res.Body, r.secret, r.capability, r.plan.Conn.Admin, r.plan.Conn.User); e != nil {
		fail(e)
	}
}

var errRelayWrite = errors.New("中继到本机 · 写入正文或刷新响应失败")

func relayStream(out http.ResponseWriter, in io.Reader, secrets ...string) error {
	buf := make([]byte, 32768)
	var tail []byte
	total := 0
	for {
		n, e := in.Read(buf)
		total += n
		if total > 12<<20 {
			return errRelay
		}
		data := append(tail, buf[:n]...)
		keep := 0
		for _, secret := range secrets {
			if secret == "" {
				continue
			}
			if bytes.Contains(data, []byte(secret)) {
				return errRelay
			}
			if e == nil {
				for i := min(len(data), len(secret)-1); i > keep; i-- {
					if bytes.HasSuffix(data, []byte(secret[:i])) {
						keep = i
						break
					}
				}
			}
		}
		if len(data) > keep {
			if _, err := out.Write(data[:len(data)-keep]); err != nil {
				return errRelayWrite
			}
			if http.NewResponseController(out).Flush() != nil {
				return errRelayWrite
			}
		}
		tail = append([]byte(nil), data[len(data)-keep:]...)
		if e == io.EOF && total > 0 {
			return nil
		}
		if e != nil {
			if f, ok := e.(bodyFault); ok {
				return f.error
			}
			return errors.New("站点上游 · 正文为空或断流")
		}
	}
}
func (r *auditRelay) capture(h http.Header) error {
	w := r.plan.Conn
	header := "X-Client-Request-ID"
	if w.cpa() {
		header = "X-CPA-TRACE-ID"
	}
	ids := h.Values(header)
	if len(ids) != 1 {
		if w.cpa() {
			return errTrace
		}
		return errReceipt
	}
	id := ids[0]
	if w.cpa() {
		index := r.plan.Before[r.plan.Target].Index
		stamp, rest, ok := strings.Cut(id, "-")
		suffix, exact := strings.CutPrefix(rest, index+"-")
		if !ok || !exact || !traceStamp.MatchString(stamp) || !receiptID.MatchString(suffix) {
			return errTrace
		}
		for other, m := range r.plan.Before {
			if other != r.plan.Target && strings.HasPrefix(rest, m.Index+"-") {
				return errTrace
			}
		}
		id = suffix
	} else if !receiptID.MatchString(id) {
		return errReceipt
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.seen.take(w.Site.Root, id) {
		return errReceipt
	}
	r.ids = append(r.ids, id)
	return nil
}
func (p *recoveryPlan) checkCPA(ctx context.Context, r *modelReport) error {
	for attempt := 0; attempt < 4; attempt++ {
		live, e := p.Conn.read(ctx, false, p.Before)
		if e != nil {
			return e
		}
		if e = p.verify(live); e != nil {
			return e
		}
		for k, old := range p.Before {
			if old.Relevant && (live[k].Failed != old.Failed || k != p.Target && live[k].Success != old.Success) {
				return errTrace
			}
		}
		diff := live[p.Target].Success - p.Before[p.Target].Success
		if diff == int64(r.Requests) {
			for range r.Requests {
				r.Receipts = append(r.Receipts, p.Target)
			}
			return nil
		}
		if diff < 0 || diff > int64(r.Requests) {
			return errTrace
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return errTrace
}

// A public auditor cannot send its trace headers to a loopback relay. Only
// consider exact, unambiguous per-key usage, then re-query every request ID
// without a target filter so a conflicting account cannot be hidden.
func (p *recoveryPlan) keyUsage(ctx context.Context, r *modelReport) ([]string, error) {
	path := fmt.Sprintf("/api/v1/admin/usage?api_key_id=%d&exact_total=true&page=1&page_size=100", p.Key.ID)
	for attempt := 0; attempt < 5; attempt++ {
		var d struct {
			Page, Pages int
			Total       *int
			Items       []probeReceipt
		}
		if e := p.Conn.request(ctx, "GET", path, nil, &d); e != nil {
			return nil, e
		}
		if d.Total == nil || d.Page != 1 || d.Pages > 1 || *d.Total != len(d.Items) || len(d.Items) > r.Requests {
			return nil, errReceipt
		}
		var ids []string
		for _, v := range d.Items {
			id, ok := strings.CutPrefix(v.Request, "client:")
			if !ok || !receiptID.MatchString(id) || v.Key != p.Key.ID || v.Group != p.Conn.Group || v.Account != p.Before[p.Target].ID {
				return nil, errReceipt
			}
			ids = append(ids, id)
		}
		if len(ids) == r.Requests && d.Pages == 1 {
			return ids, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, errReceipt
}
func (p *recoveryPlan) checkSub(ctx context.Context, in probeInput, r *modelReport, localIDs []string, seen *receiptWindow) error {
	ids, e := p.keyUsage(ctx, r)
	if e != nil {
		return e
	}
	expected := map[string]bool{}
	for _, id := range localIDs {
		expected[id] = true
	}
	var round receiptWindow
	if in.Window.Engine == "public" {
		round = *seen
		defer func() { *seen = round }()
	}
	site := p.Conn.snapshot()
	site.rows = map[string]Row{p.Target: {ID: p.Before[p.Target].ID}}
	s := usageProbe{strict: true, site: site, target: p.Target, live: func(mark string) bool { return mark == p.Target }, seen: &round}
	q := probeInput{Model: in.Model, Protocol: in.Protocol, Endpoint: p.Conn.Site.Root, Dedicated: true, binding: &subBinding{p.Conn.Group, p.Key.ID}, check: func() error { return ctx.Err() }}
	client := probeClient()
	defer client.CloseIdleConnections()
	for _, id := range ids {
		if in.Window.Engine != "public" && !expected[id] {
			return errReceipt
		}
		delete(expected, id)
		h := http.Header{}
		h.Set("X-Client-Request-ID", id)
		if e = s.match(ctx, client, q, h, r); e != nil {
			return e
		}
	}
	if len(expected) != 0 || len(r.Receipts) != r.Requests || r.CostReports != r.Requests {
		return errReceipt
	}
	r.Channel = identity(r.Channel, s.effective)
	return nil
}
