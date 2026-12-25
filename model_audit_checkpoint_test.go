package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuditCheckpointLimitsAndConsent(t *testing.T) {
	o := windowOptions{Engine: "public", API: "web", Address: officialAudit, Transfer: true, Concurrency: 1, Preset: "standard"}
	v := o.Times.defaults()
	if v.Request != 360 || v.Lease != 10 || v.Read != 60 || v.Verify != 300 || v.Workers != 3 || o.accountTime(false) != 15*time.Minute || o.batchTime(1, false) >= o.batchTime(2, false) || o.batchTime(20, false) != 3*time.Hour {
		t.Fatal(v)
	}
	o.Pelican = true
	o.DrawConsent = true
	if o.accountTime(false) != 20*time.Minute || o.accountTime(true) != 8*time.Minute || limits(o.relayContext(context.Background())).insideTotal != 360*time.Second {
		t.Fatal("effective clocks")
	}
	for _, bad := range []auditLimits{{Request: 9}, {Request: 601}, {Lease: 11}, {Lease: 21, Extend: true}, {Lease: 10, Extend: true}, {Workers: 4}, {Normal: -1}, {Drawing: 31}, {Read: 91}, {Verify: 601}} {
		o.Times = bad
		if o.checkService(true) == nil {
			t.Fatal(bad)
		}
	}
	o.Times = auditLimits{Lease: 20, Extend: true, Request: 600}
	if o.checkService(true) != nil {
		t.Fatal("explicit consent")
	}
	o.API = "v1"
	o.Preset = "custom"
	o.Sections = []string{"pelican"}
	o.Concurrency = 0
	if o.checkService(true) != nil || guardSections(o) {
		t.Fatal("solo gate")
	}
	o.Sections = append(o.Sections, "tools")
	if o.checkService(true) == nil {
		t.Fatal("mixed solo")
	}
	g, b, w, in := newMockWindow(t, false)
	in.Window.API = "v1"
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"tools"}
	in.Window.Times.Lease = 18
	if _, e := testRound(context.Background(), b, w, in); !errors.Is(e, errAuditLimits) || g.issued != 0 || g.writes != 0 {
		t.Fatal("unapproved extension", e)
	}
	p := &recoveryPlan{Conn: w}
	if _, e := p.leaseFor(context.Background(), g.store, 1, 15, false); !errors.Is(e, errAuditLimits) || g.issued != 0 {
		t.Fatal("lease bypass")
	}
}

