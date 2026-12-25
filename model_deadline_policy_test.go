package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func deadlineWindow(t *testing.T) (*mockWindow, *modelBook, windowConn, probeInput) {
	g, b, w, in := newMockWindow(t, false)
	in.Window.Engine = "native"
	in.Format = "sse"
	in.Window.Limit = 3
	in.Native = nativeOptions{Mode: "light", Rounds: 1, Budget: 3}
	return g, b, w, in
}
func testLimits(l wireLimits) context.Context {
	return context.WithValue(context.Background(), limitFixture{}, l)
}
func shortLimits() wireLimits {
	return wireLimits{time.Second, 90 * time.Millisecond, 420 * time.Millisecond, 270 * time.Millisecond, 750 * time.Millisecond}
}
func deadlineStream(out http.ResponseWriter, n int) {
	answer := accountBankText(n)
	out.Header().Set("Content-Type", "text/event-stream")
	for _, text := range []string{answer[:55], answer[55:]} {
		delta, _ := json.Marshal(Fields{"type": "response.output_text.delta", "delta": text})
		fmt.Fprintf(out, "data: %s\n\n", delta)
		out.(http.Flusher).Flush()
	}
	completed, _ := json.Marshal(Fields{"type": "response.completed", "response": mockResponse(answer, 10)})
	fmt.Fprintf(out, "data: %s\n\ndata: [DONE]\n\n", completed)
}
func TestDeadlineLayeredDeadlines(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		http       int
		matched    int
	}{
		{"upstream", "站点上游 · 等待响应头超时", 0, 1}, {"downstream", "本机到中继 · 等待响应头超时", 0, 1}, {"body", "站点上游请求总时限超时", 200, 2}, {"cut", "正文断流", 200, 2}, {"sse", "终帧", 200, 2}, {"reject", "HTTP 429", 429, 2}, {"manual", "用户主动取消", 0, 1}, {"sleep", "休眠", 0, 1}, {"restore", "HTTP 503", 503, 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			l := shortLimits()
			if tc.mode == "downstream" {
				l.outsideHead = 50 * time.Millisecond
				l.insideHead = 220 * time.Millisecond
			}
			ctx, stop := context.WithCancelCause(testLimits(l))
			defer stop(nil)
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				if !body.flag("stream") || body["store"] != false || body["max_output_tokens"] != float64(bankOutputLimit) {
					t.Error("not requesting native Responses SSE")
				}
				if n == 1 {
					time.Sleep(21 * time.Millisecond)
					json.NewEncoder(out).Encode(mockResponse(accountBankText(1), 10))
					return
				}
				if n != 2 {
					t.Error("paid retry")
					return
				}
				switch tc.mode {
				case "upstream", "downstream":
					time.Sleep(170 * time.Millisecond)
				case "body":
					out.WriteHeader(200)
					out.(http.Flusher).Flush()
					time.Sleep(490 * time.Millisecond)
				case "cut":
					out.Header().Set("Content-Length", "1000")
					fmt.Fprint(out, "truncated")
				case "sse":
					fmt.Fprint(out, "data: [DONE]\n\n")
				case "reject":
					out.WriteHeader(429)
					fmt.Fprint(out, "private-fixture-provider")
				case "manual":
					stop(errUserStop)
					time.Sleep(25 * time.Millisecond)
				case "sleep":
					stop(errSleep)
					time.Sleep(25 * time.Millisecond)
				case "restore":
					g.fault = "delete"
					out.WriteHeader(503)
				}
			}
			h, e := testRound(ctx, b, w, in)
			if e == nil || len(h) != 1 || g.infer != 2 || g.issued != 1 || g.off[1] || g.off[2] {
				t.Fatal("history, send or restore", e, len(h), g.infer)
			}
			r := h[0]
			v := r.NativeCheck
			if len(r.Steps) != 2 || r.Steps[0].HTTP != 200 || r.Steps[0].Format != "JSON" || r.Bank.Samples != 1 || r.Steps[1].HTTP != tc.http || !strings.Contains(r.FirstIssue, tc.want) || r.Fault != r.FirstIssue || r.Account != "" || r.Dimensions.Identity != nil || v == nil || v.Passed != tc.matched || r.CostReports != tc.matched {
				t.Fatalf("%s: %v %v %s / %s", tc.mode, r.Steps, v, r.Fault, r.FirstIssue)
			}
			if tc.mode == "restore" {
				if !g.store.pending() || v.Attempted || r.RecoveryFault == "" {
					t.Fatal("missing independent restoration fault")
				}
				g.mu.Lock()
				g.fault = ""
				g.mu.Unlock()
				if g.store.recover() != nil {
					t.Fatal("cleanup")
				}
			}
			if g.store.pending() || g.deleted != 1 || g.temp != nil {
				t.Fatal("recovery")
			}
			raw, _ := os.ReadFile(b.path)
			for _, x := range []string{"private-fixture", mockAdmin, mockJWT, "tx-1", "client:tx-2", accountBankText(1)[:55]} {
				if strings.Contains(b.script(), x) || bytes.Contains(raw, []byte(x)) {
					t.Fatal("leak")
				}
			}
			t.Logf("first=%s %dms second=%dms HTTP=%d cause=%s pinned=%d/%d recovery=%s", r.Steps[0].Sample, r.Steps[0].Millis, r.Steps[1].Millis, r.Steps[1].HTTP, r.Fault, v.Passed, r.Requests, r.Recovery)
		})
	}
}
func TestDeadlineEarlyHeadersAndStreaming(t *testing.T) {
	g, b, w, in := deadlineWindow(t)
	l := shortLimits()
	l.insideTotal = time.Second
	l.outsideTotal = 1400 * time.Millisecond
	g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
		if !body.flag("stream") {
			t.Error("stream not requested")
		}
		if n == 1 {
			out.Header().Set("Content-Type", "text/event-stream")
			out.Header().Set("X-Private-Reply", "private-upstream")
			out.WriteHeader(200)
			out.(http.Flusher).Flush()
			time.Sleep(350 * time.Millisecond)
			p := b.pulse.Load()
			if p == nil || p.HTTP != 200 || p.Step != 1 || !strings.Contains(p.Stage, "首字节") || p.Until <= p.Started {
				t.Error("missing live header", p)
			}
		}
		deadlineStream(out, n)
	}
	h, e := testRound(testLimits(l), b, w, in)
	if e != nil || len(h) != 1 || g.infer != 3 || !h[0].coherent() || h[0].Bank.Valid != 1 || h[0].Metered != 3 {
		t.Fatal(e, g.infer, h)
	}
	q := h[0].Steps[0]
	if q.Format != "SSE" || q.HeaderMS == nil || q.BodyMS == nil || *q.BodyMS-*q.HeaderMS < 250 {
		t.Fatal(q)
	}
}
func TestDeadlineReadOnlyReview(t *testing.T) {
	g, b, w, in := deadlineWindow(t)
	var delayed Fields
	g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
		if n == 2 {
			delayed = g.usage[1]
			g.usage = g.usage[:1]
			fmt.Fprint(out, "data: [DONE]\n\n")
			return
		}
		deadlineStream(out, n)
	}
	h, e := testRound(context.Background(), b, w, in)
	if e == nil || len(h) != 1 || h[0].NativeCheck.Passed != 1 || g.deleted != 1 || g.writes != 2 {
		t.Fatal(e, h)
	}
	v := h[0].NativeCheck
	s := b.archive()
	data, e := os.ReadFile(s.nativePath(v.Ref))
	if e != nil || bytes.Contains(data, []byte("client:")) || bytes.Contains(data, []byte("KeyID")) || bytes.Contains(data, []byte(mockAdmin)) {
		t.Fatal("plaintext evidence", e)
	}
	q := s.loadNative(v.Ref)
	if q == nil || len(q.Local) != 2 || q.Until > time.Now().Unix()+3600 {
		t.Fatal("binding not available")
	}
	r := h[0]
	r.Model = "changed"
	if q.valid(w, r) {
		t.Fatal("stale binding")
	}
	q.Until = time.Now().Unix() - 1
	if q.valid(w, h[0]) {
		t.Fatal("expired binding")
	}
	g.mu.Lock()
	g.usage = append(g.usage, delayed)
	g.mu.Unlock()
	d := b.sites()
	tgt := d[in.Site]
	tgt.rows = map[string]Row{r.Target: {ID: q.Account}}
	newDir := probeDirectory{in.Site: tgt}
	b.directory.Store(&newDir)
	input := probeInput{ReportRef: v.Ref, Confirm: true}
	b.handle("nativeReview", input)
	if b.cancel != nil {
		t.Fatal("plaintext consent bypass")
	}
	input.PlainHTTP = true
	b.handle("nativeReview", input)
	if b.cancel == nil {
		t.Fatal(b.message)
	}
	drainProbes(t, b)
	got := b.history[0]
	if got.Fault != h[0].Fault || got.NativeCheck.Passed != 2 || len(b.history) != 1 || got.Account != "" || got.Dimensions.Identity != nil || got.CostReports != 2 || g.infer != 2 || g.issued != 1 || g.writes != 2 || s.loadNative(v.Ref) != nil {
		t.Fatal("review changed score or sent inference", got.NativeCheck, b.message)
	}
}
func TestDeadlineProofInventory(t *testing.T) {
	for _, mode := range []string{"delayed", "duplicate", "conflict", "missing-cost", "no-header", "changed-list"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			rec := Fields{"request_id": "client:synthetic-receipt", "account_id": 2, "api_key_id": 77, "group_id": 9, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .01}
			root := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" || req.URL.Path != "/api/v1/admin/usage" || req.Header.Get("X-API-Key") != mockAdmin {
					t.Error("unexpected query")
				}
				list := req.URL.Query().Get("api_key_id") == "77"
				n := reads.Add(1)
				row := rec
				if mode == "delayed" && n == 1 {
					mockPage(out, nil)
					return
				}
				if mode == "duplicate" && !list {
					mockPage(out, []Fields{row, row})
					return
				}
				if mode == "conflict" && !list || mode == "changed-list" && n == 3 {
					row["account_id"] = 3
				}
				if mode == "missing-cost" {
					delete(row, "actual_cost")
				}
				mockPage(out, []Fields{row})
			}))
			defer root.Close()
			site := Site{ID: "mock", Root: root.URL, Platform: subPlatform}
			site.HTTPConsent = httpScope(site.Root, site.Platform)
			w := windowConn{Site: site, Admin: mockAdmin, Group: 9, Model: mockModel}
			p := recoveryPlan{Conn: w, Target: "mark", Key: &windowKey{ID: 77, Created: true}, Before: windowPool{"mark": {ID: 2}}}
			r := modelReport{SiteScope: siteScope(site), Model: mockModel, Target: "mark", Engine: "native", Binding: "window", Protocol: responsesProtocol, Requests: 1}
			ids := []string{"synthetic-receipt"}
			if mode == "no-header" {
				ids = nil
			}
			p.pinNative(&r, ids)
			e := r.proof.verifyNative(context.Background(), w, &r, func() bool { return true })
			if mode == "delayed" {
				if e != nil || reads.Load() != 4 || r.CostReports != 1 {
					t.Fatal(e, reads.Load())
				}
			} else if e == nil || r.Account != "" || r.CostReports != 0 || r.NativeCheck.Passed != 0 {
				t.Fatal(mode, e, r.NativeCheck)
			}
		})
	}
}
func TestDeadlineBudgetAndExpiry(t *testing.T) {
	l := limits(context.Background())
	if l.insideHead != 180*time.Second || l.insideTotal != 240*time.Second || l.outsideHead <= l.admission+l.insideHead+25*time.Second || l.outsideTotal <= l.admission+l.insideTotal {
		t.Fatal("no headroom")
	}
	g, b, w, in := deadlineWindow(t)
	in.sessionUntil = time.Now().Add(time.Minute)
	if e := b.windowBatch(context.Background(), g.store, w, in, noGuard); !errors.Is(e, errSessionTime) || g.issued != 0 || g.infer != 0 || g.writes != 0 {
		t.Fatal(e)
	}
	in.sessionUntil = time.Time{}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if e := b.windowBatch(ctx, g.store, w, in, noGuard); !errors.Is(e, errBudget) || g.issued != 0 {
		t.Fatal(e)
	}
	for _, n := range []nativeOptions{{Mode: "art"}, {Mode: "light", Rounds: 1}, {Mode: "deep", Rounds: 3, Full: true, Draw: true, Style: true}} {
		if nativeTime(n) > 8*time.Minute || reserve(n.budget()) >= nativeTime(n) {
			t.Fatal("budget")
		}
	}
}

