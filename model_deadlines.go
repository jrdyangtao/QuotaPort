package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"syscall"
	"time"
)

// Clocks remain in-process. Only durations, fixed labels and redacted error
// classes reach history. Never infer a timeout owner from elapsed time alone.
type probeClocks struct{ Target, Batch, Session, Key time.Time }
type limitEvidence struct {
	TargetMS, BatchMS, SessionMS, KeyMS *int64 `json:",omitempty"`
	ReserveMS                           int64
	Legs                                []legEvidence
}
type legEvidence struct {
	reads                                 []readBoundary
	bytesSeen                             int
	overflow                              bool
	Hop                                   *hopEvidence `json:",omitempty"`
	totalEnd, headerEnd                   time.Time
	Layer, Phase, Source, Category        string
	RawClass                              string `json:",omitempty"`
	HeaderSource                          string `json:",omitempty"`
	HeaderEffectiveMS                     *int64 `json:",omitempty"`
	HeadMS, TotalMS, EffectiveMS, StartMS int64
	Headers, FirstByte                    bool
	end                                   time.Time
}

func remainingMS(end, now time.Time) *int64 {
	if end.IsZero() {
		return nil
	}
	v := max(int64(0), end.Sub(now).Milliseconds())
	return &v
}
func (t *wireTrace) initLimits(ctx context.Context, p probeInput, remaining int) {
	c := p.clocks
	t.timing = limitEvidence{TargetMS: remainingMS(c.Target, t.start), BatchMS: remainingMS(c.Batch, t.start), SessionMS: remainingMS(c.Session, t.start), KeyMS: remainingMS(c.Key, t.start)}
	if end, ok := ctx.Deadline(); ok {
		t.bound = end
		t.source = "父上下文"
		for _, x := range []struct {
			at   time.Time
			name string
		}{{c.Target, "目标"}, {c.Batch, "批次"}, {c.Session, "用户授权"}, {c.Key, "临时授权"}} {
			if end.Equal(x.at) {
				t.source = x.name
			}
		}
		if p.budgeted {
			r := reserve(remaining)
			t.bound = end.Add(-r)
			t.timing.ReserveMS = r.Milliseconds()
			t.source += "扣除预留"
		}
	}
}
func (t *wireTrace) leg(layer string, head, total time.Duration) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timing.Legs = append(t.timing.Legs, legEvidence{Hop: &hopEvidence{BeginMS: time.Since(t.start).Milliseconds()}, Layer: layer, HeadMS: head.Milliseconds(), TotalMS: total.Milliseconds()})
	return len(t.timing.Legs) - 1
}
func (t *wireTrace) phase(i int, phase string, until time.Time, cap time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	now := time.Now()
	v := &t.timing.Legs[i]
	if v.Hop.FaultMS != nil || v.Headers && phase != "读取正文" {
		return
	}
	v.Phase = phase
	v.totalEnd = until
	v.Source = "请求总时限"
	v.end = until
	if cap > 0 && !now.Add(cap).After(v.end) {
		v.end = now.Add(cap)
		v.Source = phase + "上限"
	}
	if !t.bound.IsZero() && t.bound.Before(v.totalEnd) {
		v.totalEnd = t.bound
	}
	if !t.bound.IsZero() && !t.bound.After(v.end) {
		v.end = t.bound
		v.Source = t.source
	}
	if i > 0 && t.timing.Legs[0].Layer == "本机到中继" {
		outer := t.timing.Legs[0]
		if !outer.totalEnd.IsZero() && outer.totalEnd.Before(v.totalEnd) {
			v.totalEnd = outer.totalEnd
		}
		if !outer.end.IsZero() && outer.end.Before(v.end) {
			v.end = outer.end
			v.Source = "外层·" + outer.Source
		}
	}
	v.Headers = phase == "正文首字节" || phase == "读取正文"
	v.FirstByte = phase == "读取正文"
	v.StartMS = now.Sub(t.start).Milliseconds()
	v.EffectiveMS = max(int64(0), v.end.Sub(now).Milliseconds())
	if phase == "等待响应头" {
		ms := v.EffectiveMS
		v.headerEnd = v.end
		offset := v.StartMS
		v.Hop.WroteMS = &offset
		v.HeaderEffectiveMS = &ms
		v.HeaderSource = v.Source
	}
}
func networkClass(e error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timed net.Error
	switch {
	case errors.Is(e, context.Canceled):
		return "cancelled"
	case errors.As(e, &cert):
		return "tls_certificate"
	case errors.As(e, &dns):
		if dns.Timeout() {
			return "dns_timeout"
		}
		return "dns"
	case errors.Is(e, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(e, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(e, io.ErrUnexpectedEOF):
		return "truncated"
	case errors.As(e, &timed) && timed.Timeout():
		return "network_timeout"
	case errors.Is(e, io.EOF):
		return "eof"
	default:
		return "transport_unknown"
	}
}
func (t *wireTrace) category(i int, category string) {
	t.hop(i, func(v *legEvidence, _ *hopEvidence, ms *int64) { v.setFault(time.Now(), ms, category) })
}
func deadlineClass(ctx context.Context) string {
	switch context.Cause(ctx) {
	case errUserStop:
		return "user_cancel"
	case context.Canceled:
		return "cancelled"
	case errSleep:
		return "clock_change"
	case errBudget:
		return "reserved_budget"
	case errAccountTime:
		return "target_deadline"
	case errBatchTime:
		return "batch_deadline"
	case errSessionTime, errKeyTime:
		return "authorization_deadline"
	case errAdmission:
		return "admission_deadline"
	case context.DeadlineExceeded:
		return "context_deadline"
	}
	return "unknown"
}
