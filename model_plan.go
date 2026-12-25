package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

var errToolAnswer = errors.New("工具调用未通过验证")

// Selection is separate from attempts: skipped questions must never shift the
// exact receipt indexes, count as sends or be charged against the wire cap.
type nativePart struct {
	Kind, State, Note string
	Planned, Sent     int
}
type nativePlanReport struct {
	Policy   string
	Parts    []nativePart
	Behavior *styleReport `json:",omitempty"`
}

var nativeOrder = [...]string{"bank", "art", "style", "ability", "tool", "stream"}

func (n nativeOptions) report() *nativePlanReport {
	x := &nativePlanReport{Policy: first(n.Policy, "skip")}
	if n.Policy == "" && n.Mode == "" {
		x.Policy = "legacy"
	}
	for i, k := range n.counts() {
		state := "未选"
		if k > 0 {
			state = "未执行"
		}
		x.Parts = append(x.Parts, nativePart{Kind: nativeOrder[i], Planned: k, State: state})
	}
	return x
}

// A local answer mismatch is not a transport error. Only a fully consumed,
// metered, successful exchange can qualify. Never infer safety from error text.
func (r modelReport) resumeBlock(ctx context.Context, p probeInput) string {
	if ctx.Err() != nil {
		return stopped(ctx).Error()
	}
	if r.Incomplete || r.RecoveryFault != "" || r.Requests < 1 || len(r.Steps) != r.Requests {
		return "请求状态或恢复不完整"
	}
	s := r.step()
	if len(s.Quarantine) != 0 || s.UsagePending || s.UsageUnmatched || !s.EOF || s.Disconnect || s.HTTP != 200 || s.StreamError != "" || s.Events["other"] > 0 || !slices.Contains([]string{"stop", "tool_calls", "completed", "response.completed"}, s.Terminal) {
		return "无法确认完整、安全的请求终态"
	}
	if r.Requests != r.Metered || s.Meter != "已校验" {
		return "计量不完整"
	}
	if !(s.localFailure || s.Subcode == "SAMPLE_INVALID" && s.State == "已完成" && s.Problem == "") {
		return "非独立答卷错误"
	}
	if p.usage != nil && (len(r.Receipts) != r.Requests || r.CostReports != r.Requests) {
		return "用量或费用未核全"
	}
	if p.check != nil && p.check() != nil {
		return "授权或路由已变化"
	}
	remaining := p.Native.budget() - r.Requests
	if end, ok := ctx.Deadline(); remaining <= 0 || ok && time.Until(end) < reserve(remaining)+20*time.Second {
		return errBudget.Error()
	}
	if a := p.relay; a != nil {
		a.mu.Lock()
		ok := !a.stopped && a.fault == nil && a.ctx.Err() == nil && a.requests == r.Requests && len(a.ids) == r.Requests && a.requests < a.limit && time.Now().Unix() < a.deadline
		ids := slices.Clone(a.ids)
		a.mu.Unlock()
		if !ok {
			return "中继、追踪或次数预算异常"
		}
		// A temporary, read-only prefix proof guards continuation. It never
		// enters history or replaces the final post-recovery verification.
		c, stop := context.WithTimeout(ctx, limits(ctx).admission)
		defer stop()
		w := a.plan.Conn
		proof := modelReport{Binding: "window", Engine: "native", SiteScope: siteScope(w.Site), Model: r.Model, Target: a.plan.Target, Protocol: r.Protocol, Requests: r.Requests, At: r.At}
		if w.cpa() {
			if a.plan.checkCPA(c, &proof) != nil {
				return "CPA 目标或成功计数异常"
			}
		} else {
			k := a.plan.Key
			if k == nil {
				return "临时授权缺失"
			}
			var v leasedKey
			if w.request(c, "GET", fmt.Sprintf("/api/v1/keys/%d", k.ID), nil, &v) != nil || !k.owns(v) || v.Group != w.Group || v.Status != "active" || v.Quota != k.Quota || v.Used == nil || *v.Used < 0 || *v.Used >= k.Quota || v.Expires.Unix() != k.Expires || time.Until(v.Expires) <= 15*time.Second {
				return "临时授权或额度复查未通过"
			}
			a.plan.pinNative(&proof, ids)
			live := func() bool { return c.Err() == nil && p.check != nil && p.check() == nil }
			if proof.proof == nil || proof.proof.verifyNative(c, w, &proof, live) != nil || proof.CostReports != r.Requests || proof.Cost >= k.Quota {
				return "归属、路由或剩余额度未核实"
			}
		}
		if a.plan.exclusive(c, true) != nil || c.Err() != nil {
			return "调度独占或在途排空未确认"
		}
	}
	if ctx.Err() != nil {
		return stopped(ctx).Error()
	}
	return ""
}

