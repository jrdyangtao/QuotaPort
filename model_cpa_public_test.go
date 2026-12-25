package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	guard "github.com/jrdyangtao/QuotaPort/internal/cpaguard"
)

const guardSite = "https://cpa.example.org/proxy"

// Only DNS and the final socket destination are replaced. Production window
// logic, sidecar, trace checks, report archive and sealed recovery run intact.
type guardFixture struct {
	*mockWindow
	b                     *modelBook
	w                     windowConn
	in                    probeInput
	handler               *guard.Server
	edge                  *httptest.Server
	disconnect, dropPause atomic.Bool
	key                   string
}

func guardRound(t *testing.T) *guardFixture {
	g, b, w, in := newMockWindow(t, true)
	w.Site.Root = guardSite
	w.Site.HTTPConsent = ""
	in.Secret = ""
	in.PlainHTTP = false
	in.Window.Engine = "public"
	in.Window.API = "v1"
	in.Window.Address = officialAudit
	in.Window.GuardConsent = true
	in.Window.Transfer = true
	in.Window.Quota = 0
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"fingerprint"}
	f := &guardFixture{mockWindow: g, b: b, w: w, in: in}
	oldLookup, oldSend := lookupPublicIPs, sendWindow
	t.Cleanup(func() { lookupPublicIPs = oldLookup; sendWindow = oldSend })
	lookupPublicIPs = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "cpa.example.org" && host != "chanshui.dev" {
			return nil, errPublic
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	f.restart(t)
	f.edge = httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		switch {
		case strings.HasPrefix(q.URL.Path, guard.Prefix+"/"):
			if q.URL.Path == guard.Control && q.Header.Get("Authorization") != "" {
				t.Error("management credential sent to guard")
			}
			if f.disconnect.Load() {
				out.WriteHeader(503)
				return
			}
			f.handler.ServeHTTP(out, q)
		case strings.HasPrefix(q.URL.Path, "/v8/management/"):
			if q.Method != "GET" {
				t.Error("unguarded management change")
			}
			g.gateway(out, q)
		case q.URL.Path == "/api/v1/audits":
			raw, _ := io.ReadAll(q.Body)
			var data Fields
			if q.Header.Get("Authorization") != "" || json.Unmarshal(raw, &data) != nil || data["concurrency"] != nil || data["pelican"] != false || data.str("base_url") != guardSite+guard.Prefix || !strings.HasPrefix(data.str("api_key"), "sk-qp-") || bytes.Contains(raw, []byte(mockAdmin)) || bytes.Contains(raw, []byte(mockInference)) || bytes.Contains(raw, []byte("idx")) {
				t.Error("untrusted audit payload")
				out.WriteHeader(400)
				return
			}
			f.key = data.str("api_key")

			if g.fault != "wait" {
				res := f.call(t, f.key)
				res.Body.Close()
				if g.fault == "" && res.StatusCode != 200 {
					t.Errorf("guard status %d", res.StatusCode)
				}
			}
			g.once.Do(func() { close(g.started) })
			out.WriteHeader(202)
			json.NewEncoder(out).Encode(Fields{"id": mockReportID, "report_id": mockReportID, "report_url": "/history?id=" + mockReportID, "poll_url": "/api/v1/audits/" + mockReportID, "status": "queued", "sections": []string{"fingerprint"}})
		case q.URL.Path == "/api/v1/audits/"+mockReportID:
			proto := "openai"
			if g.fault == "wrong-protocol" {
				proto = "chat"
			}
			json.NewEncoder(out).Encode(Fields{"id": mockReportID, "report_id": mockReportID, "report_url": "/history?id=" + mockReportID, "model": mockModel, "status": "done", "probes": []Fields{{"id": "fingerprint", "status": "done"}}, "verdict": Fields{"protocol": proto, "sections": []string{"fingerprint"}, "usage": Fields{"requests": 1, "input_tokens": 11, "output_tokens": 2}, "fingerprint": Fields{"basis": "numeric", "top_model": "gpt-6.3-astra", "top_prob": 0.93, "sample_count": 3}, "total": Fields{"mode": "channel", "score": 83, "max": 100, "parts": []Fields{{"key": "fingerprint", "applicable": true, "known": true, "points": 8, "max_points": 10}}}}})
		default:
			g.audit(out, q)
		}
	}))
	t.Cleanup(f.edge.Close)
	sendWindow = func(_ *http.Client, q *http.Request) (*http.Response, error) {
		switch q.URL.Host {
		case "chanshui.dev":
			if q.Header.Get("Authorization") != "" || !strings.HasPrefix(q.URL.Path, "/api/v1") {
				t.Fatal("wrong official outbound")
			}
		case "cpa.example.org":
			if !strings.HasPrefix(q.URL.Path, "/proxy/") {
				t.Fatal("wrong CPA origin")
			}
			q.URL.Path = strings.TrimPrefix(q.URL.Path, "/proxy")
		default:
			t.Fatal("unknown request destination")
		}
		edge, _ := url.Parse(f.edge.URL)
		q.URL.Host = edge.Host
		q.Host = edge.Host
		res, e := sendProbe(f.edge.Client(), q)
		if e == nil && q.URL.Path == guard.Control && f.dropPause.Load() {
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(data))
			var st guard.State
			json.Unmarshal(data, &st)
			if len(st.Paused) > 0 && st.Phase == "reserved" && f.dropPause.Swap(false) {
				return nil, errGuard
			}
		}
		return res, e
	}
	pool, e := w.read(context.Background(), true, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.in.Window.Scope = w.consent(pool)
	f.in.Accounts = pool.order()[:1]
	return f
}
func (f *guardFixture) restart(t *testing.T) {
	var e error
	f.handler, e = guard.New(guardSite, strings.TrimPrefix(f.root.URL, "http://"), mockAdmin, mockInference)
	if e != nil {
		t.Fatal(e)
	}
}
func (f *guardFixture) call(t *testing.T, key string) *http.Response {
	q, _ := http.NewRequest("POST", f.edge.URL+guard.Prefix+"/v1/responses", strings.NewReader(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":"test"}],"max_output_tokens":100,"stream":true}`))
	q.Header.Set("Authorization", "Bearer "+key)
	res, e := f.edge.Client().Do(q)
	if e != nil {
		t.Error(e)
		return &http.Response{Body: http.NoBody}
	}
	return res
}
func (f *guardFixture) denied(t *testing.T, key string) {
	r := f.call(t, key)
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatalf("stale grant %d", r.StatusCode)
	}
}
func TestPublicCPAOffline(t *testing.T) {
	for _, fault := range []string{"", "trace", "mixed", "redirect", "wrong-protocol", "wait", "lost-pause"} {
		t.Run(fault, func(t *testing.T) {
			f := guardRound(t)
			f.fault = fault
			f.dropPause.Store(fault == "lost-pause")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if fault == "wait" {
				go func() {
					select {
					case <-f.started:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			hist, e := testRound(ctx, f.b, f.w, f.in)
			if (e == nil) != (fault == "") || f.store.pending() || f.off[1] || f.off[2] || !f.off[3] || f.writes != 2 {
				t.Fatalf("run=%v writes=%d pending=%t", e, f.writes, f.store.pending())
			}
			if len(hist) != 1 {
				t.Fatalf("history %d", len(hist))
			}
			r := hist[0]
			if fault == "" {
				if r.Account != r.Target || r.Audit == nil || !r.Audit.Public || r.Audit.Score != 83 || !r.coherent() || len(r.Receipts) != 1 {
					t.Fatalf("missing proof: %+v", r.Audit)
				}
			} else if r.Account != "" || r.Audit != nil && r.Audit.Max != 0 {
				t.Fatal("unverified attribution promoted")
			}
			if fault == "trace" || fault == "mixed" || fault == "wrong-protocol" || fault == "" {
				if r.Audit == nil || r.Audit.Document == nil {
					t.Fatal("independent report missing")
				}
				if _, err := f.store.reports().loadReport(r.Audit.Ref); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range []string{mockAdmin, mockInference, "sk-qp-", "tx-", "private-account-"} {
				if strings.Contains(f.b.script(), v) {
					t.Fatal("secret in history")
				}
			}
			if f.key != "" {
				f.denied(t, f.key)
			}
		})
	}
}
func (f *guardFixture) active(t *testing.T) (*recoveryPlan, string) {
	ctx := context.Background()
	if err := f.store.checkDirectory(true); err != nil {
		t.Fatal(err)
	}
	pool, e := f.w.read(ctx, true, nil)
	if e != nil {
		t.Fatal(e)
	}
	p := &recoveryPlan{Conn: f.w, Target: f.in.Accounts[0], Before: pool, Writes: map[string]string{}, Created: time.Now().Unix()}
	key, e := p.reserveGuard(ctx, f.store, f.in)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.isolate(ctx, f.store); e != nil {
		t.Fatal(e)
	}
	if e = p.activateGuard(ctx); e != nil {
		t.Fatal(e)
	}
	return p, key
}
func TestPublicCPARecovery(t *testing.T) {
	f := guardRound(t)
	ctx := context.Background()
	p, key := f.active(t)
	data, _ := os.ReadFile(f.store.pathName())
	if bytes.Contains(data, []byte(key)) {
		t.Fatal("capability persisted")
	}
	f.disconnect.Store(true)
	if !errors.Is(f.store.restore(ctx, p), errPending) || f.writes != 1 || !f.store.pending() {
		t.Fatal("restored before revoke")
	}
	f.disconnect.Store(false)
	f.restart(t)
	f.denied(t, key)
	if e := f.store.recover(); e != nil || f.writes != 2 || f.store.pending() {
		t.Fatal("restart", e)
	}
	f.in.Accounts = f.in.Accounts[:0]
	pool, e := f.w.read(ctx, true, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.in.Accounts = pool.order()[1:]
	p, next := f.active(t)
	if next == key {
		t.Fatal("reused grant")
	}
	f.denied(t, key)
	f.mu.Lock()
	for i := 1; i <= 2; i++ {
		if f.off[i] {
			f.revision[i]++
		}
	}
	f.mu.Unlock()
	if e := f.store.restore(ctx, p); !errors.Is(e, errPending) || !f.store.pending() || f.writes != 3 {
		t.Fatal("overwrote foreign revision", e)
	}
	f.denied(t, next)
}
func TestPublicCPAGates(t *testing.T) {
	f := guardRound(t)
	ctx := context.Background()
	if e := f.b.validateWindow(f.in, f.w); e != nil {
		t.Fatal(e)
	}
	for _, mut := range []func(*probeInput){func(p *probeInput) { p.Window.GuardConsent = false }, func(p *probeInput) { p.Window.Transfer = false }, func(p *probeInput) { p.Secret = mockInference }, func(p *probeInput) { p.Secret = mockAdmin }, func(p *probeInput) { p.Window.Preset = "deep" }, func(p *probeInput) { p.Window.Sections = []string{"web"} }, func(p *probeInput) { p.Window.Address = "https://other.example" }} {
		v := f.in
		mut(&v)
		if f.b.validateWindow(v, f.w) == nil {
			t.Fatal("unsafe admission")
		}
	}
	for _, root := range []string{"https://127.0.0.1", "https://192.168.10.32", "http://example.org", "https://site.local"} {
		w := f.w
		w.Site.Root = root
		if _, e := w.guardReady(ctx, nil); e == nil {
			t.Fatal(root)
		}
	}
	f.disconnect.Store(true)
	if _, e := testRound(ctx, f.b, f.w, f.in); e == nil || f.writes != 0 || f.store.pending() {
		t.Fatal("unguarded CPA admitted")
	}
}
