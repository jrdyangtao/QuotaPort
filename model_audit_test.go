package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Entirely synthetic v1 envelope. No captured traffic, user files or tokens.
func syntheticAudit(t *testing.T, b *modelBook, n int) modelReport {
	t.Helper()
	r := modelReport{Binding: "window", Engine: "public", Platform: subPlatform, Protocol: "responses", Model: mockModel, At: time.Now().UnixMilli(), Channel: "opaque-route", Target: "opaque-target"}
	var probes []Fields
	for range 19 {
		probes = append(probes, Fields{"status": "done", "name": "private-account", "ms": 256})
	}
	fp := Fields{"basis": "numeric", "family": "gpt", "top_model": "gpt-6-astra", "top_prob": .937, "used_outputs": 4, "sample_min": 3, "low_confidence": false, "evidence": []Fields{{"usable": true, "parsed_count": 217, "expected_count": 220, "answer": "sk-qptest"}}, "results": []Fields{{"model": "gpt-6-astra", "probability": .937, "similarity": .882}, {"model": "gpt-6-sol", "probability": .063, "similarity": .76}}}
	parts := []Fields{{"key": "fingerprint", "points": 10, "max_points": 10, "known": true, "applicable": true, "contribution": 36}, {"key": "cache", "known": false, "applicable": false}}
	job := auditResponse{ID: mockReportID, Report: mockReportID, URL: "/history?id=" + mockReportID, Sections: []string{"tools", "fingerprint"}}
	raw, _ := json.Marshal(Fields{"id": mockReportID, "report_id": mockReportID, "report_url": job.URL, "status": "done", "created_at": "2026-12-23T02:00:00Z", "expires_at": time.Now().Add(time.Hour).Unix(), "model": mockModel, "probes": probes, "cert": Fields{"url": "https://evil.invalid/"}, "verdict": Fields{"scoring_version": "2026-12-14-v12-flagship-vision", "fingerprint": fp, "usage": Fields{"requests": n, "input_tokens": 140000, "cache_read_tokens": 6500, "cache_write_tokens": 190, "output_tokens": 17181}, "total": Fields{"mode": "channel", "score": 87, "max": 100, "parts": parts}, "capability": Fields{"score": 76, "max": 100, "iq_score": 79}, "tools": Fields{"answer": "<script>alert(123)</script>", "Authorization": "Bearer fake-admin", "user@example.invalid": "private-account", "api_key": "sk-qptest", "oauth": mockJWT, "token": "eyJhbGciOi.fake.fake", "password": "fake-pwd", "checks": []Fields{{"ok": true}}}}})
	var result auditResponse
	if json.Unmarshal(raw, &result) != nil {
		t.Fatal("fixture")
	}
	data, ok := normalizeAudit(raw, job, result, windowOptions{Engine: "public", Preset: "standard"}, &r)
	if !ok || r.Input != 146690 || r.Output != 17181 || r.Requests != n || r.Audit.Completed != 19 || r.Audit.Total != 19 || r.Audit.Document.Fingerprint.Top != "gpt-6-astra" || len(r.Audit.Document.Fingerprint.Results) != 2 || r.Audit.Document.Scoring == "" || r.Audit.Document.Capability.IQ == nil {
		t.Fatal("v1 normalization", r.Audit.Document)
	}
	if e := b.archive().capture(&r, officialAudit, job, result, data); e != nil {
		t.Fatal(e)
	}
	return r
}
func TestAuditCheckpointAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	b := openModelBook(dir)
	r := syntheticAudit(t, b, 65)
	ref := r.Audit.Ref
	// Simulated process loss after poll, before key cleanup/first usage lookup.
	b = openModelBook(dir)
	if len(b.history) != 1 || b.history[0].coherent() || b.history[0].Audit.Max != 0 || b.history[0].Audit.Verification.Checked != 0 || b.history[0].Audit.Document.Total.Score == nil || *b.history[0].Audit.Document.Total.Score != 87 {
		t.Fatal("lost independent checkpoint or inferred account score")
	}
	x, e := b.report(ref)
	if e != nil || x.trustedLink(time.Now()) != officialAudit+"/history?id="+mockReportID {
		t.Fatal("missing protected link", e)
	}
	for _, bad := range []string{"https://chanshui.dev.evil.invalid", "https://chanshui.dev@evil.invalid", "http://chanshui.dev", "https://chanshui.dev/path", "https://chanshui.dev:444", "https://chanshui.dev#x"} {
		c := *x
		c.Base = bad
		if c.trustedLink(time.Now()) != "" {
			t.Fatal("untrusted origin")
		}
	}
	for _, bad := range []string{"//evil.invalid", "/history?id=" + mockReportID + "&next=/", "javascript:alert(1)", "/history?id=%00", "/history?id=" + mockReportID + "#x"} {
		c := *x
		c.Link = bad
		if c.trustedLink(time.Now()) != "" {
			t.Fatal("untrusted path")
		}
	}
	if x.trustedLink(time.Now().Add(2*time.Hour)) != "" {
		t.Fatal("expired")
	}
	path := b.archive().path(ref)
	encrypted, _ := os.ReadFile(path)
	if bytes.Contains(encrypted, []byte(mockReportID)) || bytes.Contains(encrypted, []byte("gpt-6-astra")) {
		t.Fatal("plaintext report")
	}
	history, _ := os.ReadFile(b.path)
	for _, s := range []string{mockReportID, "/history?id=", "sk-qptest", mockJWT, "fake-admin", "private-account", "eyJhbGciOi", "user@example.invalid", "evil.invalid", "<script>", "fake-pwd"} {
		if strings.Contains(b.script()+string(history)+string(x.Data), s) {
			t.Fatal("leak", s)
		}
	}
	for _, md := range []bool{false, true} {
		name, e := x.exportFile(dir, md)
		if e != nil {
			t.Fatal(e)
		}
		p := filepath.Join(dir, name)
		info, _ := os.Stat(p)
		out, _ := os.ReadFile(p)
		if info.Mode().Perm() != 0600 || !md && !json.Valid(out) || !bytes.Contains(out, []byte("gpt-6-astra")) || !bytes.Contains(out, []byte("checks")) {
			t.Fatal("export")
		}
		for _, s := range []string{ref, mockReportID, r.Target, r.Channel, "sk-qptest", "private-account", "http://", "https://", "fake-pwd", "Bearer", "verified_cost_usd"} {
			if bytes.Contains(out, []byte(s)) {
				t.Fatal("export leak or invented cost", s)
			}
		}
	}
	if _, e := b.report("../../history.json"); e == nil {
		t.Fatal("path traversal")
	}
	b.handle("probeClear", probeInput{Confirm: true})
	if _, e := os.Stat(path); !os.IsNotExist(e) || len(openModelBook(dir).history) > 0 {
		t.Fatal("clear resurrected report")
	}
}
func TestAuditMissingAndBehavior(t *testing.T) {
	for _, fragment := range []string{`{}`, `{"fingerprint":{"basis":"behavioral","top_model":"openai/gpt-5.4","top_prob":0.9,"top_similarity":0.9,"results":[{"model":"openai/gpt-5.4","probability":0.9,"similarity":0.9}]}}`, `{"fingerprint":{"basis":"numeric","top_prob":3,"top_model":"sk-invalid"},"total":{"score":"oops","max":100}}`} {
		var r modelReport
		raw := []byte(`{"verdict":` + fragment + `}`)
		_, good := normalizeAudit(raw, auditResponse{}, auditResponse{Status: "done"}, windowOptions{}, &r)
		d := r.Audit.Document
		f := d.Fingerprint
		if good || d.Requests != nil || d.Input != nil || d.Total.Score != nil || f.Prob != nil || f.Samples != nil || f.Low != nil {
			t.Fatal("invented evidence")
		}
		if f.Basis == "behavioral" && (f.Similarity == nil || f.Results[0].Probability != nil) {
			t.Fatal("cosine reported as probability")
		}
	}
	dir := t.TempDir()
	b := openModelBook(dir)
	b.history = []modelReport{{Binding: "window", Audit: &auditSummary{Completed: 19, Reported: 65}, Fault: "legacy"}}
	b.persist()
	old := openModelBook(dir)
	if len(old.history) != 1 || old.history[0].Audit.Document != nil || old.history[0].Audit.Max != 0 {
		t.Fatal("backfilled old report")
	}
}
func TestAuditReadOnlyRecheckAfterRestart(t *testing.T) {
	dir := t.TempDir()
	b := openModelBook(dir)
	r := syntheticAudit(t, b, 65)
	var calls, lists, details atomic.Int32
	var denied atomic.Bool
	denied.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		q := req.URL.Query()
		if req.Method != "GET" || req.URL.Path != "/api/v1/admin/usage" || q.Get("exact_total") != "true" || req.Header.Get("X-API-Key") != mockAdmin || req.Header.Get("Authorization") != "" {
			t.Error("not a read-only usage request")
			out.WriteHeader(400)
			return
		}
		if denied.Load() {
			out.WriteHeader(403)
			return
		}
		row := func(i int) Fields {
			return Fields{"request_id": fmt.Sprintf("server:%03d", i), "account_id": 41, "group_id": 9, "api_key_id": 77, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .002, "input_tokens": 10, "cache_creation_tokens": 1, "cache_read_tokens": 5, "output_tokens": 3}
		}
		if q.Get("api_key_id") == "77" {
			page, _ := strconv.Atoi(q.Get("page"))
			if page == 1 && lists.Add(1) == 1 {
				mockPage(out, []Fields{row(0)})
				return
			}
			var items []Fields
			for i := (page - 1) * 25; i < min(page*25, 65); i++ {
				items = append(items, row(64-i))
			}
			if lists.Load() > 2 {
				slices.Reverse(items)
			}
			mockReply(out, Fields{"total": 65, "pages": 3, "page": page, "items": items})
			return
		}
		var i int
		if _, e := fmt.Sscanf(q.Get("request_id"), "server:%03d", &i); e != nil {
			t.Error("not exact")
		}
		details.Add(1)
		mockPage(out, []Fields{row(i)})
	}))
	defer server.Close()
	site := Site{ID: "offline", Root: server.URL, Platform: subPlatform, ManageRoute: true}
	site.HTTPConsent = httpScope(site.Root, site.Platform)
	w := windowConn{Site: site, Model: mockModel, Group: 9, Admin: mockAdmin, Version: "mock"}
	q := &auditBinding{Origin: auditOrigin(w), KeyID: 77, Group: 9, Account: 41, Expected: 65, Until: time.Now().Add(time.Minute).Unix()}
	var seen receiptWindow
	e := q.verify(context.Background(), w, &r, func() bool { return true }, &seen)
	r.Fault = e.Error()
	v := r.Audit.Verification
	if v.State != "permission" || v.Listed || v.Checked != 0 || v.Passed != 0 || r.Account != "" || r.Audit.Max != 0 || r.Audit.Document.Fingerprint.Top == "" {
		t.Fatal("0/65 hidden or incorrectly attributed", v)
	}
	x, _ := b.archive().loadReport(r.Audit.Ref)
	x.Binding = q
	if b.archive().writeReport(x) != nil {
		t.Fatal("proof")
	}
	b.receive(probeEvent{result: r})
	b = openModelBook(dir)
	d := probeDirectory{site.ID: {key: mockAdmin, site: site, version: w.Version, rows: map[string]Row{r.Target: {ID: 41}}}}
	b.directory.Store(&d)
	denied.Store(false)
	p := probeInput{ReportRef: r.Audit.Ref, Confirm: true}
	b.handle("auditVerify", p)
	if calls.Load() != 1 || b.cancel != nil {
		t.Fatal("HTTP without confirmation")
	}
	p.PlainHTTP = true
	b.handle("auditVerify", p)
	select {
	case e := <-b.events:
		b.receive(e)
	case <-time.After(12 * time.Second):
		t.Fatal("recheck timeout", b.message)
	}
	b = openModelBook(dir)
	r = b.history[0]
	v = r.Audit.Verification
	if !r.coherent() || len(b.history) != 1 || v.State != "complete" || v.Passed != 65 || v.Found != 65 || v.TokenRows != 65 || v.Input != 650 || r.Audit.Score != 87 || details.Load() != 65 || lists.Load() != 3 {
		t.Fatal("partial or double counted", v, r.Fault, b.message, details.Load(), lists.Load())
	}
	x, e = b.report(r.Audit.Ref)
	if e != nil || x.Binding != nil || strings.Contains(b.script(), "server:") || strings.Contains(b.script(), mockAdmin) {
		t.Fatal("stale proof or leaked request")
	}
	before := calls.Load()
	b.handle("auditVerify", p)
	if b.cancel != nil || calls.Load() != before {
		t.Fatal("no binding should not query")
	}
}
func TestAuditConflictsAndPartial(t *testing.T) {
	for _, kind := range []string{"mixed", "duplicate", "fields", "partial", "changed"} {
		t.Run(kind, func(t *testing.T) {
			b := openModelBook(t.TempDir())
			r := syntheticAudit(t, b, 2)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
				a := Fields{"request_id": "client:one", "account_id": 41, "group_id": 9, "api_key_id": 77, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .1}
				c := Fields{"request_id": "client:two", "account_id": 41, "group_id": 9, "api_key_id": 77, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .1}
				query := req.URL.Query()
				if query.Get("request_id") == a.str("request_id") {
					mockPage(out, []Fields{a})
					return
				}
				if query.Get("request_id") == c.str("request_id") {
					mockPage(out, []Fields{c})
					return
				}
				switch kind {
				case "mixed":
					c["account_id"] = 42
				case "fields":
					delete(c, "group_id")
				case "partial":
					mockPage(out, []Fields{a})
					return
				case "duplicate":
					page, _ := strconv.Atoi(query.Get("page"))
					mockReply(out, Fields{"items": []Fields{a}, "pages": 2, "page": page, "total": 2})
					return
				case "changed":
					if calls.Add(1) > 1 {
						c["account_id"] = 42
					}
				}
				mockPage(out, []Fields{a, c})
			}))
			defer server.Close()
			w := windowConn{Site: Site{Root: server.URL, Platform: subPlatform}, Group: 9, Admin: mockAdmin}
			q := auditBinding{Origin: auditOrigin(w), Group: 9, KeyID: 77, Account: 41, Expected: 2, Until: time.Now().Add(time.Minute).Unix()}
			var seen receiptWindow
			e := q.verify(context.Background(), w, &r, func() bool { return true }, &seen)
			v := r.Audit.Verification
			want := kind
			if kind == "changed" {
				want = "mixed"
			}
			if e == nil || v.State != want || r.Audit.Max != 0 || r.Account != "" || len(r.Receipts) != 0 || len(seen) != 0 || kind == "partial" && v.Passed != 1 {
				t.Fatal(kind, v, e)
			}
		})
	}
}
func TestAuditCleanupKeepsReport(t *testing.T) {
	g, b, w, in := newMockWindow(t, false)
	g.fault = "delete"
	list, e := testRound(context.Background(), b, w, in)
	if e == nil || len(list) != 1 || list[0].Audit.Document == nil || list[0].Audit.Max != 0 || list[0].Account != "" || !g.store.pending() {
		t.Fatal("failed cleanup must not discard report")
	}
	x, e := b.report(list[0].Audit.Ref)
	if e != nil || x.Binding != nil || x.trustedLink(time.Now()) != g.engine.URL+"/history?id="+mockReportID {
		t.Fatal("cleanup link", e)
	}
	g.mu.Lock()
	g.fault = ""
	g.mu.Unlock()
	if g.store.recover() != nil || g.store.pending() || g.temp != nil {
		t.Fatal("cleanup failed")
	}
}
func TestAuditExpiryAndRetention(t *testing.T) {
	dir := t.TempDir()
	b := openModelBook(dir)
	r := syntheticAudit(t, b, 1)
	ref := r.Audit.Ref
	x, e := b.archive().loadReport(ref)
	if e != nil {
		t.Fatal(e)
	}
	x.Binding = &auditBinding{Until: time.Now().Unix() - 1}
	r.Audit.Verification.RetryUntil = x.Binding.Until
	if b.archive().writeReport(x) != nil {
		t.Fatal("archive")
	}
	b.receive(probeEvent{result: r})
	b = openModelBook(dir)
	x, e = b.report(ref)
	if e != nil || x.Binding != nil || x.Snapshot.Audit.Document.Fingerprint.Top == "" {
		t.Fatal("expiry removed evidence or kept proof")
	}
	for range historyLimit - 1 {
		b.history = append(b.history, modelReport{Requests: 1})
	}
	b.receive(probeEvent{result: modelReport{Requests: 1}})
	if _, e := os.Stat(b.archive().path(ref)); !os.IsNotExist(e) {
		t.Fatal("evicted report retained")
	}
	if len(openModelBook(dir).history) != historyLimit {
		t.Fatal("history limit")
	}
}
