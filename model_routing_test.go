package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRoutingSelection(t *testing.T) {
	for mask := 0; mask < 64; mask++ {
		for rounds := 1; rounds <= 3; rounds++ {
			n := nativeOptions{Mode: "custom", Draw: mask&2 != 0, Style: mask&4 != 0, Reasoning: mask&8 != 0, Tool: mask&16 != 0, Stream: mask&32 != 0}
			n.DrawConsent = n.Draw
			if mask&1 != 0 {
				n.Rounds = rounds
			}
			for i, c := range []int{rounds * 3, 1, 3, 3, 1, 1} {
				if mask&(1<<i) != 0 {
					n.Budget += c
				}
			}
			p := probeInput{Native: n, styles: make([]styleReference, 34)}
			if p.nativeValid(true) != (mask != 0) || p.nativeValid(false) || n.budget() != n.Budget || n.report().Policy != "skip" {
				t.Fatal(mask, n)
			}
			for _, bad := range []string{"budget", "policy", "consent", "library", "rounds", "full"} {
				q := p
				switch bad {
				case "budget":
					q.Native.Budget++
				case "policy":
					q.Native.Policy = "retry"
				case "consent":
					q.Native.DrawConsent = !n.Draw
				case "library":
					if !n.Style {
						continue
					}
					q.styles = nil
				case "rounds":
					q.Native.Rounds = 4
					q.Native.Budget = q.Native.budget()
				case "full":
					q.Native.Full = true
					q.Native.Budget = q.Native.budget()
				}
				if q.nativeValid(true) {
					t.Fatal("accepted", bad, mask)
				}
			}
		}
	}
}
func routingSequence(t *testing.T) []string {
	path := os.Getenv("QUOTAPORT_TEST_MODELTRACE")
	if path == "" {
		t.Skip("local parity fixture")
	}
	var fixtures []struct {
		ID        string
		Sequences [][]int
	}
	raw, e := os.ReadFile(path)
	if e != nil || json.Unmarshal(raw, &fixtures) != nil || len(fixtures) != 23 || fixtures[12].ID != mockModel {
		t.Fatal("parity fixture")
	}
	var answers []string
	for _, q := range fixtures[12].Sequences {
		v, _ := json.Marshal(q)
		answers = append(answers, string(v))
	}
	return answers
}
func TestRoutingWireOrder(t *testing.T) {
	answers := routingSequence(t)
	kinds := []string{"bank", "bank", "bank", "art", "style", "style", "style", "ability", "ability", "ability", "tool", "stream"}
	refs := make([]styleReference, 34)
	for i := range refs {
		refs[i] = styleReference{fmt.Sprint("fixture-", i), [6]float64{.3, .2, .2, .2, .15, .1}}
	}
	for _, proto := range []string{"chat", "responses"} {
		for _, route := range []string{"direct", "cpa", "sub"} {
			t.Run(proto+"/"+route, func(t *testing.T) {
				n := nativeOptions{Mode: "custom", Rounds: 1, Style: true, Draw: true, DrawConsent: true, Reasoning: true, Tool: true, Stream: true, Policy: "skip", Budget: 12}
				reply := func(w http.ResponseWriter, body Fields, i int) {
					if i > 12 {
						t.Error("replay")
						w.WriteHeader(400)
						return
					}
					kind := kinds[i-1]
					prompt := body.str("input")
					cap := body["max_output_tokens"]
					if proto == "chat" {
						prompt = body["messages"].([]any)[0].(map[string]any)["content"].(string)
						cap = body["max_completion_tokens"]
					}
					if cap != float64(outputLimit(kind, true)) || body.flag("stream") != (kind == "art" || kind == "stream" || proto == "responses" && kind == "bank") || (body["tools"] != nil) != (kind == "tool") {
						t.Error("wire", i, kind)
					}
					text := simulatedAnswer(prompt)
					switch kind {
					case "bank":
						text = answers[i-1]
					case "art":
						text = goodSVG
					case "style":
						text = []string{"35%", "I cannot assume liability.", "## Guide\n1. Example"}[i-5]
					case "stream":
						text = "TIDE"
					}
					streamReply(w, proto, kind, text, body.flag("stream"))
				}
				var r modelReport
				if route == "direct" {
					var count atomic.Int32
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						var body Fields
						json.NewDecoder(q.Body).Decode(&body)
						reply(w, body, int(count.Add(1)))
					}))
					defer srv.Close()
					var e error
					r, e = runProbe(t.Context(), probeInput{Native: n, styles: refs, Protocol: proto, Endpoint: srv.URL, PlainHTTP: true, NoAuth: true, Confirm: true, Builtin: true, Model: mockModel}, func(int) {})
					r.evaluate(nil, false)
					if e != nil || count.Load() != 12 || r.Dimensions.AccountVerified {
						t.Fatal(e, count.Load())
					}
				} else {
					g, b, w, in := newMockWindow(t, route == "cpa")
					in.Protocol = proto
					in.Native = n
					in.styles = refs
					in.Window.Engine = "native"
					in.Window.Limit = 12
					g.nativeReply = reply
					if e := b.validateWindow(in, w); e != nil {
						t.Fatal(e)
					}
					h, e := testRound(t.Context(), b, w, in)
					if e != nil || len(h) != 1 || g.infer != 12 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] || !h[0].Dimensions.AccountVerified {
						t.Fatal(e, g.infer)
					}
					r = h[0]
					stored := openModelBook(filepath.Dir(filepath.Dir(b.path)))
					if stored.blocked || len(stored.history) != 1 || stored.history[0].Plan.Parts[1].Kind != "art" {
						t.Fatal("history")
					}
				}
				if len(r.Steps) != 12 || r.Fault != "" || r.FirstIssue != "" || r.Tool != "通过" || r.Stream != "通过" || r.Passed != 3 || !r.Art.Animated || len(r.Bank.Supplement.Top) != 5 {
					t.Fatal(r.Fault, r.FirstIssue, r.Requests)
				}
				for i, kind := range kinds {
					if r.Steps[i].Kind != kind || r.Steps[i].Requested != r.Steps[i].Format {
						t.Fatal("wrong order", i)
					}
				}
				t.Log("12 submissions, 3+1+3+3+1+1; no retry", r.Metered, r.Recovery)
			})
		}
	}
}
func TestRoutingSafetyMatrix(t *testing.T) {
	for _, mode := range []string{"safe", "stop", "mixed", "quota", "drift", "missing", "401", "429", "unknown", "tool", "truncated", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = "auto"
			in.Native = nativeOptions{Mode: "custom", Policy: "skip", Reasoning: true, Tool: true, Stream: true, Budget: 5}
			in.Window.Limit = 5
			if mode == "stop" {
				in.Native.Policy = "stop"
			}
			if mode == "tool" {
				in.Native.Reasoning = false
				in.Native.Budget = 2
				in.Window.Limit = 2
			}
			ctx, stop := context.WithCancelCause(t.Context())
			defer stop(nil)
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				if i == 1 {
					switch mode {
					case "mixed":
						g.usage[0]["account_id"] = 3
					case "quota":
						g.temp["quota_used"] = .5
					case "drift":
						g.fault = "fallback"
					case "401":
						out.WriteHeader(401)
						return
					case "429":
						out.WriteHeader(429)
						return
					case "cancel":
						stop(errUserStop)
						return
					case "missing":
						json.NewEncoder(out).Encode(Fields{"status": "completed", "output_text": "?"})
						return
					case "truncated":
						out.Header().Set("Content-Length", "9000")
					case "unknown":
						out.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(out, "data: {\"type\":\"private-opaque\"}\n\n"+mockStream())
						return
					}
					streamReply(out, "responses", "ability", "?", false)
					return
				}
				if mode == "safe" && i == 2 {
					if body["tools"] == nil {
						t.Error("did not skip unfinished reasoning")
					}
					streamReply(out, "responses", "tool", "", false)
					return
				}
				if !body.flag("stream") {
					t.Error("wrong independent step")
				}
				streamReply(out, "responses", "stream", "TIDE", true)
			}
			h, e := testRound(ctx, b, w, in)
			want := 1
			if mode == "safe" {
				want = 3
			}
			if mode == "tool" {
				want = 2
			}
			if len(h) != 1 || g.infer != want || g.temp != nil || g.deleted != 1 || g.off[1] || g.off[2] || g.store.pending() {
				t.Fatal(mode, e, g.infer, g.deleted)
			}
			r := h[0]
			if r.FirstIssue == "" || r.Dimensions.AccountVerified || (want > 1 && (e != nil || r.Stream != "通过" || r.NativeCheck.Passed != want)) || (want == 1 && (e == nil || r.Plan.Parts[5].State != "未执行")) {
				t.Fatal(mode, e, r.FirstIssue, r.Plan.Parts)
			}
			if mode == "cancel" && r.Steps[0].Subcode != "CANCELLED" {
				t.Fatal(r.Steps[0].Subcode)
			}
			t.Log(mode, "sends", g.infer, "matched", r.NativeCheck.Passed, "restored", r.Recovery)
		})
	}
}
func TestRoutingIsolate(t *testing.T) {
	frame := func(payload string) string { return "data: " + payload + "\n\n" }
	ext := frame(`{"type":"response.private-ID-secret","delta":{"private":1},"response_id":"private-id"}`)
	for _, tc := range []struct{ prefix, tail, code string }{{ext, mockStream(), "SSE_UNKNOWN_EVENT"}, {ext, "", "SSE_NO_TERMINAL"}, {ext, frame(`{"type":"error","message":"private"}`), "SSE_EVENT_ERROR"}, {ext, strings.Replace(mockStream(), `"delta":"TI"`, `"delta":"AB"`, 1), "SSE_TEXT_CONFLICT"}, {frame(`{"type":"ping","text":"private"}`), mockStream(), "SSE_UNKNOWN_EVENT"}, {frame(`{"type":"ping"}`) + "event: keepalive\n\n", mockStream(), ""}, {frame(`{"opaque":"private"}`), mockStream(), "SSE_UNKNOWN_EVENT"}} {
		var d responseStreamMeta
		a, e := parseResponseReaderMeta(strings.NewReader(tc.prefix+tc.tail), false, &d)
		if (e == nil) != (tc.code == "") || d.Subcode != tc.code || strings.Contains(fmt.Sprint(d, e), "private") {
			t.Fatal(tc.code, d, e)
		}
		if tc.code == "SSE_UNKNOWN_EVENT" && (!d.EOF || d.Events["terminal"] != 1 || len(d.Quarantine) != 1 || d.Quarantine[0].First != 1 || a.Status != "completed") {
			t.Fatal("lost observation", d)
		}
	}
	var d responseStreamMeta
	out := httptest.NewRecorder()
	streamReply(out, "chat", "stream", "TIDE", true)
	if _, _, e := chatStream([]byte("event: private\ndata: {}\n\n"+out.Body.String()), "stream", &d); e == nil || !d.EOF || d.Terminal != "stop" || d.Subcode != "SSE_UNKNOWN_EVENT" || strings.Contains(fmt.Sprint(d), "private") {
		t.Fatal(d)
	}
}
func TestRoutingObservedScenarios(t *testing.T) {
	for _, mode := range []string{"auto", "sse", "json"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = mode
			in.Strategy = "strict" // preserve the recorded strict request policy
			in.Window.Limit = 9
			in.Native = nativeOptions{Mode: "full", Rounds: 1, Full: true, Draw: true, DrawConsent: true, Policy: "skip", Budget: 9}
			in.sessionUntil = time.Now().Add(12 * time.Minute)
			base := t.Context()
			if mode == "json" {
				base = testLimits(shortLimits())
			}
			ctx, cancel := context.WithCancelCause(base)
			defer cancel(nil)
			answers := routingSequence(t)
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				switch mode {
				case "auto":
					if i <= 3 {
						if body.flag("stream") {
							t.Error("bank format")
						}
						g.usage[i-1]["actual_cost"] = .021024
						streamReply(out, "responses", "bank", answers[i-1], false)
						return
					}
					if i != 4 || !body.flag("stream") || body["max_output_tokens"] != float64(artOutputLimit) {
						t.Error("fourth must be art")
					}
					g.usage = g.usage[:3]
					cancel(errUserStop)
				case "sse":
					g.usage[0]["actual_cost"] = .019408
					out.Header().Set("Content-Type", "text/event-stream")
					for j := 0; j < 437; j++ {
						fmt.Fprint(out, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n")
					}
					fmt.Fprint(out, "data: {\"type\":\"private-extension-not-actual-name\"}\n\n")
					raw, _ := json.Marshal(mockResponse(strings.Repeat("x", 437), 10))
					fmt.Fprintf(out, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", raw)
				case "json":
					if body.flag("stream") {
						t.Error("JSON expected")
					}
					time.Sleep(175 * time.Millisecond)
				}
			}
			h, e := testRound(ctx, b, w, in)
			if e == nil || len(h) != 1 || g.off[1] || g.off[2] || g.deleted != 1 || g.temp != nil || g.store.pending() {
				t.Fatal(mode, e)
			}
			r := h[0]
			q := r.Steps[len(r.Steps)-1]
			v := r.NativeCheck
			if r.Dimensions.AccountVerified || r.Account != "" || r.Recovery != "已撤权并恢复" || r.Requests != g.infer || r.CostReports != v.Passed {
				t.Fatal(mode, "unsafe promotion")
			}
			switch mode {
			case "auto":
				if r.Requests != 4 || v.Passed != 3 || math.Abs(r.Cost-.063072) > 1e-9 || r.Dimensions.Identity == nil || !r.Dimensions.FingerprintOnly || q.Subcode != "CANCELLED" || q.Kind != "art" || r.Plan.Parts[3].State != "未执行" {
					t.Fatal(r.Requests, r.Fault, r.Cost, v.Passed, q.Subcode)
				}
				for i, n := range []int{218, 233, 247} {
					if !strings.Contains(r.Steps[i].Sample, fmt.Sprint(n)) {
						t.Fatal("sample", i)
					}
				}
			case "sse":
				if r.Requests != 1 || v.Passed != 1 || r.Cost != .019408 || q.Subcode != "SSE_UNKNOWN_EVENT" || q.Events["output_text"] != 437 || q.Events["other"] != 1 || !q.EOF || q.Terminal != "response.completed" || q.Quarantine[0].First != 438 {
					t.Fatal(q, v)
				}
			case "json":
				if r.Requests != 1 || v.Passed != 0 || q.Subcode != "TIMEOUT" || q.HeaderMS != nil || q.BodyMS != nil || q.Timing == nil || len(q.Timing.Legs) != 3 {
					t.Fatal(q, v)
				}
				z := q.Timing.Legs[2]
				if z.Category != "go_header_timeout" || z.RawClass != "network_timeout" || z.Phase != "等待响应头" || z.EffectiveMS != 90 || q.Timing.KeyMS == nil || q.Timing.TargetMS == nil || q.Timing.BatchMS == nil || q.Timing.SessionMS == nil {
					t.Fatal(z, q.Timing)
				}
			}
			raw, _ := os.ReadFile(b.path)
			for _, secret := range []string{"private-extension-not-actual-name", mockJWT, mockAdmin, "tx-1", "sk-qp-", answers[0][:55]} {
				if strings.Contains(b.script()+string(raw), secret) {
					t.Fatal("leak")
				}
			}
			billing := "unknown"
			if v.Passed > 0 {
				billing = fmt.Sprintf("known subtotal %.6f", r.Cost)
			}
			t.Logf("%s: %s %s HTTP %d %d sends, %d matched, %s, %s", mode, q.Subcode, q.Phase, q.HTTP, g.infer, v.Passed, billing, r.Recovery)
		})
	}
}
func TestRoutingDeadlineSources(t *testing.T) {
	now := time.Now()
	target := now.Add(80 * time.Second)
	ctx, cancel := context.WithDeadline(t.Context(), target)
	defer cancel()
	tr := &wireTrace{start: now}
	tr.initLimits(ctx, probeInput{budgeted: true, clocks: probeClocks{Target: target}}, 3)
	i := tr.leg("站点上游", 180*time.Second, 240*time.Second)
	tr.phase(i, "等待响应头", now.Add(240*time.Second), 180*time.Second)
	v := tr.timing.Legs[i]
	if v.EffectiveMS > 60000 || v.EffectiveMS < 59000 || v.Source != "目标扣除预留" || tr.timing.ReserveMS != 20000 {
		t.Fatal(v)
	}
	if !slices.Equal(nativeOrder[:], []string{"bank", "art", "style", "ability", "tool", "stream"}) {
		t.Fatal(nativeOrder)
	}
}
