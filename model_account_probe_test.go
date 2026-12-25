package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func accountBankText(n int) string {
	c, _ := catalog()
	vals := make([]int, c.Questions[(n-1)%3].Count)
	rng := rand.New(rand.NewPCG(123, uint64(n)))
	for i := range vals {
		vals[i] = 1 + rng.IntN(355)
	}
	raw, _ := json.Marshal(vals)
	return string(raw)
}
func mockFiles(w http.ResponseWriter) {
	fmt.Fprint(w, `{"files":[{"name":"private-1","provider":"codex","account_type":"oauth","disabled":false,"auth_index":"index-1","id_token":{"chatgpt_account_id":"workspace-1"}},{"name":"private-2","provider":"codex","disabled":false,"auth_index":"index-2","chatgpt_account_id":"workspace-2"}]}`)
}
func codexInput(marks []string) probeInput {
	return probeInput{Site: "demo", Accounts: marks, Codex: true, Confirm: true, PlainHTTP: true, Protocol: "responses", Model: "gpt-6.3-astra", Builtin: true}
}
func mockCodexEnvelope(w http.ResponseWriter, reply Fields) {
	// The Codex upstream sometimes leaves final.output empty. Exercise its
	// actual indexed output_item.done dialect, including tool output.
	var wire strings.Builder
	for i, item := range reply["output"].([]Fields) {
		if item["type"] == "function_call" {
			args, _ := json.Marshal(item["arguments"])
			fmt.Fprintf(&wire, "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"delta\":%s}\n\n", args)
		}
		raw, _ := json.Marshal(item)
		fmt.Fprintf(&wire, "data: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":%s}\n\n", i, raw)
	}
	reply["output"] = []Fields{}
	raw, _ := json.Marshal(reply)
	fmt.Fprintf(&wire, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":%s}\n\n", raw)
	json.NewEncoder(w).Encode(Fields{"status_code": 200, "header": Fields{"Content-Type": []string{"text/event-stream; charset=utf-8"}}, "body": wire.String()})
}
func TestAccountCodexFingerprints(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	var reference [][]int
	if path := os.Getenv("QUOTAPORT_TEST_MODELTRACE"); path != "" {
		raw, _ := os.ReadFile(path)
		var a []struct {
			ID        string
			Sequences [][]int
		}
		json.Unmarshal(raw, &a)
		for _, v := range a {
			if v.ID == "gpt-6.3-astra" {
				reference = v.Sequences
			}
		}
		if len(reference) != 3 {
			t.Fatal("reference missing")
		}
	}
	for _, rt := range routes {
		t.Run(rt.version, func(t *testing.T) {
			var post, get atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Header.Get("Authorization") != "Bearer fake-management" || q.Header.Get("X-API-Key") != "" {
					t.Error("management scope")
				}
				if q.Method == "GET" && q.URL.Path == "/gw"+rt.list {
					get.Add(1)
					mockFiles(w)
					return
				}
				n := int(post.Add(1))
				acct := 1
				if n > 3 && n <= 6 {
					acct = 2
				}
				var env Fields
				var body struct {
					Input []struct {
						Role, Type string
						Content    []struct{ Type, Text string }
					}
					Store, Stream       *bool
					Model, Instructions string
					Max                 int `json:"max_output_tokens"`
					Tools               []any
				}
				limit := bankOutputLimit
				if n > 6 {
					limit = 384
				}
				if q.URL.Path != "/gw"+rt.call || q.Method != "POST" || json.NewDecoder(q.Body).Decode(&env) != nil || len(env) != 5 || env["auth_index"] != fmt.Sprintf("index-%d", acct) || env["url"] != "https://chatgpt.com/backend-api/codex/responses" || env["method"] != "POST" || json.Unmarshal([]byte(env.str("data")), &body) != nil || body.Stream == nil || !*body.Stream || body.Store == nil || *body.Store || body.Instructions == "" || body.Max != limit || body.Model != "gpt-6.3-astra" || len(body.Input) != 1 || body.Input[0].Role != "user" || len(body.Input[0].Content) != 1 || body.Input[0].Content[0].Type != "input_text" {
					t.Error("invalid Codex management request")
					w.WriteHeader(400)
					return
				}
				h := env.obj("header")
				if len(h) != 6 || h["Authorization"] != "Bearer $TOKEN$" || h["Chatgpt-Account-Id"] != fmt.Sprintf("workspace-%d", acct) || h["Accept"] != "text/event-stream" || h["Content-Type"] != "application/json" || strings.Contains(env.str("data"), "$TOKEN$") {
					t.Error("credential leak or header drift")
				}
				prompt := body.Input[0].Content[0].Text
				size := 10
				answer := simulatedAnswer(prompt)
				if n <= 6 {
					answer = accountBankText(n)
					if len(reference) > 0 {
						raw, _ := json.Marshal(reference[(n-1)%3])
						answer = string(raw)
					}
				} else if strings.Contains(prompt, tokenWords[1]) {
					size = 65
				} else if strings.Contains(prompt, tokenWords[2]) {
					size = 80
				} else if strings.Contains(prompt, "TIDE") {
					answer = "TIDE"
				}
				reply := mockResponse(answer, size)
				if len(body.Tools) > 0 {
					reply["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "mock-sensitive", "arguments": `{"color":"teal"}`}}
				}
				mockCodexEnvelope(w, reply)
			}))
			defer server.Close()
			b, m := fixtureBook(t, server.URL+"/gw", "cpa", rt.version)
			p := codexInput(m)
			b.handle("probeStart", p)
			drainProbes(t, b)
			if post.Load() != 6 || get.Load() != 6 || len(b.history) != 2 || b.history[0].Channel == b.history[1].Channel {
				t.Fatal("wrong count", post.Load(), get.Load(), b.message)
			}
			for i, r := range b.history {
				if r.Binding != "codex" || r.Account != m[i] || r.Bank == nil || r.Bank.Samples != 3 || r.Metered != 3 || len(r.Receipts) != 0 || len(reference) > 0 && r.Bank.Candidate != p.Model {
					t.Fatal("codex result", r)
				}
			}
			p.Accounts = m[:1]
			p.Builtin = false
			p.Enroll = true
			b.handle("probeStart", p)
			drainProbes(t, b)
			if r := b.history[2]; post.Load() != 18 || get.Load() != 18 || !r.complete() || !r.Reference || r.Tool != "通过" || r.Stream != "通过" || r.Passed != 3 {
				t.Fatal("personal", r)
			}
		})
	}
}
func TestAccountCodexFailClosed(t *testing.T) {
	for _, what := range []string{"missing", "duplicate", "changed", "key", "denied", "redirect", "auth", "timeout", "bad-sse", "conflict", "workspace", "cut", "cancel"} {
		t.Run(what, func(t *testing.T) {
			var calls atomic.Int32
			began := make(chan struct{}, 1)
			release := make(chan struct{})
			trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { t.Error("redirect followed") }))
			defer trap.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Method == "GET" {
					switch what {
					case "missing":
						fmt.Fprint(w, `{"files":[]}`)
					case "duplicate":
						fmt.Fprint(w, `{"files":[{"name":"private-1","provider":"codex","disabled":false,"auth_index":"index-1","chatgpt_account_id":"workspace-1"},{"name":"other","provider":"other","auth_index":"index-1"}]}`)
					case "changed":
						fmt.Fprint(w, `{"files":[{"name":"private-1","provider":"codex","disabled":false,"auth_index":"index-1","chatgpt_account_id":"workspace-2"}]}`)
					case "key":
						fmt.Fprint(w, `{"files":[{"name":"private-1","provider":"codex","account_type":"api_key","disabled":false,"auth_index":"index-1","chatgpt_account_id":"workspace-1"}]}`)
					default:
						mockFiles(w)
					}
					return
				}
				calls.Add(1)
				switch what {
				case "denied":
					w.WriteHeader(401)
				case "redirect":
					http.Redirect(w, q, trap.URL, 307)
				case "auth":
					fmt.Fprint(w, `{"status_code":401,"body":"mock-sensitive"}`)
				case "timeout":
					w.WriteHeader(502)
				case "conflict":
					fmt.Fprint(w, `{"status_code":401,"status_code":200}`)
				case "workspace":
					fmt.Fprint(w, `{"status_code":200,"header":{"Chatgpt-Account-Id":["wrong"]}}`)
				case "cut":
					w.Header().Set("Content-Length", "256")
					fmt.Fprint(w, "mock-sensitive")
				case "cancel":
					began <- struct{}{}
					<-release
				default:
					fmt.Fprint(w, `{"status_code":200,"header":{"Content-Type":["text/event-stream"]},"body":"data: [DONE]\n\n"}`)
				}
			}))
			defer srv.Close()
			defer close(release)
			b, m := fixtureBook(t, srv.URL, "cpa", "v8")
			p := codexInput(m)
			p.Builtin = false
			for _, f := range []func(*probeInput){func(q *probeInput) { q.Endpoint = srv.URL }, func(q *probeInput) { q.Secret = "fake-inference" }, func(q *probeInput) { q.NoAuth = true }, func(q *probeInput) { q.Protocol = "chat" }, func(q *probeInput) { q.Model = "$TOKEN$" }, func(q *probeInput) { q.Accounts = nil }, func(q *probeInput) { q.Site = "" }, func(q *probeInput) { q.Verify = true }, func(q *probeInput) { q.PlainHTTP = false }} {
				bad := p
				f(&bad)
				if _, err := b.sites().plan(bad); err == nil {
					t.Fatal("unsafe plan")
				}
			}
			b.handle("probeStart", p)
			if what == "cancel" {
				select {
				case <-began:
					b.handle("probeCancel", probeInput{})
				case <-time.After(time.Second):
					t.Fatal("cancel not started")
				}
			}
			drainProbes(t, b)
			if what == "missing" || what == "changed" || what == "duplicate" || what == "key" {
				if calls.Load() != 0 || b.message == "" {
					t.Fatal("preflight bypassed")
				}
				return
			}
			if calls.Load() != 1 || len(b.history) != 1 || b.history[0].Fault == "" || b.history[0].Ability != unknown || b.history[0].Reference {
				t.Fatal("fallback", calls.Load(), b.message)
			}
		})
	}
}
func serveExactUsage(t *testing.T, w http.ResponseWriter, q *http.Request, id string, account int) {
	t.Helper()
	if q.Method != "GET" || q.Header.Get("Authorization") != "" || q.Header.Get("X-API-Key") != "fake-management" || q.URL.Query().Get("request_id") != "client:"+id || q.URL.Query().Get("exact_total") != "true" || len(q.URL.Query()) != 4 {
		t.Error("invalid usage query / management auth")
	}
	json.NewEncoder(w).Encode(Fields{"code": 0, "data": Fields{"total": 1, "page": 1, "pages": 1, "items": []Fields{{"request_id": "client:" + id, "account_id": account, "actual_cost": 0.125, "upstream_request_id": "mock-sensitive"}}}})
}
func TestAccountSubReceipts(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	for _, what := range []string{"async", "responses", "missing", "ambiguous", "truncated", "foreign", "duplicated", "wrong-id", "wrong-model", "wrong-protocol", "mixed", "reused", "denied", "cancel", "timeout", "changed-site", "redirect", "invalid-header", "usage-redirect"} {
		t.Run(what, func(t *testing.T) {
			var inference, reads atomic.Int32
			began := make(chan struct{}, 1)
			release := make(chan struct{})
			var b *modelBook
			trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { t.Error("redirect followed") }))
			defer trap.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.URL.Path == "/proxy/api/v1/admin/usage" {
					n := inference.Load()
					id := fmt.Sprintf("server-%d", n)
					k := reads.Add(1)
					if what == "async" && k == 1 || what == "timeout" {
						fmt.Fprint(w, `{"code":0,"data":{"items":[],"total":0,"pages":0}}`)
						return
					}
					switch what {
					case "denied":
						w.WriteHeader(403)
						fmt.Fprint(w, "mock-sensitive")
					case "usage-redirect":
						http.Redirect(w, q, trap.URL, 302)
					case "cancel":
						began <- struct{}{}
						<-release
					case "ambiguous":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:server-1","account_id":1},{"request_id":"client:server-1","account_id":2}],"total":2}}`)
					case "truncated":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:server-1","account_id":1}],"total":2}}`)
					case "duplicated":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:server-1","account_id":2,"account_id":1}],"total":1}}`)
					case "wrong-id":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:body-id","account_id":1}],"total":1}}`)
					case "wrong-model":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:server-1","account_id":1,"model":"other"}],"total":1}}`)
					case "wrong-protocol":
						fmt.Fprint(w, `{"data":{"items":[{"request_id":"client:server-1","account_id":1,"inbound_endpoint":"/v1/responses"}],"total":1}}`)
					case "foreign":
						serveExactUsage(t, w, q, id, 900)
					case "mixed":
						serveExactUsage(t, w, q, id, int(n))
					default:
						serveExactUsage(t, w, q, id, 2)
					}
					return
				}
				if q.Method != "POST" || q.Header.Get("X-API-Key") != "" || q.Header.Get("Authorization") != "Bearer fake-inference" || q.Header.Get("X-Client-Request-ID") != "" {
					t.Error("wrong inference credentials / forged id")
				}
				n := int(inference.Add(1))
				id := fmt.Sprintf("server-%d", n)
				if what == "reused" {
					id = "server-1"
				}
				if what != "missing" {
					w.Header().Set("X-Client-Request-ID", id)
				}
				if what == "invalid-header" {
					w.Header().Add("X-Client-Request-ID", "other")
				}
				if what == "redirect" {
					http.Redirect(w, q, trap.URL, 307)
					return
				}
				if what == "changed-site" {
					d := probeDirectory{}
					b.directory.Store(&d)
				}
				if what == "responses" {
					json.NewEncoder(w).Encode(mockResponse(accountBankText(n), 10))
					return
				}
				json.NewEncoder(w).Encode(Fields{"id": "body-id", "choices": []Fields{{"message": Fields{"content": accountBankText(n)}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
			}))
			defer srv.Close()
			defer close(release)
			var m []string
			b, m = fixtureBook(t, srv.URL+"/proxy", "sub", "")
			p := probeInput{Site: "demo", Model: "gpt-6.3-astra", Builtin: true, Confirm: true, PlainHTTP: true, Secret: "fake-inference", Endpoint: srv.URL + "/proxy"}
			if what == "responses" {
				p.Protocol = "responses"
			}
			b.handle("probeStart", p)
			if what == "cancel" {
				select {
				case <-began:
					b.handle("probeCancel", probeInput{})
				case <-time.After(time.Second):
					t.Fatal("no lookup")
				}
			}
			drainProbes(t, b)
			if len(b.history) != 1 || strings.Contains(b.script(), "server-") || strings.Contains(b.script(), "body-id") {
				t.Fatal("leak or missing report", b.message)
			}
			r := b.history[0]
			if what == "async" || what == "responses" {
				if inference.Load() != 3 || r.Binding != "usage" || r.Bank.Samples != 3 || r.Account != m[1] || r.Cost != 0.375 || len(r.Receipts) != 3 || what == "async" && reads.Load() != 4 {
					t.Fatal(r)
				}
				return
			}
			count := int32(1)
			if what == "mixed" || what == "reused" {
				count = 2
			}
			if inference.Load() != count || r.Fault == "" || r.Bank.Candidate != "" || r.Bank.Probability != 0 || r.Account != "" || r.Reference || r.Ability != unknown || r.Metered == 0 && what != "redirect" {
				t.Fatal("unsafe result", r)
			}
			if what == "missing" && reads.Load() != 0 || what == "timeout" && reads.Load() != 5 || what == "mixed" && len(r.Receipts) != 2 {
				t.Fatal("bad match count")
			}
		})
	}
}
func TestAccountSubDeadline(t *testing.T) {
	// A context expiring during asynchronous polling must not issue another GET.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"data":{"items":[],"total":0}}`)
	}))
	defer srv.Close()
	b, _ := fixtureBook(t, srv.URL, "sub", "")
	s := usageProbe{site: b.sites()["demo"], seen: &b.receipts}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
	defer cancel()
	err := s.match(ctx, probeClient(), probeInput{check: func() error { return nil }}, http.Header{"X-Client-Request-Id": []string{"test"}}, &modelReport{})
	if err == nil || calls.Load() != 1 {
		t.Fatal("timeout")
	}
}

