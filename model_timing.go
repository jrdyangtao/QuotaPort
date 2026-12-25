package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"
)

// The loopback timer starts *before* admission and the upstream dial. Allow
// admission + dial + TLS + header, not just the two header timeouts.
type wireLimits struct{ admission, insideHead, insideTotal, outsideHead, outsideTotal time.Duration }

func limits(ctx context.Context) wireLimits {
	if v, ok := ctx.Value(limitFixture{}).(wireLimits); ok {
		return v
	}
	return wireLimits{12 * time.Second, 180 * time.Second, 240 * time.Second, 225 * time.Second, 285 * time.Second}
}

type limitFixture struct{}

var (
	errSleep       = errors.New("检测到休眠或系统时钟跳变，已停止")
	errUserStop    = errors.New("用户主动取消，已发请求可能计费")
	errAccountTime = errors.New("单账号检测时限已到")
	errBatchTime   = errors.New("维护批次时限已到")
	errSessionTime = errors.New("用户会话剩余授权不足，已预留撤权恢复时间")
	errKeyTime     = errors.New("临时 Key 剩余授权不足，未延长授权")
	errBudget      = errors.New("本题可用时间不足或已耗尽，已为余题和收尾预留时间；未补发推理")
	errAdmission   = errors.New("中继准入复核超时，未发往站点")
)

func stopped(ctx context.Context) error {
	switch cause := context.Cause(ctx); cause {
	case nil:
		return nil
	case context.Canceled:
		return errors.New("已取消")
	case context.DeadlineExceeded:
		return errors.New("检测超时")
	case errSleep, errUserStop, errAccountTime, errBatchTime, errSessionTime, errKeyTime, errBudget, errAdmission:
		return cause
	default:
		return errors.New("检测中止")
	}
}
func interactiveContext() (context.Context, context.CancelFunc) {
	ctx, stop := context.WithCancelCause(context.Background())
	return ctx, func() { stop(errUserStop) }
}
func nativeTime(n nativeOptions) time.Duration {
	return min(8*time.Minute, 285*time.Second+time.Duration(n.budget()-1)*90*time.Second)
}
func reserve(remaining int) time.Duration {
	return time.Duration(10+5*max(0, remaining-1)) * time.Second
}

// Published by value. Only an opaque local target selector and UI-safe
// constants cross the bridge. No worker blocks restoration on UI backpressure.
type probePulse struct {
	Site, Target, Model, Protocol, Stage, Requested, Kind string
	Number, Count, Step, Total, HTTP, PartStep, PartTotal int
	Started, Until                                        int64
}
type wireTrace struct {
	timing                       limitEvidence
	bound                        time.Time
	source                       string
	mu                           sync.Mutex
	pulse                        probePulse
	publish                      func(probePulse)
	start, cap                   time.Time
	head, body                   *int64
	headerAt, bodyAt, finishedAt time.Time
	deadlineAt                   time.Time
	deadlineSource               string
	status                       int
	cause                        error
	finished                     bool
}