func (r *modelReport) nativeChecks(ctx context.Context, c *bankCatalog, p probeInput, call func(string, string) (string, *probeUsage)) {
	n := p.Native
	r.Plan = n.report()
	if n.Mode != "art" {
		r.Dimensions = &nativeDimensions{Engine: nativeEngine, Full: n.Full, PlannedRequests: n.budget()}
	}
	for i := range r.Plan.Parts {
		v := &r.Plan.Parts[i]
		if v.Planned == 0 {
			continue
		}
		if ctx.Err() != nil && r.Fault == "" {
			r.Fault = stopped(ctx).Error()
			r.rememberIssue(r.Fault)
		}
		if r.Fault != "" {
			v.Note = "已停止：" + r.Fault
			continue
		}
		before := r.Requests
		start := len(r.Steps)
		switch v.Kind {
		case "bank":
			r.bankChecks(c, p, call)
		case "art":
			r.draw(call)
		case "style":
			style := compareStyles(p.styles, call)
			if r.Bank != nil {
				r.Bank.Supplement = style
			} else {
				r.Plan.Behavior = style
			}
			if len(style.Top) == 0 && r.Fault == "" && ctx.Err() == nil {
				r.sample(style.Note, false)
			}
		case "ability":
			r.reasoningChecks(call)
		case "tool":
			call("tool", toolPrompt)
		case "stream":
			call("stream", streamPrompt)
		}
		v.Sent = r.Requests - before
		if p.relay != nil {
			p.relay.mu.Lock()
			v.Sent = max(0, p.relay.requests-before)
			p.relay.mu.Unlock()
		}
		if ctx.Err() != nil && r.Fault == "" {
			r.Fault = stopped(ctx).Error()
		}
		if v.Sent > 0 {
			v.State = "完成"
		}
		if r.Fault != "" {
			v.Note = r.Fault
			if v.Sent > 0 {
				v.State = "失败"
			}
			r.rememberIssue(v.Note)
		}
		for _, s := range r.Steps[start:] {
			if s.Subcode == "SAMPLE_INVALID" && v.Note == "" {
				v.Note = s.Sample
				v.State = "证据不足"
			}
		}
		if v.Note == "" && v.Kind == "bank" && r.Bank.Candidate == "" {
			v.State = "证据不足"
			v.Note = r.Bank.Verdict
			// A complete but inconclusive classification is an observation, not
			// a failed exchange. Never infer a candidate (or promote a score).
			if r.Bank.Valid == r.Bank.Planned {
				continue
			}
		}
		if v.Note == "" {
			continue
		}
		if v.Kind == "art" && v.State == "证据不足" {
			v.State = "失败"
		}
		if r.Plan.Policy == "legacy" {
			if v.State == "证据不足" && slices.ContainsFunc(r.Plan.Parts[i+1:], func(part nativePart) bool { return part.Planned > 0 }) && r.resumeBlock(ctx, p) != "" {
				r.Fault = v.Note
			}
			continue
		}
		more := slices.ContainsFunc(r.Plan.Parts[i+1:], func(next nativePart) bool { return next.Planned > 0 })
		if !more {
			if r.Plan.Policy == "stop" && r.Fault == "" {
				r.Fault = v.Note
			}
			continue
		}
		block := "按策略立即停止"
		if r.Plan.Policy == "skip" {
			block = r.resumeBlock(ctx, p)
		}
		if block == "" {
			v.Note += fmt.Sprintf("；已确认本次请求结束，跳过本项剩余 %d 题，继续独立项", v.Planned-v.Sent)
			r.Fault = ""
			continue
		}
		if r.Fault == "" && (r.Plan.Policy == "stop" || r.Requests < n.budget()) {
			r.Fault = v.Note
			r.rememberIssue(v.Note)
		}
		v.Note += "；停止：" + block
	}
}