func auditCheckpointResume(t *testing.T, b *modelBook, ref string, auto bool) {
	t.Helper()
	b.handle("auditResume", probeInput{ReportRef: ref, Confirm: true, Window: windowOptions{Times: auditLimits{AutoRead: auto}}})
	if b.cancel == nil {
		t.Fatal("no resume", b.message)
	}
	select {
	case e := <-b.events:
		b.receive(e)
	case <-time.After(12 * time.Second):
		t.Fatal("resume hung")
	}
}
func TestAuditCheckpointResumeNoReplay(t *testing.T) {
	for _, mode := range []string{"body", "timeout", "truncated", "bad-gallery", "solo"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := newMockWindow(t, false)
			o := &in.Window
			o.API = "v1"
			o.Preset = "custom"
			o.Sections = []string{"tools"}
			o.Pelican = true
			o.DrawConsent = true
			o.Times.Request = 440
			o.Times.Read = 5
			o.Times.AutoRead = mode == "body"
			if mode == "solo" {
				o.Sections = []string{"pelican"}
			}
			var posts, polls, art atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("X-API-Key") != "" {
					t.Error("secret header")
				}
				enc := json.NewEncoder(out)
				switch req.URL.Path {
				case "/api/v1":
					enc.Encode(Fields{"name": "chanshui", "version": "v1", "rate_limit": Fields{"limit": 1, "window_seconds": 60}, "sections": []string{"pelican", "tools"}})
				case "/api/v1/audits":
					if req.Method != "POST" || posts.Add(1) != 1 {
						t.Error("replay")
						return
					}
					raw, _ := io.ReadAll(req.Body)
					var p Fields
					if json.Unmarshal(raw, &p) != nil || p.str("timeout") != "440" || !p.flag("pelican") || mode == "solo" && fmt.Sprint(p["sections"]) != "[pelican]" {
						t.Error("options")
					}
					req.Body = io.NopCloser(bytes.NewReader(raw))
					g.audit(out, req)
				case "/api/v1/audits/" + mockReportID:
					if req.Method != "GET" {
						t.Error("poll mutation")
					}
					n := polls.Add(1)
					if n == 1 && mode == "body" {
						out.Header().Set("Content-Length", "400")
						fmt.Fprint(out, `{"id":"private`)
						return
					}
					if n == 1 && mode == "timeout" {
						out.WriteHeader(200)
						out.(http.Flusher).Flush()
						<-req.Context().Done()
						return
					}
					if n > 1 {
						g.mu.Lock()
						if g.temp != nil || g.off[1] || g.off[2] || g.store.pending() {
							t.Error("poll before cleanup")
						}
						g.mu.Unlock()
					}
					probes := []Fields{{"id": "pelican", "status": "done"}}
					if mode != "solo" {
						probes = append(probes, Fields{"id": "tools", "status": "done"})
					}
					draw := Fields{"status": "ok", "has_svg": true, "html_bytes": 101, "output_tokens": 24576, "ms": 12560, "kline_binding": Fields{"status": "integrated", "expected": "do-not-retain"}, "note": "do-not-retain"}
					if mode == "truncated" {
						draw["truncated"] = true
						draw["stop_reason"] = "length"
					}
					enc.Encode(Fields{"control_token": "do-not-retain", "model": mockModel, "id": mockReportID, "report_id": mockReportID, "report_url": "/history?id=" + mockReportID, "status": "done", "probes": probes, "verdict": Fields{"pelican": draw, "usage": Fields{"requests": 1}, "total": Fields{"mode": "channel", "score": 83, "max": 100, "parts": []Fields{{"key": "tools", "known": true, "applicable": true, "points": 1, "max_points": 1}}}}})
				case "/api/reports/" + mockReportID + "/pelican":
					if req.Method != "GET" {
						t.Error("art mutation")
					}
					g.mu.Lock()
					if g.temp != nil || g.off[1] || g.off[2] || g.store.pending() {
						t.Error("gallery before cleanup")
					}
					g.mu.Unlock()
					id := mockReportID
					if art.Add(1) == 1 && mode == "bad-gallery" {
						id = strings.Repeat("b", 32)
					}
					enc.Encode(Fields{"model": mockModel, "report_id": mockReportID, "mine": Fields{"report_id": id, "model": mockModel, "html": mineSVG}, "peers": []Fields{{"html": "do-not-retain"}}})
				default:
					t.Error("unexpected endpoint")
					out.WriteHeader(404)
				}
			}))
			defer server.Close()
			o.Address = server.URL
			list, e := testRound(context.Background(), b, w, in)
			if len(list) != 1 || list[0].Audit == nil || g.store.pending() || g.temp != nil || g.deleted != 1 {
				t.Fatal("cleanup", e)
			}
			ref := list[0].Audit.Ref
			dir := filepath.Dir(filepath.Dir(b.path))
			b = openHistoryBook(dir)
			if mode == "timeout" || mode == "bad-gallery" {
				if list[0].Audit.ReadUntil == 0 || list[0].Art != nil && list[0].Art.Ref != "" {
					t.Fatal("lost retry or mismatched mine")
				}
				if mode == "timeout" && (e == nil || !strings.Contains(e.Error(), "读取响应体")) {
					t.Fatal("missing body stage", e)
				}
				auditCheckpointResume(t, b, ref, false)
			}
			r := b.history[0]
			a := r.Audit
			if a.Document.Status != "done" || a.Drawing == nil || a.Drawing.Tokens == nil || *a.Drawing.Tokens != 24576 || a.Drawing.KLine != "integrated" || a.ReadUntil != 0 {
				t.Fatalf("snapshot %v %#v %s", e, a, b.message)
			}
			if mode == "body" || mode == "timeout" {
				if e == nil || r.Account != "" || a.Max != 0 || polls.Load() != 2 {
					t.Fatal("late promotion", e, polls.Load())
				}
			} else if e != nil || r.Account == "" || mode != "solo" && a.Score != 83 || mode == "solo" && a.Max != 0 {
				t.Fatal("report lost or solo scored", e, a.Score)
			}
			if r.Art == nil || mode == "truncated" != (r.Art.Ref == "") {
				t.Fatal("unsafe or missing art", r.Art)
			}
			if posts.Load() != 1 || g.infer != 1 || g.issued != 1 || g.deleted != 1 {
				t.Fatal("replayed inference")
			}
			x, err := b.report(ref)
			if err != nil {
				t.Fatal(err)
			}
			plain, _ := json.Marshal(x)
			box, _ := os.ReadFile(b.archive().path(ref))
			for _, secret := range []string{"do-not-retain", mockAdmin, mockJWT, "sk-qp-", "client:tx-"} {
				if bytes.Contains(plain, []byte(secret)) || strings.Contains(b.script(), secret) {
					t.Fatal("secret persisted")
				}
			}
			if bytes.Contains(box, []byte(mockReportID)) || strings.Contains(b.script(), mockReportID) {
				t.Fatal("id exposed")
			}
		})
	}
}

