package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	guard "github.com/jrdyangtao/QuotaPort/internal/cpaguard"
)

var errGuard = errors.New("CPA 公网需要独立 v8、公网 HTTPS、同源 qp-cpa-guard/1 服务端限时授权与独占维护；请部署组件、核对时钟与权限或改用本地")
var errRevoke = errors.New("CPA 限时授权撤销或排空未获确认，禁止恢复调度；请检查组件后紧急恢复")

// This is the only credential data in the sealed recovery journal. Never store
// the capability itself. Site management authentication stays on its own path.
type guardPlan struct {
	Scope guard.Scope
	CAS   string
}

func (w windowConn) guardCall(ctx context.Context, c guard.Command) (guard.State, error) {
	var st guard.State
	if !w.cpa() || w.Version != "v8" || len(w.Admin) < 16 || !strings.HasPrefix(w.Site.Root, "https://") {
		return st, errGuard
	}
	c.Site = w.Site.Root
	c.Nonce = guard.Random()
	c.At = time.Now().Unix()
	c.Sign(w.Admin)
	client, e := pinnedPublicClient(ctx, w.Site.Root)
	if e != nil {
		return st, e
	}
	defer client.CloseIdleConnections()
	if windowJSON(ctx, client, http.MethodPost, w.Site.Root+guard.Control, nil, c, 200, &st) != nil || !st.Valid(w.Admin, c.Nonce) {
		return guard.State{}, errGuard
	}
	return st, nil
}
func (w windowConn) guardReady(ctx context.Context, pool windowPool) (guard.State, error) {
	if !w.cpa() || w.Version != "v8" || len(w.Admin) < 16 {
		return guard.State{}, errGuard
	}
	if strings.Contains(strings.ToLower(w.Site.Root), "sk-") {
		return guard.State{}, errPublic
	}
	for _, m := range pool {
		if !m.Off && !m.Eligible {
			return guard.State{}, errGuard
		}
	}
	st, e := w.guardCall(ctx, guard.Command{Action: "status"})
	if e != nil {
		return guard.State{}, e
	}
	if st.Phase != "idle" || st.InFlight != 0 {
		return guard.State{}, errGuard
	}
	return st, nil
}
func (p *recoveryPlan) guardStep(ctx context.Context, action, phase string, m poolMember) (guard.State, error) {
	g := p.Guard
	st, e := p.Conn.guardCall(ctx, guard.Command{Action: action, CAS: g.CAS, Scope: g.Scope, Index: m.Index, File: m.File, Revision: m.Revision})
	if e != nil || st.Phase != phase || phase != "idle" && st.Scope != g.Scope || action != "status" && st.CAS == g.CAS {
		return guard.State{}, errGuard
	}
	g.CAS = st.CAS
	return st, nil
}
func (p *recoveryPlan) reserveGuard(ctx context.Context, s windowStore, in probeInput) (string, error) {
	st, e := p.Conn.guardReady(ctx, p.Before)
	if e != nil {
		return "", e
	}
	key := "sk-qp-" + guard.Random()
	p.Guard = &guardPlan{CAS: st.CAS, Scope: guard.Scope{ID: guard.Random(), Index: p.Before[p.Target].Index, Model: in.Model, Protocol: in.Protocol, Digest: guard.Digest(key), Limit: in.Window.Limit, Expires: time.Now().Add(guard.TTL - 10*time.Second).Unix()}}
	if e = s.save(p); e != nil {
		p.Guard = nil
		return "", e
	}
	if _, e = p.guardStep(ctx, "reserve", "reserved", poolMember{}); e != nil {
		return "", e
	}
	return key, nil
}
func (p *recoveryPlan) change(ctx context.Context, m poolMember, off bool) error {
	if p.Guard == nil {
		return p.Conn.change(ctx, m, off)
	}
	action, phase := "restore", "revoked"
	if off {
		action, phase = "pause", "reserved"
	}
	st, e := p.guardStep(ctx, action, phase, m)
	if e != nil {
		return e
	}
	if off {
		rev := st.Paused[m.Index]
		if rev == "" || rev == m.Revision {
			return errDrift
		}
		p.Writes[m.Mark] = rev
	}
	return nil
}
func (p *recoveryPlan) activateGuard(ctx context.Context) error {
	if _, e := p.guardStep(ctx, "activate", "active", poolMember{}); e != nil {
		return e
	}
	st, e := p.guardStep(ctx, "status", "active", poolMember{})
	if e != nil || st.Used != 0 || st.InFlight != 0 || st.Fault || st.Scope.Expires <= time.Now().Unix() {
		return errGuard
	}
	return nil
}

