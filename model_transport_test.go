package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestTransportWire(t *testing.T) {
	c, _ := catalog()
	for _, strategy := range []string{"", "auto", "strict", "chanshui"} {
		for _, proto := range []string{"responses", "chat"} {
			for _, mode := range []string{"auto", "json", "sse"} {
				t.Run(first(strategy, "omitted")+"/"+proto+"/"+mode, func(t *testing.T) {
					wantStream := mode == "sse" || mode == "auto" && (strategy == "chanshui" || strategy != "strict" && proto == "responses")
					var calls atomic.Int32
					srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
						var body Fields
						if calls.Add(1) != 1 || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["store"] != false || body["stream"] != wantStream || r.Header.Get("Accept") != acceptFormat(wantStream) || body["model"] != mockModel {
							t.Error("unexpected wire or replay")
							out.WriteHeader(400)
							return
						}
						shape, capField := "input", "max_output_tokens"
						if proto == "chat" {
							shape = "messages"
							capField = "max_completion_tokens"
							if strategy == "chanshui" {
								capField = "max_tokens"
							}
						}
						prompt := body.str(shape)
						if strategy == "chanshui" || proto == "chat" {
							a, ok := body[shape].([]any)
							if !ok || len(a) != 1 {
								t.Error("missing message")
								return
							}
							u := a[0].(map[string]any)
							if u["role"] != "user" || len(u) != 2 {
								t.Error("user message")
							}
							prompt, _ = u["content"].(string)
						}
						if prompt != c.Questions[0].Prompt || body[capField] != float64(bankOutputLimit) || len(body) != 5+btoiV9(proto == "chat" && wantStream) {
							t.Error("prompt/cap or unexpected option")
						}
						streamReply(out, proto, "bank", "[]", !wantStream) // The same exchange, never a fallback POST.
					}))
					defer srv.Close()
					p := probeInput{Model: mockModel, Strategy: strategy, Format: mode, Protocol: proto, Endpoint: srv.URL, Confirm: true, PlainHTTP: true, NoAuth: true, Builtin: true, Native: nativeOptions{Mode: "light", Rounds: 1, Budget: 3, Policy: "skip"}}
					r, err := runProbe(t.Context(), p, func(int) {})
					if err != nil || calls.Load() != 1 || r.Requests != 1 || r.Bank.Samples != 0 || r.Build != nativeBuild || r.Classifier != nativeClassifier || r.Strategy != first(strategy, "auto") || r.step().Requested == r.step().Format || r.step().Requested != p.requestFormat("bank") || p.requestFormat("stream") != "SSE" || r.step().Subcode != "SAMPLE_INVALID" {
						t.Fatal("matrix", err, r.FirstIssue, r.Requests)
					}
					transportHop(t, r.step().Timing.Legs[0])
				})
			}
		}
	}
	if (probeInput{Strategy: "retry"}).nativeValid(true) || (probeInput{Strategy: "strict"}).nativeValid(false) || (probeInput{Codex: true, Strategy: "chanshui"}).nativeValid(true) {
		t.Fatal("bypassed policy")
	}
}
func btoiV9(v bool) int {
	if v {
		return 1
	}
	return 0
}
func transportHop(t *testing.T, v legEvidence) {
	t.Helper()
	h := v.Hop
	if h == nil || h.Reused == nil || *h.Reused || h.Protocol != "HTTP/1.1" || h.WroteMS == nil || h.NetworkMS == nil || h.HeadersMS == nil || h.BodyMS == nil || h.LastMS == nil || h.TerminalMS == nil || h.EOFMS == nil || h.FaultMS != nil || *h.LastMS < *h.BodyMS || *h.EOFMS < *h.LastMS || *h.NetworkMS > *h.HeadersMS {
		t.Fatalf("hop %s: %+v", v.Layer, h)
	}
}
func TestTransportRelay(t *testing.T) {
	answers := routingSequence(t)
	for _, strategy := range []string{"auto", "strict", "chanshui"} {
		t.Run(strategy, func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = "auto"
			in.Strategy = strategy
			in.Native.Policy = "skip"
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				_, array := body["input"].([]any)
				if n > 3 || body["stream"] != (strategy != "strict") || array != (strategy == "chanshui") || body["store"] != false || body["max_output_tokens"] != float64(bankOutputLimit) {
					t.Error("relay wire")
					out.WriteHeader(400)
					return
				}
				streamReply(out, "responses", "bank", answers[n-1], body.flag("stream"))
			}
			h, e := testRound(t.Context(), b, w, in)
			if e != nil || len(h) != 1 || g.infer != 3 || g.deleted != 1 || g.temp != nil || g.off[1] || g.off[2] || g.store.pending() {
				t.Fatal(e, g.infer)
			}
			r := h[0]
			if r.NativeCheck.Passed != 3 || !r.Dimensions.AccountVerified || r.Bank.Samples != 3 || r.Bank.Valid != 1 || r.Strategy != strategy || r.Bank.Candidate != mockModel {
				t.Fatal(r.Fault, r.FirstIssue, r.Bank.Verdict)
			}
			for _, s := range r.Steps {
				if len(s.Timing.Legs) != 3 || s.Format != s.Requested || !s.EOF {
					t.Fatal("missing hop")
				}
				transportHop(t, s.Timing.Legs[0])
				transportHop(t, s.Timing.Legs[2])
			}
			raw, _ := os.ReadFile(b.path)
			for _, secret := range []string{mockJWT, mockAdmin, "tx-1", g.root.URL, answers[0][:64], "private-response-id"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("wire evidence leaked")
				}
			}
		})
	}
}
func TestTransportPartialAfterFailure(t *testing.T) {
	answers := routingSequence(t)
	for _, n := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = "auto"
			in.Native.Policy = "skip"
			in.Native.Mode = "full"
			in.Native.Full = true
			in.Native.Budget = 8
			in.Window.Limit = 8
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				if i <= n {
					streamReply(out, "responses", "bank", answers[i-1], true)
					return
				}
				out.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(out, `data: {"type":"response.output_text.delta","delta":"partial"}`+"\n\n")
			}
			h, e := testRound(t.Context(), b, w, in)
			if e == nil || len(h) != 1 || g.infer != n+1 || g.deleted != 1 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] {
				t.Fatal(e, g.infer)
			}
			r := h[0]
			d := r.Bank
			if d.Valid != 0 || d.Candidate != "" || d.Samples != n || r.Dimensions.Identity != nil || r.Dimensions.AccountVerified || r.step().Subcode != "SSE_NO_TERMINAL" || r.NativeCheck.Passed != n+1 || r.Plan.Parts[3].State != "未执行" {
				t.Fatal("partial promotion or lost proof")
			}
			if n == 0 && d.Partial != nil || n > 0 && (d.Partial == nil || d.Partial.Samples != n || len(d.Partial.Top) != 5) || n == 1 && d.Partial.Reference != "" || n == 2 && (d.Partial.Reference != mockModel || math.Abs(d.Partial.Top[0].Match-.9990240702541564) > 1e-10) {
				t.Fatal("partial classifier diverged from local strict v6 oracle")
			}
		})
	}
	c, _ := catalog()
	var samples [][]int
	for i := range 2 {
		samples = append(samples, bankSample(accountBankText(i+1), c.Questions[i].Count))
	}
	s, e := partialRanking(c, samples)
	if e != nil || s.Accepted != "" {
		t.Fatal("unsupported pair assigned a label")
	}
}
func TestTransportFrames(t *testing.T) {
	frame := func(v string) string { return "data: " + v + "\n\n" }
	head := ": heartbeat\n\n" +
		frame(`{"type":"response.created","response":{"id":"opaque","status":"queued"}}`) +
		frame(`{"type":"response.queued","response":{"status":"queued"}}`) +
		frame(`{"type":"response.in_progress","response":{"status":"in_progress"}}`) +
		frame(`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"private-r"}}`) +
		frame(`{"type":"response.content_part.added","output_index":0,"item_id":"private-r","content_index":0,"part":{"type":"reasoning_text","text":""}}`) +
		frame(`{"type":"response.reasoning_text.delta","output_index":0,"item_id":"private-r","content_index":0,"delta":"private"}`) +
		frame(`{"type":"response.content_part.done","output_index":0,"item_id":"private-r","content_index":0,"part":{"type":"reasoning_text","text":"private"}}`) +
		frame(`{"type":"response.output_item.done","item":{"type":"reasoning","id":"private-r"}}`) +
		frame(`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"private-m","role":"assistant"}}`) +
		frame(`{"type":"response.content_part.added","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`)
	if _, e := parseResponseStream([]byte(strings.Replace(head, `"delta":"private"`, `"delta":"different"`, 1)+mockStream()), true); e == nil {
		t.Fatal("conflicting reasoning")
	}
	delta := strings.Repeat(frame(`{"type":"response.output_text.delta","output_index":1,"item_id":"private-m","delta":"7"}`), 437)
	text := strings.Repeat("7", 437)
	tail := frame(`{"type":"response.output_text.done","output_index":1,"content_index":0,"text":"`+text+`"}`) +
		frame(`{"type":"response.content_part.done","output_index":1,"content_index":0,"part":{"type":"output_text","text":"`+text+`"}}`) +
		frame(`{"type":"response.completed","response":{"status":"completed","id":"opaque","output_text":"`+text+`","usage":{"input_tokens":1,"output_tokens":437,"total_tokens":438}}}`)
	for _, tc := range []struct {
		label, extra, tail string
		ok                 bool
	}{
		{"inert", frame(`{"type":"heartbeat","timestamp":12}`), tail, true},
		{"other", frame(`{"type":"response.private-extension","delta":"private"}`), tail, false},
		{"spoof", frame(`{"type":"heartbeat","usage":{}}`), tail, false},
		{"error", frame(`{"type":"error","error":{"message":"private"}}`), tail, false},
		{"conflict", "", strings.Replace(tail, text, "8", 1), false},
		{"missing", "", "data: [DONE]\n\n", false},
		{"duplicate", "", tail + tail, false},
		{"status", "", strings.Replace(tail, `"status":"completed"`, `"status":"incomplete"`, 1), false},
		{"truncated", "", tail[:len(tail)-6], false},
		{"auxiliary-output", frame(`{"type":"response.reasoning_text.delta","delta":"x","output_text":"opaque"}`), tail, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var meta responseStreamMeta
			m, u, e := decodeResponseMeta([]byte(head+delta+tc.extra+tc.tail), "bank", "text/event-stream", &modelReport{}, &meta)
			if (e == nil) != tc.ok || tc.ok && (!meta.EOF || m.Content != text || !u.within(bankOutputLimit) || meta.Events["output_text"] != 438) || tc.label == "other" && (!meta.EOF || meta.Events["other"] != 1 || meta.Subcode != "SSE_UNKNOWN_EVENT" || len(meta.Quarantine) != 1) {
				t.Fatal(e, meta.Subcode, meta.Events)
			}
			raw, _ := json.Marshal(meta)
			if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "opaque") {
				t.Fatal("leaked")
			}
		})
	}
}