func (t *wireTrace) stage(s string, until time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	if !t.cap.IsZero() && (until.IsZero() || t.cap.Before(until)) {
		until = t.cap
	}
	t.pulse.Stage = s
	t.pulse.Until = until.UnixMilli()
	t.pulse.HTTP = t.status
	if t.publish != nil {
		t.publish(t.pulse)
	}
}
func (t *wireTrace) mark(code int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ms := time.Since(t.start).Milliseconds()
	if t.finished {
		return
	}
	if code > 0 {
		t.status = code
		t.head = &ms
		t.headerAt = time.Now()
	} else if t.body == nil {
		t.body = &ms
		t.bodyAt = time.Now()
	}
}
func (t *wireTrace) fail(e error) error {
	if t == nil {
		return e
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cause == nil && !t.finished {
		t.cause = e
	}
	return t.cause
}
func (t *wireTrace) end(s *probeStep, e error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished = true
	t.finishedAt = time.Now()
	timing := t.timing
	timing.Legs = append([]legEvidence(nil), t.timing.Legs...)
	for i := range timing.Legs {
		timing.Legs[i].reads = nil
	}
	s.Timing = &timing
	s.HTTP = t.status
	s.HeaderMS = t.head
	s.BodyMS = t.body
	if t.cause != nil {
		e = t.cause
	}
	s.diagnose(e)
	s.Diagnostics = t.responseDiagnostics(s, e)
	return e
}

func (t *wireTrace) responseDiagnostics(s *probeStep, e error) *responseDiagnostics {
	if t == nil || t.start.IsZero() {
		return nil
	}
	now := t.finishedAt
	if now.IsZero() {
		now = time.Now()
	}
	d := &responseDiagnostics{Stages: map[string]responseStage{}, ActualMS: max(int64(0), now.Sub(t.start).Milliseconds()), DeadlineSource: t.deadlineSource}
	if d.DeadlineSource == "" {
		d.DeadlineSource = "本机请求总时限"
	}
	elapsed := func(at time.Time) *int64 {
		if at.IsZero() {
			return nil
		}
		v := max(int64(0), at.Sub(t.start).Milliseconds())
		return &v
	}
	stage := func(state string, ms *int64, source string) responseStage {
		return responseStage{State: state, ElapsedMS: ms, Source: source}
	}
	if t.head != nil {
		d.Stages["header_wait"] = stage("received", t.head, "本机")
	} else if s != nil && s.Subcode == "CANCELLED" {
		d.Stages["header_wait"] = stage("cancelled", elapsed(now), d.DeadlineSource)
	} else {
		state := "not_received_before_deadline"
		if len(t.timing.Legs) > 0 {
			state = "not_received"
		}
		d.Stages["header_wait"] = stage(state, elapsed(now), d.DeadlineSource)
	}
	for _, leg := range t.timing.Legs {
		if leg.Layer == "站点上游" && leg.HeaderEffectiveMS != nil {
			st := d.Stages["header_wait"]
			st.Source = leg.HeaderSource
			st.EffectiveMS = leg.HeaderEffectiveMS
			d.Stages["header_wait"] = st
		}
	}
	if t.head == nil {
		d.Stages["first_byte"] = stage("not_started", nil, d.DeadlineSource)
	} else if t.body != nil {
		v := max(int64(0), t.bodyAt.Sub(t.headerAt).Milliseconds())
		d.Stages["first_byte"] = stage("received", &v, "本机")
	} else if s != nil && s.Subcode == "CANCELLED" {
		d.Stages["first_byte"] = stage("cancelled", elapsed(now), d.DeadlineSource)
	} else {
		d.Stages["first_byte"] = stage("not_received", elapsed(now), d.DeadlineSource)
	}
	if t.body == nil {
		state := "not_started"
		if t.head != nil {
			state = "headers_only"
		}
		d.Stages["body_read"] = stage(state, nil, d.DeadlineSource)
	} else {
		v := max(int64(0), now.Sub(t.bodyAt).Milliseconds())
		state := "complete"
		if s != nil && (s.Disconnect || !s.EOF) || e != nil && (strings.Contains(e.Error(), "断流") || strings.Contains(e.Error(), "响应体失败")) {
			state = "interrupted"
		}
		d.Stages["body_read"] = stage(state, &v, "本机")
	}
	deadline := t.deadlineAt
	if deadline.IsZero() {
		deadline = t.cap
	}
	if !deadline.IsZero() {
		v := max(int64(0), deadline.Sub(t.start).Milliseconds())
		d.Stages["total_deadline"] = responseStage{State: "effective", ElapsedMS: &v, Source: d.DeadlineSource}
	}
	if s != nil {
		if s.UsagePending {
			d.Stages["usage_pending"] = stage("uncertain", nil, "异步用量入库")
		}
		if s.UsageUnmatched {
			d.Stages["usage_unmatched"] = stage("uncertain", nil, "用量归属核验")
		}
		if t.head == nil && s.HTTP == 0 {
			d.Uncertainty = append(d.Uncertainty, "本机未收到完整响应头，服务端可能已处理/计费")
		}
		if s.Subcode == "CANCELLED" {
			d.Uncertainty = append(d.Uncertainty, "客户端已主动取消，已发请求可能已处理/计费")
		}
		if t.head != nil && t.body == nil {
			d.Uncertainty = append(d.Uncertainty, "仅收到响应头，未收到正文；处理结果与费用未知")
		} else if s.Disconnect {
			d.Uncertainty = append(d.Uncertainty, "正文读取中断，处理结果与费用未知")
		}
		if s.UsagePending || s.UsageUnmatched {
			d.Uncertainty = append(d.Uncertainty, "费用未知不等于免费")
		}
	}
	return d
}

type observedBody struct {
	io.ReadCloser
	each  func(int, error)
	first func()
	once  sync.Once
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	if n > 0 {
		b.once.Do(b.first)
	}
	if b.each != nil {
		b.each(n, e)
	}
	return n, e
}

// Consume headers as soon as they arrive. Body reads (including SSE deltas)
// retain the original absolute total deadline, never an idle-resetting timer.
func timedSend(ctx context.Context, client *http.Client, req *http.Request, t *wireTrace, outer bool) (*http.Response, error) {
	l := limits(ctx)
	head, total, layer := l.insideHead, l.insideTotal, "站点上游"
	if outer {
		head, total, layer = l.outsideHead, l.outsideTotal, "本机到中继"
	}
	timeout := fmt.Errorf("%s请求总时限超时", layer)
	child, cancel := context.WithTimeoutCause(ctx, total, timeout)
	until, _ := child.Deadline()
	if t != nil {
		t.mu.Lock()
		t.deadlineAt = until
		t.deadlineSource = layer + "请求总时限"
		if !t.bound.IsZero() && !t.bound.After(until) {
			t.deadlineAt = t.bound
			t.deadlineSource = t.source
		}
		t.mu.Unlock()
	}
	leg := t.leg(layer, head, total)
	dial := 15 * time.Second
	if outer {
		dial = 10 * time.Second
	}
	phase := func(label string, cap time.Duration) {
		t.phase(leg, label, until, cap)
		if !outer {
			end := until
			if cap > 0 {
				end = minTime(until, time.Now().Add(cap))
			}
			t.stage(layer+" · "+label, end)
		}
	}
	phase("建立连接", dial)
	child = httptrace.WithClientTrace(child, &httptrace.ClientTrace{
		TLSHandshakeStart: func() { phase("TLS 握手", 10*time.Second) },
		GotConn:           func(info httptrace.GotConnInfo) { t.connected(leg, info); phase("发送请求", 0) },
		GotFirstResponseByte: func() {
			t.hop(leg, func(_ *legEvidence, h *hopEvidence, ms *int64) {
				if h.NetworkMS == nil {
					h.NetworkMS = ms
				}
			})
		},
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				phase("等待响应头", head)
			}
		},
	})
	observe := func(raw error) { t.transportFault(leg, raw, child, ctx, timeout) }
	res, e := observedSend(client, req.WithContext(child), observe)
	fault := func(e error) error {
		switch {
		case context.Cause(child) == timeout:
			t.category(leg, "request_deadline")
			t.mu.Lock()
			phase := "尚未取得响应头"
			if t.head != nil {
				phase = "等待正文首字节"
			}
			if t.body != nil {
				phase = "读取正文"
			}
			noHeaders := t.head == nil
			t.mu.Unlock()
			if noHeaders {
				e = errors.New("本机未在截止时间前收到响应头，服务端可能已处理/计费")
			} else {
				e = fmt.Errorf("%w · %s，已发请求可能计费", timeout, phase)
			}
		case ctx.Err() != nil:
			t.category(leg, deadlineClass(ctx))
			e = stopped(ctx)
		default:
			e = fmt.Errorf("%s · %w", layer, e)
		}
		// Commit a downstream timeout before tearing down its upstream handler.
		if outer {
			t.fail(e)
		}
		return e
	}
	if e != nil {
		e = fault(e)
		cancel()
		return nil, e
	}
	t.phase(leg, "正文首字节", until, 0)
	t.hop(leg, func(_ *legEvidence, h *hopEvidence, ms *int64) {
		h.HeadersMS = ms
		switch res.Proto {
		case "HTTP/1.0", "HTTP/1.1", "HTTP/2.0", "HTTP/3.0":
			h.Protocol = res.Proto
		}
	})
	if res.StatusCode == 408 || res.StatusCode == 504 {
		t.category(leg, "http_timeout_status")
	}
	if !outer {
		t.mark(res.StatusCode)
		t.stage(layer+" · 已收响应头，等待正文首字节", until)
	}
	res.Body = &observedBody{ReadCloser: res.Body, each: func(n int, e error) { t.bytes(leg, n, e) }, first: func() {
		t.phase(leg, "读取正文", until, 0)
		if !outer {
			t.mark(0)
			t.stage(layer+" · 正文接收中", until)
		}
	}}
	res.Body = &timedBody{ReadCloser: res.Body, cancel: cancel, fault: fault, observe: observe}
	return res, nil
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type timedBody struct {
	io.ReadCloser
	cancel  context.CancelFunc
	fault   func(error) error
	observe func(error)
}
type bodyFault struct{ error }

func (b *timedBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }
func (b *timedBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	if e != nil && e != io.EOF {
		if b.observe != nil {
			b.observe(e)
		}
		e = bodyFault{b.fault(errors.New("读取响应体失败或正文断流"))}
	}
	return n, e
}