// Keep observations independent. Verification is a separate gate and is never
// reconstructed from partial billing, a candidate, or the intended target.
func (r *modelReport) gradePlan() {
	n := r.Dimensions
	*n = nativeDimensions{Engine: n.Engine, Full: n.Full, PlannedRequests: n.PlannedRequests}
	complete := r.coherent() && r.Fault == "" && !r.Incomplete && r.FirstIssue == "" && r.Requests == n.PlannedRequests && r.Requests == r.Metered && len(r.Steps) == r.Requests && r.Requests > 0
	cursor := 0
	complete = complete && len(r.Plan.Parts) == len(nativeOrder) && nativeScorer(n.Engine)
	for i, v := range r.Plan.Parts {
		if i >= len(nativeOrder) || v.Kind != nativeOrder[i] || v.Planned < 0 || v.Planned > 9 || v.Sent != v.Planned {
			complete = false
		}
		for j := 0; j < v.Sent && cursor < len(r.Steps); j++ {
			s := r.Steps[cursor]
			cursor++
			if s.Kind != v.Kind || s.State != "已完成" || s.Meter != "已校验" || !s.EOF || s.Disconnect || s.HTTP != 200 || s.Problem != "" || s.Subcode != "" || len(s.Quarantine) > 0 {
				complete = false
			}
		}
		if v.Planned == 0 {
			continue
		}
		switch v.Kind {
		case "bank":
			complete = complete && r.Bank != nil
		case "style":
			complete = complete && (r.Plan.Behavior != nil && len(r.Plan.Behavior.Top) > 0 || r.Bank != nil && r.Bank.Supplement != nil && len(r.Bank.Supplement.Top) > 0)
		case "art":
			complete = complete && r.Art != nil && r.Art.Ref != ""
		case "ability":
			complete = complete && r.Answered == 3
		case "tool":
			complete = complete && r.Tool == "通过"
		case "stream":
			complete = complete && r.Stream == "通过"
		default:
			complete = false
		}
		if v.Sent != v.Planned || v.State != "完成" {
			complete = false
		}
	}
	complete = complete && cursor == r.Requests
	if r.Binding == "window" {
		complete = complete && (r.Platform == cpaPlatform && r.Recovery == "已关闭本机转发并恢复" || r.Platform == subPlatform && r.NativeCheck != nil && r.NativeCheck.Attempted && r.CostReports == r.Requests && r.Recovery == "已撤权并恢复")
	}
	if r.Binding == "usage" || r.Binding == "dedicated" {
		complete = complete && r.CostReports == r.Requests
	}
	if r.Bank != nil {
		if r.independentFingerprint() && r.Bank.Candidate != "" {
			v := r.Bank.ExpectedMatch
			n.Identity = &v
			n.FingerprintOnly = !complete
		} else {
			complete = false
		}
	}
	if r.Answered == 3 {
		v := float64(r.Passed) / 3
		n.Reasoning = &v
	}
	for _, s := range []string{r.Tool, r.Stream, r.Usage} {
		switch s {
		case "通过", "已校验":
			n.ChannelPass++
			n.ChannelChecks++
		case "未通过":
			n.ChannelChecks++
		}
	}
	if n.ChannelChecks >= 2 {
		v := float64(n.ChannelPass) / float64(n.ChannelChecks)
		n.Channel = &v
	}
	// An SVG alone has no account score.
	n.AccountVerified = complete && (n.Identity != nil || n.Reasoning != nil || n.Channel != nil) && r.Account != "" && (r.Binding == "usage" || r.Binding == "dedicated" || r.Binding == "window")
}
