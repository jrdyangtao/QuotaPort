package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	guard "github.com/jrdyangtao/QuotaPort/internal/cpaguard"
)

const deployAuditPrompt = `请在当前 %s/%s 主机上为 QuotaPort 本地部署掺水检测站。仅使用 https://github.com/kiss-kedaya/chanshui 开源仓库及 https://chanshui.dev/docs 官方资料，先核对版本、架构、依赖和许可证，固定可审计的提交或验证发布包校验值；先列步骤、目录、权限、占用与风险，得到我的允许后再安装。不运行管道下载脚本、不提权、不读取现有凭据或站点，不改全局代理。检查 127.0.0.1:61001 空闲再用，冲突则询问备用端口，不强杀；按仓库 README 构建 Web 和本机 Go 服务，使用独立私有数据目录，随机管理口令仅本机安全保存。只绑定 -addr 127.0.0.1:61001；QuotaPort 使用同机动态回环转发，受信私网测试才启用 -allow-private，仅准回环及指定内网出站，关闭外部代理池，禁止公网暴露、未授权重定向和记录请求密钥。用 GET /api/v1 检查 name=chanshui、version=v1 和限频，检查监听与权限，不提交付费任务。告诉我填入的本地地址、停止启动、备份、验证更新、回滚和卸载方法；删除数据须另行确认。`

func windowPrompt() string { return fmt.Sprintf(deployAuditPrompt, runtime.GOOS, runtime.GOARCH) }

type previewMember struct {
	Mark, Name string
	New        bool
}
type windowPreview struct {
	Site, Model, Scope string
	Group              int64
	Members            []previewMember
	Skipped            int
	At                 int64
}

