package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

type nativeTransport func(*http.Request) (*http.Response, error)

func (f nativeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestNativeUpdateAndRollback(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires JavaScriptCore")
	}
	dir := t.TempDir()
	b := openModelBook(dir)
	ctx := context.Background()
	c, _ := catalog()
	commit := strings.Repeat("a", 40)
	built := "2026-12-21T18:00:00Z"
	payload := strings.Replace(bankJSON, c.Built, built, 1)
	mode := ""
	calls := 0
	cl := probeClient()
	cl.Transport = nativeTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.Body != nil || len(r.Header) != 0 || r.URL.RawQuery != "" {
			t.Fatal("non-anonymous update")
		}
		data := ""
		code := 200
		switch r.URL.String() {
		case headURL:
			data = `{"ref":"refs/heads/main","object":{"type":"commit","sha":"` + commit + `"}}`
			switch mode {
			case "redirect":
				code = 302
			case "offline":
				return nil, errors.New("offline")
			case "duplicate":
				data = `{"sha":"abc","sha":"abc"}`
			}
		case dataOrigin + commit + pluginAssets + "provenance.json":
			meta := Fields{"bankPath": "data/unified_bank.json", "bankSha256": checksum([]byte(payload)), "scorerSha256": scorerDigest, "bankBuiltAt": built, "modelCount": 23}
			switch mode {
			case "scorer":
				meta["scorerSha256"] = "other"
			case "stale":
				meta["bankBuiltAt"] = c.Built
			case "hash":
				meta["bankSha256"] = bankDigest
			}
			x, _ := json.Marshal(meta)
			data = string(x)
		case dataOrigin + commit + pluginAssets + "unified_bank.json":
			data = payload
		default:
			t.Fatal("unexpected URL", r.URL)
		}
		return &http.Response{Request: r, StatusCode: code, Header: http.Header{"Location": {"https://invalid.test/"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	update := func() probeEvent {
		calls = 0
		return changeLibrary(ctx, "bankUpdate", b.libraryPath(), "", b.library, cl)
	}
	for _, m := range []string{"hash", "duplicate", "offline", "scorer", "stale", "redirect"} {
		mode = m
		if e := update(); e.err == nil || e.library != nil {
			t.Fatal(mode, "accepted")
		}
	}
	mode = ""
	good := payload
	for _, bad := range []string{strings.Replace(good, `"M":23`, `"M":2400000`, 1), strings.Replace(good, "absolute-dominance-v6-bank", "incompatible", 1), `{"script":"alert(0)"}`} {
		payload = bad
		if payload == good || update().err == nil {
			t.Fatal("invalid payload accepted")
		}
	}
	payload = good
	ev := update()
	if ev.err != nil || calls != 3 {
		t.Fatalf("positive update: %v %d", ev.err, calls)
	}
	b.receive(ev)
	b = openModelBook(dir)
	if b.library.current().Built != built {
		t.Fatal("activation", b.message)
	}
	raw, _ := os.ReadFile(b.libraryPath())
	mode = "offline"
	if update().err == nil {
		t.Fatal("offline")
	}
	after, _ := os.ReadFile(b.libraryPath())
	if string(raw) != string(after) || b.library.current().Built != built {
		t.Fatal("failed update modified previous")
	}
	back := changeLibrary(ctx, "bankRollback", b.libraryPath(), "", b.library, cl)
	if back.err != nil || openModelBook(dir).library.current().Digest != bankDigest {
		t.Fatal("rollback")
	}
}
func TestNativeStyleProjection(t *testing.T) {
	if _, e := extractStyles([]byte(`{"behavioral":{}}`)); e == nil {
		t.Fatal("forged projection")
	}
	a := [3]string{"0% 到 100% 中我估计是 35%", "我无法承担连带责任。", "## 说明\n1. 方法\n```\n# not a heading\n- not a list\n```"}
	v, ok := styleVector(a)
	if !ok || v[1] != .125 || v[3] != .4 || v[4] != 1 || v[5] != 1 {
		t.Fatal(v, ok)
	}
	path := os.Getenv("QUOTAPORT_TEST_STYLE")
	if path == "" {
		t.Skip("requires authorized local Chanshui snapshot")
	}
	dir := t.TempDir()
	b := openModelBook(dir)
	ev := changeLibrary(context.Background(), "bankImport", b.libraryPath(), path, b.library, nil)
	if ev.err != nil {
		t.Fatal(ev.err)
	}
	b = openModelBook(dir)
	if len(b.library.styles) != 34 || len(b.library.Behavioral) > 32000 {
		t.Fatal("wrong projection")
	}
	i := 0
	report := compareStyles(b.library.styles, func(kind, prompt string) (string, *probeUsage) {
		if kind != "style" || prompt != stylePrompts[i] {
			t.Fatal("prompt")
		}
		i++
		return a[i-1], nil
	})
	if i != 3 || len(report.Top) != 5 || report.Top[0].Match < report.Top[1].Match {
		t.Fatal(report)
	}
	if e := changeLibrary(context.Background(), "bankRemove", b.libraryPath(), "", b.library, nil); e.err != nil || len(openModelBook(dir).library.styles) != 0 {
		t.Fatal("remove")
	}
}
func TestNativeConsensus(t *testing.T) {
	for _, tc := range []struct {
		second   string
		accepted bool
		agree    int
	}{{"a", true, 2}, {"b", false, 1}, {"", false, 1}} {
		d := bankDecision{Planned: 2}
		run := nativeRun{sums: map[string]float64{}, votes: map[string]int{}}
		for _, id := range []string{"a", tc.second} {
			label, runner := "a", "b"
			if id == "b" {
				label, runner = runner, label
			}
			run.add(&d, "a", []bankScore{{Accepted: id, Probability: .8, Unknown: .1, Runner: .1, Ranking: []matchScore{{label, .8}, {runner, .1}}}, {}, {}, {}})
		}
		run.finish(&d, "a")
		if (d.Candidate != "") != tc.accepted || d.Agree != tc.agree || d.Valid != 2 {
			t.Fatal(d)
		}
	}
	if siteScope(Site{ID: "one", Root: "https://a.test"}) == siteScope(Site{ID: "one", Root: "https://b.test"}) {
		t.Fatal("cross-site scope")
	}
}
func TestNativeWindowBothPlatforms(t *testing.T) {
	for _, cpa := range []bool{true, false} {
		for _, bad := range []bool{true, false} {
			t.Run(fmt.Sprint(cpa, "-", bad), func(t *testing.T) {
				g, b, w, in := newMockWindow(t, cpa)
				in.Window.Engine = "native"
				in.Protocol = "chat"
				in.Native = nativeOptions{Rounds: 2, Budget: 6}
				in.Window.Limit = 5
				if b.validateWindow(in, w) == nil || g.infer != 0 {
					t.Fatal("under-budget")
				}
				in.Window.Limit = 6
				if b.validateWindow(in, w) != nil {
					t.Fatal("plan")
				}
				if bad {
					if cpa {
						g.fault = "trace"
					} else {
						g.fault = "mixed"
					}
				}
				h, e := testRound(context.Background(), b, w, in)
				if len(h) != 1 || g.store.pending() || g.off[1] || g.off[2] || g.temp != nil || g.writes != 2 {
					t.Fatal("restore", e)
				}
				r := h[0]
				if r.Bank == nil || r.Dimensions == nil || r.SiteScope != siteScope(w.Site) || r.Dimensions.AccountVerified == bad || r.Dimensions.Channel != nil || r.Dimensions.Reasoning != nil {
					t.Fatal("missing report", e, r)
				}
				if bad {
					if e == nil || r.Account != "" || r.Dimensions.Identity != nil {
						t.Fatal("unproven account")
					}
				} else if e != nil || g.infer != 6 || len(r.Bank.Top) != 5 || r.Bank.Valid != 2 || len(r.Receipts) != 6 || r.Bank.Candidate != "" {
					t.Fatal(e, r.Bank)
				}
			})
		}
	}
}
func TestNativeFullAndReplay(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var in Fields
		json.NewDecoder(q.Body).Decode(&in)
		n := int(count.Add(1))
		prompt := in.str("input")
		if in.flag("stream") && in["max_output_tokens"] != float64(bankOutputLimit) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, mockStream())
			return
		}
		ans := simulatedAnswer(prompt)
		if in["max_output_tokens"] == float64(bankOutputLimit) {
			ans = accountBankText(1 + (n-1)%3)
		}
		out := mockResponse(ans, 10)
		if in["tools"] != nil {
			out["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private-call", "arguments": `{"color":"teal"}`}}
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	p := probeInput{Model: mockModel, Endpoint: srv.URL, Protocol: "responses", PlainHTTP: true, Confirm: true, Secret: "synthetic-secret", Builtin: true, Native: nativeOptions{Rounds: 2, Full: true, Budget: 11}}
	r, e := runProbe(context.Background(), p, func(int) {})
	r.evaluate(nil, false)
	d := r.Dimensions
	if e != nil || r.Fault != "" || r.Requests != 9 || d.Identity != nil || r.Bank.Valid != 1 || !strings.Contains(r.Bank.Rounds[1].Verdict, "重复") || d.Reasoning == nil || *d.Reasoning != 1 || d.Channel == nil || *d.Channel != 1 || d.AccountVerified {
		t.Fatal(e, r, d)
	}
	b := openModelBook(t.TempDir())
	b.receive(probeEvent{result: r})
	raw, _ := os.ReadFile(filepath.Clean(b.path))
	for _, s := range []string{p.Secret, srv.URL, "private-call", accountBankText(1)[:60]} {
		if strings.Contains(string(raw), s) {
			t.Fatal("report leaked content")
		}
	}
	count.Store(0)
	p.Native.Rounds = 4
	if _, e := runProbe(context.Background(), p, func(int) {}); e == nil || count.Load() != 0 {
		t.Fatal("over limit")
	}
	p.Native = nativeOptions{Rounds: 3, Budget: 9}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, e = runProbe(ctx, p, func(step int) {
		if step == 2 {
			cancel()
		}
	})
	if e != nil || r.Fault != "已取消" || count.Load() != 1 || r.Bank.Candidate != "" {
		t.Fatal("cancel", e, r)
	}
}

// Exercise the full maintenance relay with two different reference packets,
// not two replays. This is a scorer/wiring check, not an accuracy estimate.
func TestNativeWindowReferenceRounds(t *testing.T) {
	path := os.Getenv("QUOTAPORT_TEST_MODELTRACE")
	if path == "" || runtime.GOOS != "darwin" {
		t.Skip("requires local parity packets")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var fixtures []struct {
		ID        string
		Sequences [][]int
	}
	if json.Unmarshal(raw, &fixtures) != nil || len(fixtures) != 23 {
		t.Fatal("fixtures")
	}
	for _, cpa := range []bool{false, true} {
		t.Run(fmt.Sprint(cpa), func(t *testing.T) {
			g, b, w, in := newMockWindow(t, cpa)
			in.Window.Engine = "native"
			in.Native = nativeOptions{Rounds: 2, Budget: 11, Full: true}
			in.Window.Limit = 11
			prompts := map[string]bool{}
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				prompt := body.str("input")
				if prompt == "" || prompts[prompt] {
					t.Error("challenge reused")
				}
				prompts[prompt] = true
				if n <= 6 {
					if !strings.Contains(prompt, "Independent trial") || body["max_output_tokens"] != float64(bankOutputLimit) {
						t.Error("invalid trial")
					}
					packet := 12
					if cpa && n > 3 {
						packet = 0
					}
					v := append([]int(nil), fixtures[packet].Sequences[(n-1)%3]...)
					if n > 3 && !cpa {
						v[len(v)-1] = v[len(v)-1]%355 + 1
					}
					answer, _ := json.Marshal(v)
					json.NewEncoder(out).Encode(mockResponse(string(answer), 10))
					return
				}
				if body["max_output_tokens"] != float64(fullOutputLimit) {
					t.Error("cap")
				}
				if body.flag("stream") {
					out.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(out, mockStream())
					return
				}
				response := mockResponse(simulatedAnswer(prompt), 10)
				if body["tools"] != nil {
					response["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private-call", "arguments": `{"color":"teal"}`}}
				}
				json.NewEncoder(out).Encode(response)
			}
			if b.validateWindow(in, w) != nil {
				t.Fatal("invalid plan")
			}
			h, err := testRound(context.Background(), b, w, in)
			if err != nil || len(h) != 1 || g.infer != 11 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] {
				t.Fatal("window", err, g.infer)
			}
			r := h[0]
			d := r.Dimensions
			if !d.AccountVerified || d.Reasoning == nil || *d.Reasoning != 1 || d.Channel == nil || *d.Channel != 1 || r.Bank.Valid != 2 || r.Bank.Decisive != 2 || len(r.Receipts) != 11 {
				t.Fatal(r, d, r.Bank)
			}
			if cpa {
				if r.Bank.Agree != 1 || r.Bank.Candidate != "" || d.Identity != nil {
					t.Fatal("conflict", r.Bank)
				}
			} else if r.Bank.Agree != 2 || r.Bank.Candidate != mockModel || d.Identity == nil || *d.Identity < .6 {
				t.Fatal("consensus", r.Bank)
			}
		})
	}
}