// A signed, fresh tombstone fences a lost issue/activation ACK. Even an
// expired key is not enough: wait for both sidecar and CPA to drain.
func (p *recoveryPlan) revokeGuard(ctx context.Context) (guard.State, error) {
	st, e := p.Conn.guardCall(ctx, guard.Command{Action: "status"})
	if e != nil || st.Phase != "idle" && st.Scope != p.Guard.Scope {
		return guard.State{}, errRevoke
	}
	p.Guard.CAS = st.CAS
	if _, e = p.guardStep(ctx, "revoke", "revoked", poolMember{}); e != nil {
		return guard.State{}, errRevoke
	}
	for i := 0; i < 25; i++ {
		st, e = p.guardStep(ctx, "status", "revoked", poolMember{})
		if e != nil {
			break
		}
		if st.InFlight == 0 && p.Conn.quiet(ctx, nil) == nil {
			for mark, rev := range p.Writes {
				if rev == "" {
					p.Writes[mark] = st.Paused[p.Before[mark].Index]
				}
			}
			return st, nil
		}
		select {
		case <-ctx.Done():
			return guard.State{}, errRevoke
		case <-time.After(200 * time.Millisecond):
		}
	}
	return guard.State{}, errRevoke
}
func (p *recoveryPlan) guardProof(ctx context.Context, r *modelReport, seen *receiptWindow) error {
	st, e := p.revokeGuard(ctx)
	if e != nil {
		return e
	}
	if st.Fault || st.Used != r.Requests || r.Requests < 1 || r.Audit == nil || r.Audit.Reported != r.Requests || len(st.Traces) != r.Requests {
		return errTrace
	}
	relay := auditRelay{plan: p, seen: seen}
	for _, trace := range st.Traces {
		h := http.Header{}
		h.Set("X-CPA-TRACE-ID", trace)
		if relay.capture(h) != nil {
			return errTrace
		}
	}
	return nil
}

// General presets also run deliberate protocol violations, remote media and
// uncapped requests. Do not relax the service policy to make a preset pass.
func guardSections(o windowOptions) bool {
	if o.Pelican || o.Concurrency != 0 || o.API == "web" || o.Preset != "custom" || len(o.Sections) == 0 {
		return false
	}
	for i, k := range o.Sections {
		if !slices.Contains([]string{"fingerprint", "injection", "tools", "tokenizer"}, k) || slices.Contains(o.Sections[:i], k) {
			return false
		}
	}
	return true
}
func guardReport(raw json.RawMessage, job auditResponse, o windowOptions, protocol string) bool {
	var doc struct {
		Verdict struct {
			Protocol string
			Sections []string
		}
		Probes []struct{ ID, Status, Error string }
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Verdict.Protocol != protocol || !guardSections(o) || len(job.Skipped) > 0 {
		return false
	}
	same := func(got []string) bool {
		if len(got) != len(o.Sections) {
			return false
		}
		for _, k := range o.Sections {
			if !slices.Contains(got, k) {
				return false
			}
		}
		return true
	}
	var ids []string
	for _, p := range doc.Probes {
		if p.Error != "" || p.Status != "done" {
			return false
		}
		ids = append(ids, p.ID)
	}
	return same(ids) && same(job.Sections) && same(doc.Verdict.Sections)
}
