package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const maxProbeBatch = 20

type probeRoute struct{ Mark, Endpoint, Secret string }
type probeJob struct {
	input    probeInput
	mark     string
	snapshot probeSite
}

func (b *modelBook) sites() probeDirectory {
	if d := b.directory.Load(); d != nil {
		return *d
	}
	return nil
}
func withinSite(root, endpoint string) bool {
	u, e := gatewayURL(root)
	v, f := gatewayURL(endpoint)
	return e == nil && f == nil && u.Scheme == v.Scheme && strings.EqualFold(u.Host, v.Host) && strings.HasPrefix(v.Path, u.Path+"/")
}
func (d probeDirectory) validateInference(p probeInput) error {
	for _, s := range d {
		if s.key != "" && (s.key == p.Secret || strings.Contains(p.Model, s.key)) {
			return errors.New("不得使用已连接站点的管理密钥，请填写独立的推理 Key")
		}
	}
	if p.Site != "" && !withinSite(d[p.Site].site.Root, p.endpoint()) {
		return errors.New("端点必须位于所选站点及其路径下，请核对前缀与协议；其他地址请选择手动输入")
	}
	if !p.valid() {
		return errors.New("请核对端点、协议、模型和本次推理 Key；无认证和明文 HTTP 需单独确认")
	}
	return nil
}
func (d probeDirectory) plan(p probeInput) ([]probeJob, error) {
	if !p.nativeValid(p.Builtin && !p.SelfTest) {
		return nil, errNativePlan
	}
	t := d[p.Site]
	if p.Site != "" && (t.site.ID != p.Site || t.site.Disabled || !t.site.approved() || strings.HasPrefix(t.site.Root, "http://") && !p.PlainHTTP) {
		return nil, errAccountChanged
	}
	if p.Codex && (p.Site == "" || p.SelfTest || p.Verify || p.Protocol != responsesProtocol || t.site.Platform != cpaPlatform || len(p.Routes) > 0 || len(p.Accounts) == 0 || p.Model == "" || safeSlug(p.Model) != p.Model) {
		return nil, errAccountChanged
	}
	if p.Site != "" && platform(t.site.Platform) == subPlatform && !p.SelfTest && (t.key == "" || len(t.rows) == 0) {
		return nil, errors.New("请先刷新 Sub2API 站点，需可核对的账号和用量读取权限")
	}
	if p.Dedicated || p.SubTargets != nil {
		return p.subJobs(d, t)
	}
	if !p.SelfTest && len(p.Routes) == 0 && len(p.Accounts) == 0 {
		if err := d.validateInference(p); err != nil {
			return nil, err
		}
		return []probeJob{{input: p, snapshot: t}}, nil
	}
	if p.Site == "" || !p.Confirm || p.Secret != "" || p.Endpoint != "" || p.NoAuth || p.SelfTest && (p.Enroll || p.Builtin || p.Vocabulary != "" || p.Protocol != "" || len(p.Routes) > 0) || !p.SelfTest && !p.Codex && len(p.Accounts) > 0 {
		return nil, errAccountChanged
	}
	if p.Verify && (!p.SelfTest || t.site.Platform != cpaPlatform || t.version != "v8") {
		return nil, errors.New("仅 CPA v8 可选定向推理自检；不可用时不会自动切换或重试")
	}
	quotaOnly := t.site.Platform == cpaPlatform && !p.Verify
	if p.SelfTest && (quotaOnly && p.Model != "" || !quotaOnly && (p.Model == "" || safeSlug(p.Model) != p.Model)) {
		return nil, errors.New("请核对自检类型及请求模型")
	}
	for _, s := range d {
		if s.key != "" && strings.Contains(p.Model, s.key) {
			return nil, errors.New("请检查模型 ID")
		}
	}
	routes := p.Routes
	if p.SelfTest || p.Codex {
		for _, mark := range p.Accounts {
			routes = append(routes, probeRoute{Mark: mark})
		}
	}
	if len(routes) < 1 || len(routes) > maxProbeBatch {
		return nil, errors.New("每批请选择 1–20 个可定向的账号记录")
	}
	p.Accounts = nil
	p.Routes = nil
	var jobs []probeJob
	seen := map[string]bool{}
	distinct := map[[2]string]bool{}
	for _, route := range routes {
		if _, ok := t.rows[route.Mark]; !ok || seen[route.Mark] {
			return nil, errAccountChanged
		}
		seen[route.Mark] = true
		q := p
		if p.Codex {
			var err error
			q.direct, err = t.codexTarget(route.Mark)
			if err != nil {
				return nil, err
			}
		} else if !p.SelfTest {
			q.Secret = route.Secret
			q.Endpoint = route.Endpoint
			if err := d.validateInference(q); err != nil {
				return nil, err
			}
			pair := [2]string{q.endpoint(), q.Secret}
			if distinct[pair] {
				return nil, errors.New("多个目标使用相同端点和密钥，无法区分；请提供独立路由或改做一次渠道检测")
			}
			distinct[pair] = true
		}
		jobs = append(jobs, probeJob{input: q, mark: route.Mark, snapshot: t})
	}
	return jobs, nil
}