// Bind the first admission to the revisions actually read. The structural
// scope remains stable across our own verified pause/restore writes.
func (w windowConn) admission(live windowPool) string {
	if w.cpa() {
		return live.scope()
	}
	revisions := make(map[string]string, len(live))
	for mark, m := range live {
		revisions[mark] = m.Revision
	}
	return identity(live.scope(), revisions)
}
func (w windowConn) consent(live windowPool) string {
	return w.consentScope(w.admission(live))
}
func (w windowConn) consentScope(scope string) string {
	return identity(w.Site.ID, w.Site.Root, w.Site.Platform, w.Version, w.Group, w.Model, scope)
}
func inventoryPreview(w windowConn, pool windowPool, prior []string) *windowPreview {
	v := &windowPreview{Site: w.Site.ID, Model: w.Model, Group: w.Group, At: time.Now().UnixMilli()}
	for _, mark := range pool.order() {
		m := pool[mark]
		v.Members = append(v.Members, previewMember{mark, m.Name, len(prior) > 0 && !slices.Contains(prior, mark)})
	}
	v.Skipped = len(pool) - len(v.Members)
	return v
}
func (s windowStore) preview(w windowConn, pool windowPool) (*windowPreview, error) {
	if s.checkDirectory(true) != nil {
		return nil, errJournal
	}
	file := filepath.Join(s.dir, "seen-"+identity(w.Site.ID, w.Site.Root, w.Group, w.Model))
	var prior []string
	buf, e := readPrivate(file)
	if e == nil {
		if json.Unmarshal(buf, &prior) != nil {
			return nil, errJournal
		}
	} else if !os.IsNotExist(e) {
		return nil, errJournal
	}
	v := inventoryPreview(w, pool, prior)
	v.Scope = w.consent(pool)
	buf, _ = json.Marshal(pool.order())
	if len(buf) > 32<<10 || s.write(file, buf, false) != nil {
		return nil, errJournal
	}
	return v, nil
}
func (b *modelBook) windowConn(p probeInput) (windowConn, error) {
	t := b.sites()[p.Site]
	s := t.site
	w := windowConn{Site: Site{ID: s.ID, Root: s.Root, Platform: s.Platform, HTTPConsent: s.HTTPConsent}, Admin: t.key, Version: t.version, Model: p.Model, Group: p.Window.Group}
	if p.Site == "" || s.ID != p.Site || s.Disabled || !s.approved() || t.key == "" || p.Model == "" || p.Model != safeSlug(p.Model) || strings.Contains(p.Model, t.key) || strings.HasPrefix(s.Root, "http://") && !p.PlainHTTP {
		return w, errAccountChanged
	}
	if clean, e := cleanSiteRoot(s.Root, s.Platform); e != nil || clean != s.Root {
		return w, errAddress
	}
	if w.cpa() {
		if !s.Manage || w.route() == "" || w.Group != 0 {
			return w, errors.New("请在站点设置允许 CPA 账号管理并刷新管理版本")
		}
	} else if !s.ManageRoute || w.Group < 1 || w.Group >= 1<<53 {
		return w, errors.New("请允许 Sub2API 调度管理并选择可用的普通 OpenAI 分组")
	}
	return w, nil
}
func (b *modelBook) validateWindow(p probeInput, w windowConn) error {
	o := p.Window
	if !p.Confirm || !o.Drained || !o.Billing || o.Scope == "" || len(p.Accounts) < 1 || len(p.Accounts) > maxProbeBatch || p.Protocol != "chat" && p.Protocol != "responses" || p.Endpoint != "" || p.NoAuth || p.Codex || p.Dedicated || p.SelfTest || p.Verify || p.Enroll || p.Vocabulary != "" || len(p.Routes)+len(p.SubTargets) > 0 {
		return errors.New("请重新核对范围、停流与费用授权（每轮 1–20 个目标）")
	}
	if w.cpa() && (o.Times.defaults().Lease != 10 || o.Times.Extend || o.Times.AutoVerify) {
		return errAuditLimits
	}
	if o.API != "" || o.Engine == "public" {
		if e := o.checkService(true); e != nil {
			return e
		}
	}
	if o.Engine == quickEngine {
		if o.validateQuick() != nil || o.Quick.NonStream && p.Protocol != responsesProtocol || p.Builtin || p.quickRule.ID != o.Quick.ID || p.quickRule.version() != o.Quick.Revision || b.sensitiveQuestion(p.quickRule, p.Secret, o.UserToken) {
			return errQuick
		}
	}
	if o.Engine != "local" && o.Engine != "public" && o.Engine != quickEngine && o.Engine != "native" || o.Embedded != (embeddedOptions{}) {
		return errAuditMode
	}
	if o.Engine == "public" && (!o.Transfer || o.Address != officialAudit || !strings.HasPrefix(w.Site.Root, "https://")) {
		return errPublic
	}
	if o.Limit < 1 || o.Limit > 100 || !p.nativeValid(o.Engine == "native") || o.Engine == "native" && o.Limit != p.Native.budget() {
		return errRelay
	}
	if o.Engine == "native" && p.Native.Mode != "art" {
		c, e := p.activeCatalog()
		if e != nil || !slices.Contains(c.IDs, p.Model) || loadScorer() != nil {
			return errors.New("内置库不可用或未收录该精确模型 ID，请检查参考标签")
		}
	}
	if w.cpa() && o.Engine == "public" {
		if !o.GuardConsent || w.Version != "v8" || len(w.Admin) < 16 || o.UserToken != "" || p.Secret != "" || o.Quota != 0 || !guardSections(o) {
			return errGuard
		}
		for _, site := range b.sites() {
			if site.key != "" && (strings.Contains(p.Model, site.key) || strings.Contains(w.Site.Root, site.key)) {
				return errWindowKey
			}
		}
		return nil
	}
	if w.cpa() {
		if p.Secret == "" || o.UserToken != "" {
			return errWindowKey
		}
	} else if p.Secret != "" || o.UserToken == "" || o.Quota < 0.01 || o.Quota > 10 {
		return errWindowKey
	}
	secret := first(p.Secret, o.UserToken)
	if len(secret) < 8 || len(secret) > 4096 || strings.Contains(p.Model, secret) || strings.Contains(o.Address, secret) || o.Engine == "public" && strings.Contains(w.Site.Root, secret) {
		return errWindowKey
	}
	for _, ch := range secret {
		if ch < 33 || ch > 126 {
			return errWindowKey
		}
	}
	for _, site := range b.sites() {
		if site.key != "" && (site.key == secret || strings.Contains(p.Model, site.key) || o.Engine == "public" && strings.Contains(w.Site.Root, site.key)) {
			return errWindowKey
		}
	}
	return nil
}
func (b *modelBook) startWindow(action string, p probeInput) {
	if b.cancel != nil {
		return
	}
	if action == "windowStart" || action == "windowPing" {
		if err := p.Window.checkService(action == "windowStart"); err != nil {
			b.message = err.Error()
			return
		}
		if p.Builtin || !p.nativeValid(false) {
			b.message = errAuditMode.Error()
			return
		}
	}
	store := recoveryStore(b.path)
	var bound windowConn
	if action == "windowStart" {
		var err error
		if p.Window.Engine == quickEngine {
			p.quickRule, err = b.resolveQuick(p.Window)
			if err != nil {
				b.message = err.Error()
				return
			}
		}
		bound, err = b.windowConn(p)
		if err != nil || b.blocked || store.pending() || !b.bindBrowse(&p, bound) {
			b.message = "请先恢复待处理项并重新读取调度池（5 分钟内确认）"
			return
		}
		b.browser.invalidate()
	}
	if action == "windowRecover" {
		// A read started before recovery cannot attest the post-recovery pool.
		b.browser.invalidate()
		b.preview = nil
	}
	if action == "windowPreview" || action == "windowStart" {
		b.preview = nil
	}
	ctx, cancel := interactiveContext()
	b.cancel = cancel
	b.number = 1
	b.step = 0
	b.count = max(1, len(p.Accounts))
	b.message = "正在核验…"
	go func() {
		defer cancel()
		var e error
		var preview *windowPreview
		msg := ""
		switch action {
		case "windowRecover":
			e = store.recoverWith(p.Window.UserToken, b.sites())
			msg = "紧急恢复复核完成，无待处理项"
		case "windowPing":
			ctx, c := context.WithTimeout(ctx, 15*time.Second)
			defer c()
			// Public metadata checks are explicit, send no site information and
			// never confer public task consent or create a maintenance window.
			if p.Window.Engine == "public" && p.Window.Metadata {
				p.Window.Transfer = true
			}
			e = auditPing(ctx, p.Window)
			msg = "Chanshui v1 元数据可用 · 自定义不支持指定并发 · 未提交任务"
			if p.Window.API == "web" {
				msg = "已验证元数据和 Web 加密公钥 · 未付费试跑，实际选项由提交时验证"
			}
		case "windowPreview", "windowStart":
			var w windowConn
			w, e = b.windowConn(p)
			if e != nil {
				break
			}
			if action == "windowStart" {
				if w.Site.ID != bound.Site.ID || w.Site.Root != bound.Site.Root || w.Site.Platform != bound.Site.Platform || w.Admin != bound.Admin || w.Version != bound.Version {
					e = errDrift
					break
				}
				if e = b.validateWindow(p, w); e == nil {
					w.User = p.Window.UserToken
					e = b.windowBatch(ctx, store, w, p, store.watch)
					msg = "整轮完成 · 临时授权已撤销，原调度已核对"
				}
				break
			}
			ctx, c := context.WithTimeout(ctx, 60*time.Second)
			defer c()
			var live windowPool
			live, e = w.read(ctx, true, nil)
			if e == nil {
				e = w.quiet(ctx, live)
			}
			if e == nil {
				preview, e = store.preview(w, live)
				msg = "已只读核验当前范围；请确认费用、停流及目标"
			}
		}
		if ctx.Err() != nil && e != nil && !store.pending() && action != "windowStart" {
			e = stopped(ctx)
		}
		b.events <- probeEvent{message: msg, err: e, preview: preview}
	}()
}
func (b *modelBook) windowBatch(parent context.Context, store windowStore, w windowConn, in probeInput, watch func() (func(), error)) (result error) {
	unlock, e := store.lock()
	if e != nil {
		return e
	}
	defer unlock()
	if store.pending() {
		return errPending
	}
	stopGuard, e := watch()
	if e != nil {
		return e
	}
	defer stopGuard()
	if !in.Window.Times.valid() {
		return errAuditLimits
	}
	if in.Window.Engine == quickEngine {
		in.batchID = identity(rand.Text())
	}
	in.clocks.Batch = time.Now().Add(in.Window.batchTime(len(in.Accounts), w.cpa()))
	if !w.cpa() {
		w.isolation = time.Duration(in.Window.Times.defaults().Lease) * time.Minute
	}
	batch, cancel := context.WithDeadlineCause(parent, in.clocks.Batch, errBatchTime)
	defer cancel()
	ctx, interrupt := context.WithCancelCause(batch)
	defer interrupt(nil)
	stop := monitorSleep(ctx, func() { interrupt(errSleep) })
	defer stop()
	if in.Window.API != "" || in.Window.Engine == "public" {
		if e = b.validateWindow(in, w); e != nil {
			return e
		}
	}
	if in.Window.Engine == "public" {
		if w.cpa() {
			if _, e = w.guardReady(ctx, nil); e != nil {
				return e
			}
		}
		if _, e = resolvePublic(ctx, w.Site.Root); e != nil {
			return e
		}
	}
	if in.Window.Engine != "native" && in.Window.Engine != quickEngine {
		if e = auditPing(ctx, in.Window); e != nil {
			return e
		}
	}
	seen := map[string]bool{}
	var initial windowPool
	var lease subBatch
	shared := !w.cpa() && len(in.Accounts) > 1
	defer func() {
		if e := lease.close(store); e != nil {
			result = errors.Join(result, e)
		}
	}()
	for i, mark := range in.Accounts {
		if ctx.Err() != nil {
			return stopped(ctx)
		}
		if shared && i > 0 {
			if lease.parked == nil || lease.parked.Key == nil || lease.prior == nil {
				return errBatchKey
			}
			if time.Until(time.Unix(lease.parked.Key.Expires, 0)) <= 16*time.Second {
				return errKeyTime
			}
		}
		if !in.sessionUntil.IsZero() && time.Until(in.sessionUntil) < 3*time.Minute+reserve(min(18, in.Window.Limit))+20*time.Second {
			return errSessionTime
		}
		if in.Window.Engine == "native" || in.Window.Engine == quickEngine {
			in.pulse = probePulse{Site: in.Site, Target: mark, Model: in.Model, Protocol: in.Protocol, Number: i + 1, Count: len(in.Accounts), Total: in.Window.Limit}
			in.publish = b.publishPulse
			if end, ok := ctx.Deadline(); in.Window.Engine == "native" && ok && time.Until(end) < reserve(in.Window.Limit)+20*time.Second {
				return errBudget
			}
		}
		progress := func(text string) {
			if in.publish != nil {
				pulse := in.pulse
				pulse.Stage = text
				pulse.Started = time.Now().UnixMilli()
				in.publish(pulse)
			}
			select {
			case b.events <- probeEvent{more: true, number: i + 1, step: 1, message: fmt.Sprintf("目标 %d/%d · %s", i+1, len(in.Accounts), text)}:
			default:
			}
		}
		if in.Window.Engine != "native" && in.Window.Engine != quickEngine {
			base, e := auditBase(in.Window)
			if e != nil {
				return e
			}
			if e = lease.throttle(ctx, store, base, progress); e != nil {
				return e
			}
		}
		progress("实时复核调度、排空与恢复条件")
		if !w.cpa() {
			if e = w.preflightUser(ctx); e != nil {
				return e
			}
		}
		live, e := w.read(ctx, true, nil)
		if e != nil {
			return e
		}
		if !live[mark].Eligible || i == 0 && w.consent(live) != in.Window.Scope || i > 0 && live.scope() != initial.scope() {
			return errDrift
		}
		if e = w.quiet(ctx, live); e != nil {
			return e
		}
		if i == 0 {
			initial = live
			for _, m := range in.Accounts {
				if seen[m] || !live[m].Eligible {
					return errDrift
				}
				seen[m] = true
			}
		}
		plan := &recoveryPlan{Drain: shared || in.Window.API != "", Conn: w, Before: live, Target: mark, Writes: map[string]string{}, Created: time.Now().Unix()}
		if lease.parked != nil {
			current, e := b.windowConn(in)
			if e != nil || current.Admin != w.Admin || current.Group != w.Group || auditOrigin(current) != auditOrigin(w) {
				return errAccountChanged
			}
			plan.Key = lease.parked.Key
			if e = plan.readBatchKey(ctx, "inactive"); e != nil {
				return e
			}
		}
		if e = store.save(plan); e != nil {
			return e
		}
		// The new journal now owns the same lease. No gap in crash coverage.
		lease.parked = nil
		var proof *auditBinding
		r, runErr := b.windowTarget(ctx, store, plan, in, progress, &proof, &lease)
		if r.proof != nil {
			proof = &r.proof.auditBinding
		}
		if proof != nil {
			proof.Prior = lease.prior
		}
		park := shared && i+1 < len(in.Accounts) && runErr == nil && ctx.Err() == nil
		if park {
			progress("暂停批次 Key，核对停用状态")
			if e = plan.setBatchKey(ctx, false); e != nil {
				runErr = e
				park = false
			}
		}
		if park {
			progress("批次 Key 已停用，排空并恢复调度")
		} else {
			progress("撤销临时授权并恢复调度")
		}
		recovery, done := context.WithTimeout(context.Background(), 3*time.Minute)
		restoreErr := store.restoreTarget(recovery, plan, park)
		done()
		if park {
			lease.parked = plan
		}
		if runErr != nil && ctx.Err() != nil && (errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) || runErr.Error() == "已取消") {
			runErr = stopped(ctx)
		}
		if runErr != nil {
			r.Fault = runErr.Error()
			r.rememberIssue(r.Fault)
		}
		r.Recovery = "已撤权并恢复"
		if park {
			r.Recovery = batchPaused
		}
		if w.cpa() && in.Window.Engine != "public" {
			r.Recovery = "已关闭本机转发并恢复"
		}
		if restoreErr != nil {
			r.Recovery = "恢复异常"
			r.RecoveryFault = restoreErr.Error()
			if runErr == nil {
				runErr = restoreErr
			}
		}
		if restoreErr == nil && ctx.Err() == nil && r.Audit != nil && r.Audit.ReadUntil > 0 && (in.Window.Times.AutoRead && (runErr == nil || retryAuditRead(runErr) || errors.Is(runErr, errKeyTime) || errors.Is(runErr, errAccountTime)) || r.Audit.Pelican && r.Audit.Drawing != nil && r.Audit.Drawing.Stage == "done" && r.Audit.Document.Status == "done") {
			progress("调度已恢复 · 只读获取原报告或本人作品")
			if e := store.reports().continueAudit(ctx, &r, in.Window.Times.AutoRead); e != nil {
				r.Audit.ReadNote = e.Error()
			} else {
				r.Audit.ReadNote = ""
				b.saveArt(&r)
			}
		}
		if q := r.proof; q != nil {
			r.proof = nil
			v := r.NativeCheck
			v.RetryUntil = q.Until
			if restoreErr == nil {
				progress("调度已恢复 · 只读核对本轮已发送请求")
				live := func() bool {
					t := b.sites()[w.Site.ID]
					return t.key == w.Admin && !t.site.Disabled && t.site.ManageRoute && t.site.approved() && auditOrigin(windowConn{Site: t.site, Version: t.version}) == q.Origin
				}
				// Detached only after cleanup. A cancelled inference must not suppress
				// the read-only lookup, or grant any further inference authority.
				verifyCtx := ctx
				if ctx.Err() != nil {
					verifyCtx = context.WithoutCancel(ctx)
				}
				if ve := q.verifyNative(verifyCtx, w, &r, live); ve != nil && runErr == nil {
					runErr = ve
				}
			}
			if v.RetryUntil != 0 && store.reports().saveNative(v.Ref, q) != nil {
				v.RetryUntil = 0
				v.Ref = ""
				r.rememberIssue("未能安全保存只读复核绑定")
			}
		} else if restoreErr == nil && proof != nil {
			if r.Audit == nil || r.Audit.Ref == "" {
				// No trusted 202: a short, immediate lookup only, never a resubmission.
				b.interruptedCost(ctx, w, proof, &r)
			} else {
				progress("调度已恢复 · 只读核对本轮已有用量")
				if e := b.checkAuditCost(ctx, store.reports(), w, proof, &r, in.Window.Times, runErr != nil); e != nil && runErr == nil {
					runErr = e
				}
			}
		} else if runErr == nil && r.Audit != nil && w.cpa() {
			r.Audit.Verification = auditVerification{State: "complete", Listed: true, Found: r.Requests, Checked: r.Requests, Passed: r.Requests}
			if !r.Audit.solo() {
				r.Audit.promote()
			}
		}
		if park && runErr == nil {
			if proof == nil || proof.next == nil || r.Account != mark || r.CostReports != r.Requests {
				runErr = errReceipt
			} else {
				lease.prior = proof.next
			}
		}
		if runErr != nil {
			r.rememberIssue(runErr.Error())
			r.Fault = runErr.Error()
			if ctx.Err() != nil {
				r.Incomplete = true
			}
			r.Account = ""
			if r.Audit != nil && r.Audit.Verification.State == "unverified" {
				r.Audit.Verification.State = "interrupted"
			}
			if r.Bank != nil {
				if !r.independentFingerprint() {
					r.Bank.reject("归属或恢复未通过，未评分")
				}
			}
		}
		b.events <- probeEvent{more: true, number: i + 1, result: r, message: first(r.Fault, "目标已恢复")}
		if restoreErr != nil {
			return restoreErr
		}
		if runErr != nil {
			return runErr
		}
	}
	final, e := w.read(ctx, true, nil)
	if e != nil {
		return e
	}
	if final.scope() != initial.scope() {
		return errDrift
	}
	return w.quiet(ctx, final)
}
func monitorSleep(ctx context.Context, cancel context.CancelFunc) func() {
	child, stop := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		prev := time.Now().Unix()
		for {
			select {
			case <-child.Done():
				return
			case <-ticker.C:
				now := time.Now().Unix()
				if now-prev > 8 || now < prev-1 {
					cancel()
					return
				}
				prev = now
			}
		}
	}()
	return stop
}
func (b *modelBook) windowTarget(parent context.Context, store windowStore, p *recoveryPlan, in probeInput, progress func(string), proof **auditBinding, lease *subBatch) (r modelReport, err error) {
	limit := in.Window.accountTime(p.Conn.cpa())
	if in.Window.Engine == "native" {
		limit = nativeTime(in.Native)
	}
	in.clocks.Target = time.Now().Add(limit)
	ctx, cancel := context.WithDeadlineCause(parent, in.clocks.Target, errAccountTime)
	if !in.sessionUntil.IsZero() {
		var end context.CancelFunc
		in.clocks.Session = in.sessionUntil.Add(-3 * time.Minute)
		ctx, end = context.WithDeadlineCause(ctx, in.clocks.Session, errSessionTime)
		defer end()
	}
	defer cancel()
	w := p.Conn
	o := in.Window
	r = modelReport{SiteScope: siteScope(w.Site), Model: in.Model, Protocol: in.Protocol, At: time.Now().UnixMilli(), Binding: "window", Target: p.Target, Engine: o.Engine, Platform: platform(w.Site.Platform)}
	if o.Engine == quickEngine {
		in.startQuick(&r)
	}
	defer func() {
		if err != nil && ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || err.Error() == "已取消") {
			err = stopped(ctx)
		}
		if o.Engine == "native" && r.Plan == nil {
			r.Plan = in.Native.report()
			r.setNativeVersions(in)
			for i := range r.Plan.Parts {
				if r.Plan.Parts[i].Planned > 0 {
					r.Plan.Parts[i].Note = "准入未通过，未发送"
				}
			}
		}
		r.SiteScope = siteScope(w.Site)
		r.Binding = "window"
		r.Target = p.Target
		r.Engine = o.Engine
		r.Platform = platform(w.Site.Platform)
		if r.Channel == "" {
			r.Channel = identity("window", p.Target, w.Group, in.Model, in.Protocol, o.Engine, o.Preset, o.Sections, o.API, o.Concurrency, o.Pelican)
		}
	}()
	secret := in.Secret
	if w.cpa() && o.Engine == "public" {
		progress("预留独占窗口，生成本账号限时授权")
		secret, err = p.reserveGuard(ctx, store, in)
		if err != nil {
			return
		}
	} else if !w.cpa() {
		if p.Key == nil {
			if lease.secret != "" {
				return r, errBatchKey
			}
			progress(fmt.Sprintf("签发本批次唯一临时 Key · %d 分钟，不续签", o.Times.defaults().Lease))
			lease.secret, err = p.leaseFor(ctx, store, o.Quota, o.Times.defaults().Lease, o.Times.Extend)
			if err != nil {
				return
			}
		}
		secret = lease.secret
	}
	if p.Key != nil {
		var end context.CancelFunc
		in.clocks.Key = time.Unix(p.Key.Expires, 0).Add(-15 * time.Second)
		ctx, end = context.WithDeadlineCause(ctx, in.clocks.Key, errKeyTime)
		defer end()
	}
	progress("隔离本目标；业务可能中断")
	if o.Engine == "native" {
		if end, ok := ctx.Deadline(); ok && time.Until(end) < reserve(o.Limit)+20*time.Second {
			return r, errBudget
		}
	}
	if err = p.isolate(ctx, store); err != nil {
		return
	}
	if lease.prior != nil {
		progress("复核此前账单并启用同一批次 Key")
		if err = lease.resume(ctx, p); err != nil {
			return
		}
	}
	if r.Channel == "" {
		r.Channel = identity("window", p.Target, w.Group, in.Model, in.Protocol, o.Engine, o.Preset, o.Sections, o.API, o.Concurrency, o.Pelican)
	}
	var ids []string
	defer func() {
		if err != nil && !w.cpa() && o.Engine != quickEngine && o.API != "" && p.Key != nil && p.Key.Created && *proof == nil {
			q := &auditBinding{Origin: auditOrigin(w), KeyID: p.Key.ID, Group: w.Group, Account: p.Before[p.Target].ID, Until: time.Now().Add(15 * time.Second).Unix(), Expected: 100}
			if o.Engine == "local" {
				if len(ids) == 0 || len(ids) != r.Requests {
					return
				}
				q.Expected = r.Requests
				for _, id := range ids {
					ref := r.Channel
					if r.Audit != nil && r.Audit.Ref != "" {
						ref = r.Audit.Ref
					}
					q.Local = append(q.Local, identity(ref, "client:"+id))
				}
			}
			*proof = q
		}
	}()
	if o.Engine == "public" {
		root := w.Site.Root
		if w.cpa() {
			if p.Guard == nil || !o.GuardConsent || in.Secret != "" || secret == w.Admin {
				return r, errGuard
			}
			if err = p.activateGuard(ctx); err != nil {
				return
			}
			root += guard.Prefix
		}
		// The outbound credential must be the exact short-lived grant minted
		// for this batch, not just a string that happens to look like a key.
		if w.cpa() {
			if p.Guard.Scope.Digest != guard.Digest(secret) || p.Guard.Scope.Expires <= time.Now().Unix() {
				return r, errGuard
			}
		} else if p.Key == nil || !p.Key.Created || p.Key.Proof != identity("window-key", secret) || p.Key.Quota != o.Quota || p.Key.Expires <= time.Now().Unix() || secret == w.Admin || secret == w.User {
			return r, errWindowKey
		}
		err = auditRun(ctx, store, in, root, secret, &r, progress)
	} else {
		if (o.Engine == "local" || o.Engine == quickEngine) && o.API != "" {
			in.check = func() error {
				current, e := b.windowConn(in)
				if e != nil || current.Admin != w.Admin || auditOrigin(current) != auditOrigin(w) {
					return errAccountChanged
				}
				return nil
			}
		}
		relay, e := newRelay(o.relayContext(ctx), p, in, secret, &b.receipts)
		if e != nil {
			return r, e
		}
		if o.Engine == quickEngine {
			err = runQuick(relay, in, &r, progress)
		} else if o.Engine == "native" {
			q := probeInput{clocks: in.clocks, budgeted: true, relay: relay, Strategy: in.Strategy, Format: in.Format, pulse: in.pulse, publish: in.publish, Native: in.Native, library: in.library, styles: in.styles, Protocol: in.Protocol, Model: in.Model, Secret: relay.capability, Endpoint: relay.base, PlainHTTP: true, Builtin: true, Confirm: true}
			q.check = func() error {
				current, e := b.windowConn(in)
				if e != nil || current.Admin != w.Admin || auditOrigin(current) != auditOrigin(w) {
					return errAccountChanged
				}
				return nil
			}
			ch := r.Channel
			r, err = runProbe(relay.ctx, q, func(step int) { progress(fmt.Sprintf("原生检测 %d/%d", step, o.Limit)) })
			r.Channel = ch
			if r.Fault != "" {
				err = errors.New(r.Fault)
			}
		} else {
			err = auditRun(relay.ctx, store, in, relay.base, relay.capability, &r, progress)
		}
		relay.close()
		ids = relay.ids
		r.Requests = relay.requests
		if (o.Engine == "native" || o.Engine == quickEngine) && !w.cpa() {
			r.Target = p.Target
			r.Binding = "window"
			r.Engine = o.Engine
			r.SiteScope = siteScope(w.Site)
			p.pinNative(&r, ids)
		}
		if relay.fault != nil && o.Engine == "native" {
			if err == nil {
				err = relay.fault
				r.rememberIssue(err.Error())
			}
			return
		}
		if relay.fault != nil {
			// Chanshui receives only the safe local error.
			r.rememberIssue(relay.fault.Error())
			return r, relay.fault
		}
		if err == nil && (len(ids) != r.Requests || r.Audit != nil && r.Audit.Reported != r.Requests) {
			return r, errReceipt
		}
	}
	if err != nil {
		return
	}
	if r.Requests == 0 || r.Requests > o.Limit || o.Engine == quickEngine && (r.Requests != o.Limit || len(r.Quick.Trials) != r.Requests) {
		return r, errReceipt
	}
	if p.Guard != nil {
		progress("先撤销服务端授权，核验逐次追踪与计数")
		if err = p.guardProof(ctx, &r, &b.receipts); err != nil {
			return
		}
	}
	progress("核对实际请求、归属与计量")
	if err = p.exclusive(ctx, true); err != nil {
		return
	}
	if !w.cpa() && (o.Engine == "native" || o.Engine == quickEngine) {
		if r.proof == nil {
			return r, errReceipt
		}
		return
	}
	if !w.cpa() && r.Audit != nil {
		*proof, err = p.auditProof(r, ids)
		return
	}
	if w.cpa() {
		err = p.checkCPA(ctx, &r)
	} else {
		err = p.checkSub(ctx, in, &r, ids, &b.receipts)
	}
	if err == nil {
		r.Account = p.Target
	}
	return
}