type transportLateConn struct {
	net.Conn
	ready <-chan struct{}
}

func (c transportLateConn) Read([]byte) (int, error) {
	<-c.ready
	time.Sleep(150 * time.Millisecond)
	return 0, &net.OpError{Net: "tcp", Op: "read", Err: os.NewSyscallError("read", syscall.ETIMEDOUT)}
}
func TestTransportEarlyNetworkTimeout(t *testing.T) {
	var count atomic.Int32
	ready := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if count.Add(1) == 1 {
			close(ready)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	l := shortLimits()
	l.insideHead = 180 * time.Millisecond
	ctx := testLimits(l)
	client := inferenceClient(ctx, false)
	defer client.CloseIdleConnections()
	tr := client.Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(c context.Context, n, a string) (net.Conn, error) {
		conn, e := dial(c, n, a)
		if e != nil {
			return nil, e
		}
		return transportLateConn{conn, ready}, nil
	}
	trace := &wireTrace{start: time.Now()}
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL, strings.NewReader("synthetic"))
	_, e := timedSend(ctx, client, req, trace, false)
	var s probeStep
	trace.end(&s, e)
	v := s.Timing.Legs[0]
	h := v.Hop
	if e == nil || count.Load() != 1 || v.Category != "os_timeout" || v.RawClass != "network_timeout" || h.ErrorOp != "read" || h.WroteMS == nil || h.NetworkMS != nil || h.HeadersMS != nil || h.FaultMS == nil || h.HeaderLeftMS == nil || *h.HeaderLeftMS <= 0 || h.TotalLeftMS == nil || *h.TotalLeftMS <= *h.HeaderLeftMS || s.HTTP != 0 {
		t.Fatalf("%v %+v %+v", e, v, h)
	}
	t.Logf("scaled 150/180: %s (%s), elapsed after write %dms, effective header left %dms, total left %dms, sends %d", v.Category, v.RawClass, *h.FaultMS-*h.WroteMS, *h.HeaderLeftMS, *h.TotalLeftMS, count.Load())
}
func TestTransportCauseAndLegacy(t *testing.T) {
	for _, mode := range []string{"user_cancel", "linked_abort", "request_deadline", "network_timeout"} {
		tr := &wireTrace{start: time.Now()}
		i := tr.leg("站点上游", time.Second, 2*time.Second)
		tr.phase(i, "等待响应头", time.Now().Add(2*time.Second), time.Second)
		ctx, cancel := context.WithCancelCause(t.Context())
		child, stop := context.WithCancelCause(ctx)
		deadline := errors.New("deadline")
		var raw error = context.Canceled
		switch mode {
		case "user_cancel":
			cancel(errUserStop)
		case "linked_abort":
			tr.fail(errRelay)
			cancel(context.Canceled)
		case "request_deadline":
			stop(deadline)
		case "network_timeout":
			raw = os.ErrDeadlineExceeded
		}
		tr.transportFault(i, raw, child, ctx, deadline)
		tr.category(i, "later")
		if tr.timing.Legs[i].Category != mode {
			t.Fatal(mode, tr.timing.Legs[i].Category)
		}
		cancel(nil)
		stop(nil)
	}
	dir := t.TempDir()
	book := openModelBook(dir)
	var prior modelReport
	if json.Unmarshal([]byte(`{"FormatMode":"auto","Model":"legacy","Dimensions":{"Engine":"QuotaPort native 7 · strict v6"},"Bank":{"Version":"legacy-bank","Planned":1,"Samples":1},"Steps":[{"Requested":"JSON","Format":"JSON","Kind":"bank"}]}`), &prior) != nil {
		t.Fatal("prior")
	}
	book.history = []modelReport{prior}
	if !book.persist() {
		t.Fatal("persist")
	}
	b := openModelBook(dir)
	if b.blocked || len(b.history) != 1 || b.history[0].Build != "" || b.history[0].Strategy != "" || b.history[0].Classifier != "" || b.history[0].Dimensions.Engine != priorNativeEngine || b.history[0].Steps[0].Requested != "JSON" || b.history[0].Bank.Version != "legacy-bank" {
		t.Fatal("old report relabeled")
	}
	raw, _ := os.ReadFile(filepath.Clean(b.path))
	if strings.Contains(string(raw), nativeBuild) {
		t.Fatal("backfilled build")
	}
}
