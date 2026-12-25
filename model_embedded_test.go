package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	pack "github.com/jrdyangtao/QuotaPort/internal/chanshuipack"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEmbeddedAuthority(t *testing.T) {
	o := windowOptions{Engine: embeddedEngine, Preset: "fingerprint", Limit: 4}
	if !o.embeddedValid(false) {
		t.Fatal("safe")
	}
	for _, edit := range []func(*windowOptions){func(x *windowOptions) { x.Limit++ }, func(x *windowOptions) { x.Embedded.Parallel = true }, func(x *windowOptions) { x.Preset = "deep" }, func(x *windowOptions) { x.Address = "http://127.0.0.1:1" }, func(x *windowOptions) { x.Embedded.Pelican = true }, func(x *windowOptions) { x.Transfer = true }} {
		x := o
		edit(&x)
		if x.embeddedValid(true) {
			t.Fatal("implicit consent")
		}
	}
	o.Embedded.Enhanced = true
	o.Embedded.Pelican = true
	o.Embedded.DrawConsent = true
	o.Embedded.Parallel = true
	if !o.embeddedValid(true) || o.embeddedValid(false) {
		t.Fatal("concurrency")
	}
	for _, bad := range []Fields{{"store": true}, {"webhook_url": "data:"}, {"tools": []any{map[string]any{"type": "web_search"}}}, {"tools": []any{map[string]any{"type": "computer_use"}}}, {"include": []any{"web_search_call.action.sources"}}} {
		if _, e := embeddedBody(bad); e == nil {
			t.Fatal("unexpected capability")
		}
	}
	raw, e := embeddedBody(Fields{"model": mockModel})
	if e != nil || !bytes.Contains(raw, []byte(`"store":false`)) {
		t.Fatal("not private")
	}
	b := openModelBook(t.TempDir())
	if _, e = b.csPack(); e == nil {
		t.Fatal("no pack")
	}
	p := pack.Pack{Revision: pack.Commit}
	if p.Valid() {
		t.Fatal("empty pack")
	}
	p.Data[0] = []byte("synthetic")
	d, _ := json.Marshal(p)
	os.MkdirAll(filepath.Dir(b.path), 0700)
	os.WriteFile(b.csPackPath(), d, 0600)
	if _, e = b.csPack(); e == nil {
		t.Fatal("invalid digest")
	}
	var report modelReport
	report.embeddedArt(`<script>window.webkit.messageHandlers</script><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><circle cx="10" cy="20" r="4"/></svg>`)
	if report.Art.Ref == "" || bytes.Contains(report.artwork, []byte("webkit")) {
		t.Fatal("unsafe art")
	}
	for _, bad := range []string{`<svg viewBox="0 0 20 20"><script>bad</script></svg>`, `<svg viewBox="0 0 20 20"><image href="https://example.invalid"/></svg>`, `<svg viewBox="0 0 20 20"><circle onload="bad()"/></svg>`} {
		r := modelReport{}
		r.embeddedArt(bad)
		if r.Art.Ref != "" || r.artwork != nil {
			t.Fatal("active art")
		}
	}
}
func TestEmbeddedBudget(t *testing.T) {
	g, _, w, in := newMockWindow(t, true)
	_ = g
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := &recoveryPlan{Conn: w}
	b := newEmbeddedBudget(in.Window, func() bool { return true })
	if b.debit(ctx, p, []byte("same"), 4, 0) != nil || b.debit(ctx, p, []byte("same"), 4, 1) == nil || b.debit(ctx, p, []byte("other"), 4, 4) == nil {
		t.Fatal("retry or limit")
	}
	cancel()
	if b.debit(ctx, p, []byte("later"), 4, 2) == nil {
		t.Fatal("cancel")
	}
}
func TestEmbeddedFixtureIPC(t *testing.T) {
	path := os.Getenv("QP_EMBEDDED_FIXTURE")
	if path == "" {
		t.Skip("run with the isolated test executable")
	}
	p := pack.Input{Pack: pack.Pack{Revision: "OFFLINE-TEST"}, Capability: "sk-qp-" + strings.Repeat("A", 52), Protocol: "chat", Model: mockModel, Preset: "fingerprint", Limit: 16, Enhanced: true, Parallel: 1}
	for _, cpa := range []bool{true, false} {
		t.Run(fmt.Sprint(cpa), func(t *testing.T) {
			g, b, w, in := newMockWindow(t, cpa)
			o := &in.Window
			o.Engine = embeddedEngine
			o.Address = ""
			o.Limit = p.Limit
			o.Embedded.Enhanced = true
			o.Preset = p.Preset
			in.Protocol = "chat"
			in.check = func() error { return nil }
			s := g.store
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			before, e := w.read(ctx, true, nil)
			if e != nil {
				t.Fatal(e)
			}
			plan := &recoveryPlan{Conn: w, Before: before, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
			if s.checkDirectory(true) != nil || s.save(plan) != nil {
				t.Fatal("journal")
			}
			secret := mockInference
			if !cpa {
				secret, e = plan.lease(ctx, s, o.Quota)
				if e != nil {
					t.Fatal(e)
				}
			}
			if e = plan.isolate(ctx, s); e != nil {
				t.Fatal(e)
			}
			g.nativeReply = func(out http.ResponseWriter, f Fields, n int) {
				if f["store"] != false {
					t.Error("store")
				}
				var answer strings.Builder
				for i := 0; i < 330; i++ {
					fmt.Fprintf(&answer, "%d,", 1+(i*43)%157)
				}
				out.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(out, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n", answer.String())
			}
			relay, e := newRelay(ctx, plan, in, secret, &b.receipts)
			if e != nil {
				t.Fatal(e)
			}
			p.Base = relay.base
			p.Capability = relay.capability
			r := modelReport{Model: mockModel, Protocol: "chat", Engine: embeddedEngine, Target: plan.Target, Binding: "window", Platform: w.Site.Platform, At: time.Now().UnixMilli()}
			out, runErr := embeddedCommand(relay.ctx, path, p)
			relay.close()
			if runErr == nil {
				runErr = captureEmbedded(s, out, in, &r)
			}
			r.Requests = relay.requests
			var proof *auditBinding
			if runErr == nil {
				if cpa {
					runErr = plan.checkCPA(ctx, &r)
				} else {
					proof, runErr = plan.auditProof(r, relay.ids)
				}
			}
			if e = s.restore(ctx, plan); e != nil {
				t.Fatal(e)
			}
			if proof != nil && runErr == nil {
				runErr = proof.verify(ctx, w, &r, func() bool { return true }, &b.receipts)
			}
			t.Logf("IPC cpa=%v actual=%d helper=%d site=%d ids=%d receipts=%d costRows=%d revoked=%d writes=%d restored=%v error=%v relay=%v", cpa, r.Requests, out.Sent, g.infer, len(relay.ids), len(r.Receipts), r.CostReports, g.deleted, g.writes, !s.pending(), runErr, relay.fault)
			if runErr != nil || relay.fault != nil || r.Audit == nil || r.Audit.Document.Fingerprint.Top != mockModel || r.Requests != 5 || len(r.Receipts) != 5 || !cpa && r.CostReports != 5 || g.temp != nil || s.pending() || g.off[1] || g.off[2] {
				t.Fatal("end-to-end")
			}
			data, _ := json.Marshal(r)
			for _, v := range []string{mockAdmin, mockJWT, secret, relay.capability, "private-account-"} {
				if bytes.Contains(data, []byte(v)) {
					t.Fatal("secret")
				}
			}
		})
	}
}

func TestEmbeddedDrainAndQuota(t *testing.T) {
	for _, cpa := range []bool{true, false} {
		t.Run(fmt.Sprint(cpa), func(t *testing.T) {
			g, _, w, in := newMockWindow(t, cpa)
			ctx := context.Background()
			pool, e := w.read(ctx, true, nil)
			if e != nil {
				t.Fatal(e)
			}
			p := &recoveryPlan{Drain: true, Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
			s := g.store
			if s.checkDirectory(true) != nil || s.save(p) != nil {
				t.Fatal("journal")
			}
			if !cpa {
				if _, e := p.lease(ctx, s, 5); e != nil {
					t.Fatal(e)
				}
			}
			if e := p.isolate(ctx, s); e != nil {
				t.Fatal(e)
			}
			if !cpa {
				g.mu.Lock()
				g.temp["quota_used"] = 4.99
				g.mu.Unlock()
				a, c := context.WithTimeout(ctx, 10*time.Second)
				defer c()
				b := newEmbeddedBudget(in.Window, func() bool { return true })
				if b.debit(a, p, []byte("new"), 4, 0) == nil {
					t.Fatal("insufficient quota")
				}
			}
			// Recover from disk, not the in-process plan. A read-only busy observation
			// must not remove the journal or restore a peer while work is in flight.
			if cpa {
				g.mu.Lock()
				g.active = 1
				g.mu.Unlock()
				q, err := s.load()
				if err != nil || !q.Drain {
					t.Fatal("crash binding")
				}
				a, c := context.WithTimeout(ctx, 130*time.Millisecond)
				defer c()
				if s.restore(a, q) == nil || !s.pending() || g.writes != 1 {
					t.Fatal("unsafe recovery")
				}
				g.mu.Lock()
				g.active = 0
				g.mu.Unlock()
			}
			if e := s.restore(ctx, p); e != nil || s.pending() || g.writes != 2 || g.temp != nil || g.infer != 0 {
				t.Fatal("cleanup", e)
			}
		})
	}
}
func TestEmbeddedFixtureCrashCancel(t *testing.T) {
	path := os.Getenv("QP_EMBEDDED_FIXTURE")
	if path == "" {
		t.Skip("separate child sandbox fixture")
	}
	for _, mode := range []string{"crash", "cancel", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := newMockWindow(t, false)
			in.Protocol = "chat"
			in.Window.Engine = embeddedEngine
			in.Window.Limit = 4
			in.Window.Address = ""
			in.Window.Preset = "fingerprint"
			in.check = func() error { return nil }
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			pool, e := w.read(ctx, true, nil)
			if e != nil {
				t.Fatal(e)
			}
			s := g.store
			p := &recoveryPlan{Drain: true, Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
			if s.checkDirectory(true) != nil || s.save(p) != nil {
				t.Fatal("prepare")
			}
			secret, err := p.lease(ctx, s, 5)
			if err != nil || p.isolate(ctx, s) != nil {
				t.Fatal("isolate")
			}
			if mode == "redirect" {
				g.fault = "redirect"
			}
			if mode == "cancel" {
				g.nativeReply = func(out http.ResponseWriter, _ Fields, _ int) { cancel(); time.Sleep(25 * time.Millisecond) }
			}
			r, e := newRelay(ctx, p, in, secret, &b.receipts)
			if e != nil {
				t.Fatal(e)
			}
			m := mockModel
			if mode == "crash" {
				m = "model-crash"
			}
			input := pack.Input{Pack: pack.Pack{Revision: "OFFLINE-TEST"}, Base: r.base, Capability: r.capability, Model: m, Protocol: "chat", Preset: "fingerprint", Limit: 4, Parallel: 1}
			_, e = embeddedCommand(r.ctx, path, input)
			r.close()
			if e == nil {
				t.Fatal("unexpected success")
			}
			if err = s.restore(context.Background(), p); err != nil || s.pending() || g.writes != 2 || g.deleted != 1 || g.temp != nil || g.infer > 1 || mode == "crash" && g.infer != 0 || mode != "crash" && g.infer != 1 {
				t.Fatal("unsafe recovery", err, g.infer)
			}
			t.Logf("%s: sends=%d revoked=%d restored=%t", mode, g.infer, g.deleted, !s.pending())
		})
	}
}

func TestEmbeddedRedaction(t *testing.T) {
	for _, secret := range []string{"synthetic-admin", "synthetic-user", "synthetic-key", "synthetic-capability"} {
		for i := 1; i < len(secret); i++ {
			w := httptest.NewRecorder()
			r := io.MultiReader(strings.NewReader("data: "+secret[:i]), strings.NewReader(secret[i:]+"\n"))
			if relayStream(w, r, "synthetic-key", "synthetic-capability", "synthetic-admin", "synthetic-user") != errRelay || w.Body.String() != "data: " {
				t.Fatal("split credential")
			}
		}
	}
	for _, x := range []string{`{"input":[{"image_url":"https://example.invalid/x"}]}`, `{"messages":[{"content":[{"image_url":{"url":"file:///tmp/x"}}]}]}`, `{"input":[{"file_id":"x"}]}`, `{"tool_choice":{"type":"web_search"}}`} {
		var f Fields
		json.Unmarshal([]byte(x), &f)
		if _, e := embeddedBody(f); e == nil {
			t.Fatal("remote asset")
		}
	}
	var f Fields
	json.Unmarshal([]byte(`{"input":[{"image_url":"data:image/png;base64,aGk="}]}`), &f)
	if _, e := embeddedBody(f); e != nil {
		t.Fatal("inline")
	}
}
