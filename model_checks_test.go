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
	"strings"
	"sync/atomic"
	"testing"
)

const goodSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500"><g><circle cx="200" cy="250" r="75" stroke="#112233" fill="none"/><animateTransform attributeName="transform" type="rotate" from="0 200 250" to="360 200 250" dur="2s" repeatCount="indefinite"/></g></svg>`

func privateTestDir(t *testing.T) string {
	t.Helper()
	d, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func TestChecksLoginVault(t *testing.T) {
	root := privateTestDir(t)
	v := newLoginVault(root)
	l := siteLogin{"synthetic@example.invalid", "synthetic-passphrase"}
	s := Site{ID: "site", Root: "https://example.invalid/prefix", Platform: subPlatform}
	a := loginScope(s)
	s.Root += "2"
	b := loginScope(s)
	if name, e := v.account(a); name != "" || e != nil {
		t.Fatal(name, e)
	}
	if e := v.save(a, l); e != nil {
		t.Fatal(e)
	}
	file := v.path(a)
	key := filepath.Join(v.dir, "local.key")
	raw, _ := os.ReadFile(file)
	k, _ := os.ReadFile(key)
	if len(k) != 32 || len(raw) < 29 || bytes.Contains(raw, []byte(l.email)) || bytes.Contains(raw, []byte(l.password)) {
		t.Fatal("not encrypted")
	}
	for p, perm := range map[string]os.FileMode{v.dir: 0700, key: 0600, file: 0600} {
		st, e := os.Stat(p)
		if e != nil || st.Mode().Perm() != perm {
			t.Fatal(p, e)
		}
	}
	if e := v.save(a, l); e != nil {
		t.Fatal(e)
	}
	newRaw, _ := os.ReadFile(file)
	if bytes.Equal(raw[:13], newRaw[:13]) {
		t.Fatal("nonce repeated")
	}
	if e := os.WriteFile(v.path(b), newRaw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := v.load(b); e == nil || v.save(b, l) == nil {
		t.Fatal("aad mismatch")
	}
	if val, e := newLoginVault(root).load(a); e != nil || val != l {
		t.Fatal("restart", e)
	}
	l.password += "2"
	if v.save(a, l) != nil {
		t.Fatal("update")
	}
	if e := v.remove(a); e != nil {
		t.Fatal(e)
	}
	if _, e := v.load(a); e == nil {
		t.Fatal("erase")
	}
	if os.Symlink(v.path(b), file) != nil || v.save(a, l) == nil || v.remove(a) == nil {
		t.Fatal("symlink")
	}
	if e := os.Remove(file); e != nil {
		t.Fatal(e)
	}
	if os.Link(v.path(b), file) != nil || v.save(a, l) == nil || v.remove(a) == nil {
		t.Fatal("hardlink")
	}
	if os.Remove(file) != nil {
		t.Fatal("cleanup")
	}
	if os.Remove(key) != nil || v.save(a, l) == nil {
		t.Fatal("missing key replaced")
	}
	after, _ := os.ReadFile(v.path(b))
	if !bytes.Equal(newRaw, after) {
		t.Fatal("corrupt record overwritten")
	}
}
func TestChecksArtIsolation(t *testing.T) {
	raw, ok, e := sanitizeArt([]byte(goodSVG))
	if e != nil || !ok {
		t.Fatal(e)
	}
	again, _, e := sanitizeArt(raw)
	if e != nil || !bytes.Equal(raw, again) {
		t.Fatal("not stable")
	}
	for _, bad := range []string{`<script>alert(1)</script>`, `<image href="https://example.invalid/p"/>`, `<use href="file:///tmp/x"/>`, `<set attributeName="href" to="javascript:evil"/>`, `<foreignObject/>`, `<style>@import 'https://evil.invalid'</style>`, `<a href="https://evil.invalid"/>`, `<path fill="url(https://evil.invalid)"/>`, `<path onload="webkit.messageHandlers.quota.postMessage(1)"/>`, `<rect xmlns:x="x" x:href="file:xx"/>`, `<animateTransform attributeName="href" type="rotate" from="0" to="360" dur="1s" repeatCount="indefinite"/>`, strings.Repeat(`<circle/>`, 501), strings.Repeat(" ", artSize)} {
		if _, _, e := sanitizeArt([]byte(strings.Replace(goodSVG, "<g>", "<g>"+bad, 1))); e == nil {
			t.Fatal("accepted dangerous SVG")
		}
	}
	b := openModelBook(privateTestDir(t))
	r := modelReport{Requests: 1, Model: mockModel}
	r.draw(func(k, p string) (string, *probeUsage) { return goodSVG, nil })
	b.receive(probeEvent{result: r})
	ref := r.Art.Ref
	if strings.Contains(b.script(), "<circle") || strings.Contains(b.script(), "#112233") {
		t.Fatal("raw in bridge")
	}
	b = openModelBook(filepath.Dir(filepath.Dir(b.path)))
	dir := privateTestDir(t)
	if _, out := b.artAction("artRead", ref, dir); !bytes.Equal(out, raw) {
		t.Fatal("read")
	}
	if m, _ := b.artAction("artExport", ref, dir); !strings.Contains(m, "已导出") {
		t.Fatal(m)
	}
	if m, _ := b.artAction("artExport", ref, dir); !strings.Contains(m, "失败") {
		t.Fatal("overwrite")
	}
	v, _ := b.artDir(false)
	if e := os.WriteFile(v.path(ref), []byte("<script/>"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, out := b.artAction("artRead", ref, dir); out != nil {
		t.Fatal("tampering")
	}
	b.artAction("artRemove", ref, dir)
	if _, e := os.Stat(v.path(ref)); !os.IsNotExist(e) {
		t.Fatal("not deleted")
	}
}
func TestChecksAdmin403Independent(t *testing.T) {
	_, b, _, in := newMockWindow(t, false)
	var admin, user atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/prefix/api/v1/admin/groups":
			admin.Add(1)
			if q.Method != "GET" || q.Header.Get("X-API-Key") != mockAdmin || q.Header.Get("Authorization") != "" || q.URL.Query().Get("platform") != "openai" || q.Header.Get("User-Agent") != clientUserAgent() {
				t.Error("admin headers")
			}
			http.Error(w, "private-response", 403)
		case "/prefix/api/v1/auth/login":
			if q.Header.Get("X-API-Key") != "" || q.Header.Get("Authorization") != "" {
				t.Error("login headers")
			}
			mockReply(w, Fields{"access_token": mockJWT, "user": Fields{"id": 88}, "expires_in": 600})
		case "/prefix/api/v1/groups/available":
			user.Add(1)
			if q.Header.Get("Authorization") != "Bearer "+mockJWT || q.Header.Get("X-API-Key") != "" {
				t.Error("user headers")
			}
			mockReply(w, []Fields{{"id": 9, "platform": "openai", "status": "active"}})
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	s := b.sites()[in.Site]
	s.site.Root = srv.URL + "/prefix"
	s.site.HTTPConsent = httpScope(s.site.Root, subPlatform)
	d := probeDirectory{in.Site: s}
	b.directory.Store(&d)
	p := probeInput{Site: in.Site, PlainHTTP: true, Browse: browseRequest{Seq: 1, Root: s.site.Root, Email: "x@example.invalid", Password: "mock-unique-password", Remember: true}}
	b.browser.logins = newLoginVault(privateTestDir(t))
	r := browseReply(t, b, "windowLogin", p)
	if !r.Authorized || r.Remembered != p.Browse.Email || r.Preview != nil || !strings.Contains(r.Problem, "HTTP 403") || !strings.Contains(r.Problem, "X-API-Key") || strings.Contains(b.script(), "private-response") || b.libraryMessage != "" {
		t.Fatal(r)
	}
	p.Browse.Seq++
	browseReply(t, b, "windowCheckAdmin", p)
	if admin.Load() != 2 || user.Load() != 1 {
		t.Fatal("mixed checks")
	}
	p.Browse.Seq++
	r = browseReply(t, b, "windowCheckUser", p)
	if admin.Load() != 2 || user.Load() != 2 || !r.Authorized || r.Preview != nil {
		t.Fatal("user check", r)
	}
}
func TestChecksResponsesSteps(t *testing.T) {
	cases := []struct{ wire, problem, meter string }{
		{`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":9,"output_tokens":4096,"total_tokens":4105}}`, "max_output_tokens", "已校验"},
		{`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":9,"output_tokens":10,"total_tokens":123}}`, "max_output_tokens", "字段异常"},
		{`{"status":"completed","output_text":"[1,2,3]"}`, "数量", "未知"},
		{`{"status":"completed","output_text":"sensitive-body"}`, "JSON", "未知"},
		{"data: {\"type\":\"response.output_text.delta\",\"delta\":\"sensitive-body\"}\n\ndata: [DONE]\n\n", "流式", "未知"},
	}
	for i, c := range cases {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { calls.Add(1); fmt.Fprint(w, c.wire) }))
		r, e := runProbe(context.Background(), probeInput{Model: mockModel, Protocol: "responses", PlainHTTP: true, NoAuth: true, Endpoint: srv.URL, Confirm: true, Builtin: true}, func(int) {})
		srv.Close()
		raw, _ := json.Marshal(r)
		if e != nil || len(r.Steps) != 1 || r.Steps[0].HTTP != 200 || r.Steps[0].Meter != c.meter || calls.Load() != 1 || !strings.Contains(r.FirstIssue, c.problem) || len(r.Bank.Top) > 0 || bytes.Contains(raw, []byte("sensitive-body")) {
			t.Fatal(i, e, r.Steps, r.FirstIssue)
		}
	}
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		i := int(n.Add(1))
		answer := accountBankText(i)
		if i == 1 {
			answer = "```json\n" + answer + "\n```"
		}
		item := Fields{"type": "message", "status": "completed", "role": "assistant", "content": []Fields{{"type": "output_text", "text": answer[:11]}, {"type": "output_text", "text": answer[11:]}}}
		if i == 1 {
			json.NewEncoder(w).Encode(Fields{"status": "completed", "output": []Fields{item}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		raw, _ := json.Marshal(Fields{"type": "response.output_item.done", "output_index": 0, "item": item})
		fmt.Fprintf(w, "data: %s\r\n\r\nevent: response.completed\r\ndata: {\"response\":{\"status\":\"completed\"}}", raw)
	}))
	defer srv.Close()
	r, e := runProbe(context.Background(), probeInput{Model: mockModel, Protocol: "responses", PlainHTTP: true, NoAuth: true, Endpoint: srv.URL, Confirm: true, Builtin: true}, func(int) {})
	if e != nil || r.Fault != "" || r.Bank.Valid != 1 || len(r.Bank.Top) != 5 || r.Metered != 0 || r.Requests != 3 || r.Bank.Candidate != "" {
		t.Fatal(e, r, r.Bank)
	}
}
func TestChecksModesAndWindowArt(t *testing.T) {
	for _, n := range []nativeOptions{{Mode: "light", Rounds: 1, Budget: 3}, {Mode: "full", Rounds: 1, Full: true, Budget: 8}, {Mode: "deep", Rounds: 3, Full: true, Style: true, Draw: true, DrawConsent: true, Budget: 18}, {Mode: "art", Draw: true, DrawConsent: true, Budget: 1}} {
		p := probeInput{Native: n, styles: make([]styleReference, 34)}
		if !p.nativeValid(true) || p.nativeValid(false) {
			t.Fatal(n)
		}
		p.Native.Budget++
		if p.nativeValid(true) {
			t.Fatal("overbudget")
		}
		p.Native = n
		p.Native.DrawConsent = !n.DrawConsent
		if p.nativeValid(true) {
			t.Fatal("unconfirmed")
		}
	}
	for _, cpa := range []bool{true, false} {
		for _, proto := range []string{"chat", "responses"} {
			t.Run(fmt.Sprint(cpa, proto), func(t *testing.T) {
				g, b, w, in := newMockWindow(t, cpa)
				in.Protocol = proto
				if !cpa {
					in.Window.Quota = 5
				}
				in.Window.Engine = "native"
				in.Window.Limit = 1
				in.Native = nativeOptions{Mode: "art", Draw: true, DrawConsent: true, Budget: 1}
				g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
					if n != 1 {
						t.Error("replayed")
					}
					if proto == "responses" {
						if body["max_output_tokens"] != float64(artOutputLimit) {
							t.Error("cap")
						}
						json.NewEncoder(out).Encode(mockResponse(goodSVG, 10))
					} else {
						if body["max_completion_tokens"] != float64(artOutputLimit) {
							t.Error("cap")
						}
						json.NewEncoder(out).Encode(Fields{"choices": []Fields{{"message": Fields{"content": goodSVG}, "finish_reason": "stop"}}})
					}
				}
				if e := b.validateWindow(in, w); e != nil {
					t.Fatal(e)
				}
				history, e := testRound(context.Background(), b, w, in)
				if e != nil || len(history) != 1 || g.infer != 1 || g.temp != nil || g.store.pending() || g.off[1] || g.off[2] {
					t.Fatal("recovery", e)
				}
				r := history[0]
				if !r.coherent() || r.Art == nil || !r.Art.Animated || r.Bank != nil || r.Dimensions != nil || len(r.Steps) != 1 || r.Reference || r.Account == "" {
					t.Fatal(r)
				}
			})
		}
	}
}

func TestChecksLivePlansOffline(t *testing.T) {
	for _, proto := range []string{"chat", "responses"} {
		for _, n := range []nativeOptions{{Mode: "light", Rounds: 1, Budget: 3}, {Mode: "full", Rounds: 1, Full: true, Budget: 8}, {Mode: "deep", Rounds: 3, Full: true, Style: true, Draw: true, DrawConsent: true, Budget: 18}} {
			t.Run(proto+"-"+n.Mode, func(t *testing.T) {
				var count atomic.Int32
				refs := make([]styleReference, 34)
				for i := range refs {
					refs[i] = styleReference{fmt.Sprint("fixture-", i), [6]float64{.3, .2, .2, .2, .15, .1}}
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					var body struct {
						Input    string
						Messages []struct{ Content string }
						Stream   bool
						Tools    []any
						Cap      int `json:"max_output_tokens"`
						ChatCap  int `json:"max_completion_tokens"`
					}
					if json.NewDecoder(q.Body).Decode(&body) != nil {
						t.Error("body")
						return
					}
					i := int(count.Add(1))
					text := body.Input
					cap := body.Cap
					if proto == "chat" {
						text = body.Messages[0].Content
						cap = body.ChatCap
					}
					answer := simulatedAnswer(text)
					want := fullOutputLimit
					switch {
					case i <= n.Rounds*3:
						answer = accountBankText(i)
						want = bankOutputLimit
					case n.Draw && i == n.Rounds*3+1:
						answer = goodSVG
						want = artOutputLimit
					case n.Style && i <= n.Rounds*3+4:
						want = bankOutputLimit
						answer = []string{"35%", "I cannot assume liability.", "## Guide\n1. Example"}[i-n.Rounds*3-2]
					}
					if cap != want {
						t.Errorf("wrong cap %d: %d vs %d", i, cap, want)
					}
					if body.Stream && cap == artOutputLimit {
						if proto == "responses" {
							json.NewEncoder(w).Encode(mockResponse(answer, 10))
						} else {
							json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": Fields{"content": answer}, "finish_reason": "stop"}}})
						}
						return
					}
					if body.Stream && cap != bankOutputLimit {
						w.Header().Set("Content-Type", "text/event-stream")
						if proto == "responses" {
							fmt.Fprint(w, mockStream())
						} else {
							fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"TI"}}]}

data: {"choices":[{"delta":{"content":"DE"},"finish_reason":"stop"}]}

data: [DONE]

`)
						}
						return
					}
					if proto == "responses" {
						out := mockResponse(answer, 10)
						if len(body.Tools) > 0 {
							out["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private-fixture", "arguments": `{"color":"teal"}`}}
						}
						json.NewEncoder(w).Encode(out)
						return
					}
					msg := Fields{"content": answer}
					finish := "stop"
					if len(body.Tools) > 0 {
						finish = "tool_calls"
						msg = Fields{"tool_calls": []Fields{{"id": "synthetic", "type": "function", "function": Fields{"name": "record_color", "arguments": `{"color":"teal"}`}}}}
					}
					json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": msg, "finish_reason": finish}}})
				}))
				defer srv.Close()
				r, e := runProbe(context.Background(), probeInput{Model: mockModel, Endpoint: srv.URL, NoAuth: true, PlainHTTP: true, Confirm: true, Protocol: proto, Builtin: true, Native: n, styles: refs}, func(int) {})
				r.evaluate(nil, false)
				if e != nil || r.Fault != "" || r.Requests != n.Budget || len(r.Steps) != n.Budget || int(count.Load()) != n.Budget || r.Bank.Valid != n.Rounds || len(r.Bank.Top) != 5 || r.Dimensions.AccountVerified || n.Draw && (r.Art == nil || !r.Art.Animated) || n.Style && (r.Bank.Supplement == nil || len(r.Bank.Supplement.Top) != 5) || n.Full && (r.Passed != 3 || r.Tool != "通过" || r.Stream != "通过") {
					t.Fatal(e, r.Fault, r.Steps)
				}
			})
		}
	}
}

func TestChecksTerminalRequired(t *testing.T) {
	wire := `data: {"type":"response.output_text.delta","delta":"[1,"}

data: {"type":"response.output_text.delta","delta":"2]"}

data: {"type":"response.completed","response":{"status":"completed"}}`
	m, _, err := decodeResponse([]byte(wire), "bank", "text/event-stream", &modelReport{})
	if err != nil || m.Content != "[1,2]" {
		t.Fatal(m, err)
	}
	for _, bad := range []string{strings.Replace(wire, "response.completed", "response.incomplete", 1), strings.Replace(wire, "[1,", "[1,", 1) + "\n\ndata: {}", strings.Replace(wire, `"delta":"2]"`, `"delta":"2]","content_index":0,"output_index":1`, 1)} {
		if _, _, e := decodeResponse([]byte(bad), "bank", "text/event-stream", &modelReport{}); e == nil {
			t.Fatal("ambiguous stream accepted")
		}
	}
}

func TestChecksPartialNotCandidate(t *testing.T) {
	c, _ := catalog()
	for _, n := range []int{1, 2} {
		var r modelReport
		r.Model = mockModel
		calls := 0
		r.nativeChecks(t.Context(), c, probeInput{}, func(k, p string) (string, *probeUsage) {
			calls++
			if calls > n {
				return "[1]", nil
			}
			return accountBankText(calls), nil
		})
		r.evaluate(nil, false)
		if calls != n+1 || r.Bank.Valid != 0 || r.Bank.Candidate != "" || r.Bank.Partial == nil || r.Bank.Partial.Samples != n || len(r.Bank.Partial.Top) != 5 || len(r.Bank.Top) > 0 || r.Dimensions.Identity != nil {
			t.Fatal(n, r.Bank)
		}
	}
}