func TestDeadlineBindingErasureAndScoring(t *testing.T) {
	for _, how := range []string{"manual", "expiry", "history"} {
		t.Run(how, func(t *testing.T) {
			b := openModelBook(t.TempDir())
			ref := identity("synthetic", how)
			until := time.Now().Add(time.Hour).Unix()
			q := &nativeBinding{auditBinding: auditBinding{Until: until}, Seal: "synthetic"}
			if e := b.archive().saveNative(ref, q); e != nil {
				t.Fatal(e)
			}
			b.history = []modelReport{{NativeCheck: &nativeVerification{Ref: ref, RetryUntil: until}}}
			if !b.persist() {
				t.Fatal("history")
			}
			switch how {
			case "manual":
				b.handle("nativeForget", probeInput{Confirm: true, ReportRef: ref})
			case "expiry":
				b.expireNative(until)
			case "history":
				b.handle("probeClear", probeInput{Confirm: true})
			}
			if _, e := os.Lstat(b.archive().nativePath(ref)); !os.IsNotExist(e) {
				t.Fatal("binding still present")
			}
		})
	}
	for _, bad := range []string{"usage", "samples", "account", "restoration"} {
		r := modelReport{Binding: "window", Target: "t", Account: "t", Requests: 3, Receipts: []string{"t", "t", "t"}, Metered: 3, Dimensions: &nativeDimensions{Full: true}, Bank: &bankDecision{Valid: 1, Planned: 1, Candidate: mockModel, ExpectedMatch: 1}, Answered: 3, Passed: 3, Tool: "通过", Stream: "通过"}
		switch bad {
		case "usage":
			r.Metered = 2
		case "samples":
			r.Bank.Valid = 0
		case "account":
			r.Receipts = r.Receipts[:2]
		case "restoration":
			r.RecoveryFault = "故障"
		}
		r.evaluate(nil, false)
		d := r.Dimensions
		if d.AccountVerified || d.Identity != nil || d.Reasoning != nil || d.Channel != nil || r.Bank.Candidate != "" {
			t.Fatal("score survived", bad)
		}
	}
}
func TestDeadlineStreamRejectsBeforeEOF(t *testing.T) {
	stream, writer := io.Pipe()
	defer stream.Close()
	defer writer.Close()
	done := make(chan error, 1)
	go func() { _, e := parseResponseReader(stream, true); done <- e }()
	fmt.Fprint(writer, "data: [DONE]\n\n")
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("terminal bypass")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader buffered until EOF")
	}
	for _, wire := range []string{mockStream() + mockStream(), mockStream() + "data: {}\n\n", strings.Replace(mockStream(), "\"delta\":\"TI\"", "\"delta\":\"ZZ\"", 1), strings.Replace(mockStream(), "response.completed", "response.failed", 1)} {
		if _, e := parseResponseReader(strings.NewReader(wire), true); e == nil {
			t.Fatal("invalid SSE accepted")
		}
	}
}
func TestDeadlineAdmissionDoesNotSend(t *testing.T) {
	g, b, w, in := deadlineWindow(t)
	l := shortLimits()
	l.admission = time.Nanosecond
	h, e := testRound(testLimits(l), b, w, in)
	if e == nil || len(h) != 1 || h[0].FirstIssue != errAdmission.Error() || h[0].Requests != 0 || h[0].NativeCheck.Attempted || g.infer != 0 || g.deleted != 1 || g.store.pending() {
		t.Fatal(e, h)
	}
}