func TestAuditCheckpointPendingRestartAndIdentity(t *testing.T) {
	dir := t.TempDir()
	b := openHistoryBook(dir)
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		if q.Method != "GET" || q.URL.Path != "/api/detect/"+mockReportID {
			t.Error("unsafe continuation")
		}
		id := mockReportID
		if polls.Add(1) > 1 {
			id = strings.Repeat("e", 32)
		}
		json.NewEncoder(out).Encode(Fields{"id": id, "job_id": mockReportID, "task_id": mockReportID, "report_id": mockReportID, "model": mockModel, "status": "running", "probes": []Fields{{"id": "tools", "status": "done"}, {"id": "pelican", "status": "running"}}})
	}))
	defer srv.Close()
	r := modelReport{Engine: "local", Target: "mock", Model: mockModel, At: time.Now().UnixMilli(), Binding: "window"}
	x, e := b.archive().beginAudit(&r, srv.URL, windowOptions{API: "web", Engine: "local", Pelican: true, Concurrency: 2, Preset: "fast"}, auditResponse{ID: mockReportID, Status: "queued"})
	if e != nil {
		t.Fatal(e)
	}
	b = openHistoryBook(dir)
	if len(b.history) != 1 || polls.Load() != 0 {
		t.Fatal("restart automatic access")
	}
	ref := r.Audit.Ref
	auditCheckpointResume(t, b, ref, false)
	b = openHistoryBook(dir)
	auditCheckpointResume(t, b, ref, true)
	if b.history[0].Audit.Completed != 1 || !strings.Contains(b.message, "不匹配") || polls.Load() != 2 {
		t.Fatal("overwrote partial or retried mismatch", b.message)
	}
	x, _ = b.report(ref)
	x.Base = "https://malformed.invalid"
	if x.validCursor() == nil {
		t.Fatal("untrusted origin")
	}
	x.Base = srv.URL
	x.Cursor.Until = time.Now().Unix() - 1
	if b.archive().writeReport(x) != nil {
		t.Fatal("vault")
	}
	b.handle("auditResume", probeInput{Confirm: true, ReportRef: ref})
	if b.cancel != nil || polls.Load() != 2 {
		t.Fatal("expired lookup")
	}
}