func TestAccountSubBaselineIsolation(t *testing.T) {
	var calls, account atomic.Int32
	account.Store(1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/gateway/api/v1/admin/usage" {
			serveExactUsage(t, w, q, fmt.Sprintf("round-%d", calls.Load()), int(account.Load()))
			return
		}
		if q.URL.Path != "/gateway/v1/responses" || q.Header.Get("Authorization") != "Bearer fake-inference" || q.Header.Get("X-Client-Request-ID") != "" {
			t.Error("protocol or header")
		}
		n := calls.Add(1)
		w.Header().Set("X-Client-Request-ID", fmt.Sprintf("round-%d", n))
		var req Fields
		json.NewDecoder(q.Body).Decode(&req)
		if req["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, mockStream())
			return
		}
		size := 10
		prompt := req.str("input")
		if strings.Contains(prompt, tokenWords[1]) {
			size = 70
		}
		if strings.Contains(prompt, tokenWords[2]) {
			size = 35
		}
		reply := mockResponse(simulatedAnswer(prompt), size)
		if req["tools"] != nil {
			reply["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private", "arguments": `{"color":"teal"}`}}
		}
		json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	b, marks := fixtureBook(t, srv.URL+"/gateway", "sub", "")
	p := probeInput{Site: "demo", Confirm: true, PlainHTTP: true, Protocol: "responses", Model: "custom", Secret: "fake-inference", Endpoint: srv.URL + "/gateway", Enroll: true}
	for i := range 5 {
		p.Enroll = i < 3
		if i == 4 {
			account.Store(2)
		}
		b.handle("probeStart", p)
		drainProbes(t, b)
		if len(b.history) != i+1 {
			t.Fatal(b.message)
		}
		r := b.history[i]
		if !r.complete() || r.Account != marks[account.Load()-1] || r.Reference != p.Enroll || r.CostReports != 12 || i == 3 && r.Ability != similar || i == 4 && (r.Channel == b.history[0].Channel || r.Baseline != 0 || r.Ability != unknown) {
			t.Fatal(i, r)
		}
	}
	for _, change := range []func(*modelReport){func(r *modelReport) { r.Protocol = "chat" }, func(r *modelReport) { r.Model = "other" }, func(r *modelReport) { r.Channel = "other" }, func(r *modelReport) { r.Receipts = r.Receipts[:11] }, func(r *modelReport) { r.Fault = "HTTP 401" }, func(r *modelReport) { r.Fault = "网络超时" }} {
		r := b.history[3]
		change(&r)
		r.Passed = 0
		r.evaluate(b.history, false)
		if r.Ability != unknown || r.Identity != unknown || r.Reference {
			t.Fatal("unsafe score", r)
		}
	}
	// A chosen independent route is a target expectation, not a pin.
	p.Routes = []probeRoute{{Mark: marks[0], Endpoint: p.Endpoint, Secret: p.Secret}}
	p.Endpoint = ""
	p.Secret = ""
	p.Enroll = true
	b.handle("probeStart", p)
	drainProbes(t, b)
	if r := b.history[5]; r.Fault == "" || r.Requests != 1 || r.Receipts[0] != marks[1] || r.Reference || r.Account != "" {
		t.Fatal("route not verified", r)
	}
}