func (b *modelBook) runJobs(ctx context.Context, jobs []probeJob) {
	for i, j := range jobs {
		p := j.input
		if ctx.Err() != nil {
			b.events <- probeEvent{err: errors.New("已取消，后续目标未发送")}
			return
		}
		current := j.snapshot
		sameSite := func(s probeSite) bool {
			return s.site.ID == p.Site && s.site.Root == current.site.Root && s.key == current.key && s.version == current.version && s.site.Platform == current.site.Platform && !s.site.Disabled && s.site.approved()
		}
		if p.Site != "" && !sameSite(b.sites()[p.Site]) {
			b.events <- probeEvent{err: errAccountChanged}
			return
		}
		if j.mark != "" {
			if _, ok := b.sites()[p.Site].rows[j.mark]; !ok {
				b.events <- probeEvent{err: errAccountChanged}
				return
			}
		}
		progress := func(step int) { b.events <- probeEvent{step: step, number: i + 1} }
		var r modelReport
		var err error
		limit := 8 * time.Minute
		if p.SelfTest {
			limit = 3 * time.Minute
		}
		if p.Builtin {
			limit = nativeTime(p.Native)
			p.budgeted = true
			p.pulse = probePulse{Site: p.Site, Target: j.mark, Model: p.Model, Protocol: p.Protocol, Number: i + 1, Count: len(jobs)}
			p.publish = b.publishPulse
		}
		p.clocks.Target = time.Now().Add(limit)
		child, cancel := context.WithDeadlineCause(ctx, p.clocks.Target, errAccountTime)
		if p.SelfTest {
			progress(1)
			r = current.selfCheck(child, j.mark, p.Model, p.Verify)
		} else {
			if p.Site != "" {
				p.check = func() error {
					d := b.sites()
					s := d[p.Site]
					if !sameSite(s) {
						return errAccountChanged
					}
					if _, ok := s.rows[j.mark]; j.mark != "" && !ok {
						return errAccountChanged
					}
					if p.Codex {
						return nil
					}
					return d.validateInference(p)
				}
			}
			if p.Site != "" && platform(current.site.Platform) == subPlatform {
				p.usage = &usageProbe{strict: p.Dedicated, site: current, target: j.mark, seen: &b.receipts, live: func(mark string) bool { _, ok := b.sites()[p.Site].rows[mark]; return ok }}
			}
			r, err = runProbe(child, p, progress)
			if p.Site != "" && err == nil {
				switch {
				case p.Codex:
					r.Binding = "codex"
					r.Account = j.mark
					r.Channel = identity("codex-credential", p.Site, current.version, j.mark)
				case p.usage != nil:
					r.Binding = "usage"
					if r.Requests > 0 && len(r.Receipts) == r.Requests && r.Fault == "" {
						r.Account = r.Receipts[0]
					}
					if p.Dedicated {
						r.Binding, r.Target = "dedicated", j.mark
						r.Channel = identity("sub-dedicated", p.Site, current.site.Root, r.Channel, j.mark, p.binding.group, p.binding.key, p.usage.effective)
					} else {
						r.Channel = identity("usage-record", p.Site, current.site.Root, r.Channel, r.Account, p.usage.effective, j.mark)
					}
				default:
					r.Account = j.mark
					r.Channel = identity("site-channel", p.Site, j.mark, r.Channel)
				}
			}
		}
		if p.Site != "" {
			r.SiteScope = siteScope(current.site)
		}
		cancel()
		b.pulse.Store(nil)
		stop := p.Builtin && (r.Fault != "" || r.FirstIssue != "") || (p.Codex || p.usage != nil) && r.Fault != "" || ctx.Err() != nil || err != nil || strings.Contains(r.Fault, "401") || strings.Contains(r.Fault, "429") || strings.Contains(r.Fault, "超时")
		more := i+1 < len(jobs) && !stop
		msg := ""
		if r.Fault != "" {
			msg = r.Fault
		}
		if len(jobs) > 1 && !more {
			msg = fmt.Sprintf("已处理 %d/%d 个目标，详见历史。%s", i+1, len(jobs), msg)
		}
		b.events <- probeEvent{result: r, err: err, enroll: p.Enroll, more: more, number: i + 1, message: msg}
		if !more {
			return
		}
	}
}