func TestAuditCheckpointReceiptResume575530(t *testing.T) {
	dir := t.TempDir()
	b := openHistoryBook(dir)
	r := syntheticAudit(t, b, 57)
	r.Audit.Completed = 20
	r.Audit.Total = 20
	r.Audit.API = "web"
	r.Recovery = "已撤权并恢复"
	var phase, active, peak, details, lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/api/v1/admin/usage" || req.Header.Get("X-API-Key") != mockAdmin {
			t.Error("not usage-only")
		}
		row := func(i int) Fields {
			cost := .001
			if phase.Load() == 2 && i == 1 {
				cost = .002
			}
			return Fields{"request_id": fmt.Sprintf("opaque:%03d", i), "account_id": 41, "api_key_id": 77, "group_id": 9, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": cost}
		}
		query := req.URL.Query()
		if query.Get("api_key_id") == "77" {
			lists.Add(1)
			n := 55
			if phase.Load() != 0 {
				n = 57
			}
			rows := make([]Fields, n)
			for i := range rows {
				rows[n-1-i] = row(i)
			}
			mockPage(out, rows)
			return
		}
		var i int
		if _, e := fmt.Sscanf(query.Get("request_id"), "opaque:%03d", &i); e != nil {
			t.Error("exact id")
		}
		details.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(7 * time.Millisecond)
		if phase.Load() == 0 && i >= 30 {
			out.WriteHeader(503)
			return
		}
		mockPage(out, []Fields{row(i)})
	}))
	defer srv.Close()
	site := Site{ID: "offline", Root: srv.URL, Platform: subPlatform, ManageRoute: true}
	site.HTTPConsent = httpScope(site.Root, site.Platform)
	w := windowConn{Site: site, Group: 9, Version: "v8", Admin: mockAdmin, Model: r.Model}
	q := &auditBinding{Version: 12, Origin: auditOrigin(w), Account: 41, Group: 9, KeyID: 77, Expected: 57, Until: time.Now().Add(time.Hour).Unix(), Seconds: 20, Workers: 3}
	q.Authority = identity("cost-authority", q.Origin, r.Audit.Ref, w.Admin)
	x, _ := b.archive().loadReport(r.Audit.Ref)
	x.Binding = q
	live := func() bool { return true }
	e := b.archive().verifyBound(context.Background(), x, w, &r, live, &b.receipts, false)
	v := r.Audit.Verification
	if e == nil || v.Found != 55 || v.Passed != 30 || r.CostReports != 30 || math.Abs(r.Cost-.03) > 1e-8 || len(q.Proofs) != 30 || peak.Load() > 3 || peak.Load() < 2 || r.Account != "" || v.State == "complete" {
		t.Fatal("57/55/30", v, e, peak.Load())
	}
	t.Logf("20/20 unselected; 57 requests / %d ledger rows / %d verified; subtotal %.3f; peak %d", v.Found, v.Passed, r.Cost, peak.Load())
	r.Fault = e.Error()
	b.receive(probeEvent{result: r})
	b = openHistoryBook(dir)
	x, e = b.report(r.Audit.Ref)
	if e != nil || x.Binding == nil || len(x.Binding.Proofs) != 30 {
		t.Fatal("checkpoint", e)
	}
	raw, _ := json.Marshal(x.Binding)
	if bytes.Contains(raw, []byte("opaque:")) || strings.Contains(b.script(), "opaque:") {
		t.Fatal("raw receipt leaked")
	}
	before := details.Load()
	phase.Store(1)
	p := probeInput{ReportRef: r.Audit.Ref, Confirm: true, PlainHTTP: true}
	d := probeDirectory{site.ID: {key: mockAdmin, version: w.Version, site: site, rows: map[string]Row{r.Target: {ID: 42}}}}
	b.directory.Store(&d)
	b.handle("auditVerify", p)
	if b.cancel != nil || details.Load() != before {
		t.Fatal("stale binding")
	}
	d[site.ID].rows[r.Target] = Row{ID: 41}
	changed := d[site.ID]
	changed.key = "mock-rotated"
	d[site.ID] = changed
	b.handle("auditVerify", p)
	if b.cancel != nil || details.Load() != before {
		t.Fatal("changed management authority")
	}
	changed.key = mockAdmin
	d[site.ID] = changed
	b.handle("auditVerify", p)
	select {
	case ev := <-b.events:
		b.receive(ev)
	case <-time.After(8 * time.Second):
		t.Fatal("resume timeout")
	}
	final := b.history[0]
	if final.Audit.Verification.Passed != 57 || final.Account != "" || final.Audit.Max != 0 || details.Load()-before != 27 || final.CostReports != 57 || math.Abs(final.Cost-.057) > 1e-8 {
		t.Fatal("not incremental", final.Audit.Verification, details.Load()-before, final.Fault)
	}
	// A changed row in a new read invalidates the old proof, even if the ID set is unchanged.
	phase.Store(2)
	before = details.Load()
	var seen receiptWindow
	if e = x.Binding.verify(context.Background(), w, &r, live, &seen); e != nil || details.Load()-before != 57 || math.Abs(r.Cost-.058) > 1e-8 || lists.Load() < 9 {
		t.Fatal("mutated row reused", e, details.Load()-before, r.Cost, lists.Load())
	}
}

func TestAuditCheckpointAutoVerifyBoundAndMutation(t *testing.T) {
	for _, kind := range []string{"temporary", "continual", "mutation"} {
		t.Run(kind, func(t *testing.T) {
			b := openHistoryBook(t.TempDir())
			r := syntheticAudit(t, b, 2)
			r.Audit.API = "web"
			var details, lists atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" || req.URL.Path != "/api/v1/admin/usage" {
					t.Error("not usage GET")
				}
				row := func(id string) Fields {
					return Fields{"request_id": id, "account_id": 41, "api_key_id": 77, "group_id": 9, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .005}
				}
				id := req.URL.Query().Get("request_id")
				if id == "" {
					list := []Fields{row("id-a"), row("id-b")}
					if lists.Add(1) > 1 && kind == "mutation" {
						list[0]["actual_cost"] = .5
					}
					mockPage(out, list)
					return
				}
				details.Add(1)
				if id == "id-b" && (kind == "continual" || kind == "temporary" && lists.Load() == 1) {
					out.WriteHeader(503)
					return
				}
				mockPage(out, []Fields{row(id)})
			}))
			defer server.Close()
			w := windowConn{Site: Site{Root: server.URL, Platform: subPlatform}, Group: 9, Admin: mockAdmin}
			x, _ := b.archive().loadReport(r.Audit.Ref)
			q := &auditBinding{Origin: auditOrigin(w), Group: 9, KeyID: 77, Account: 41, Expected: 2, Until: time.Now().Add(time.Minute).Unix(), Version: 12}
			q.Authority = identity("cost-authority", q.Origin, r.Audit.Ref, w.Admin)
			x.Binding = q
			e := b.archive().verifyBound(context.Background(), x, w, &r, func() bool { return true }, &b.receipts, true)
			if r.Account != "" || r.Audit.Max != 0 {
				t.Fatal("late rating")
			}
			switch kind {
			case "temporary":
				if e != nil || details.Load() != 3 || lists.Load() != 3 || r.CostReports != 2 {
					t.Fatal("lost progress", e, details.Load(), lists.Load())
				}
			case "continual":
				if e == nil || details.Load() != 3 || lists.Load() != 2 || r.CostReports != 1 {
					t.Fatal("unbounded retry", e, details.Load(), lists.Load())
				}
			case "mutation":
				if !errors.Is(e, errReceipt) || len(q.Proofs) != 0 || r.CostReports != 0 || len(b.receipts) > 0 {
					t.Fatal("final set not enforced", e)
				}
			}
		})
	}
}
