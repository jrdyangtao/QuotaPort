package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGatewayBoundary(t *testing.T) {
	for _, host := range []string{"127.0.0.2", "localhost", "[::1]", "[fd12:3456::1]", "192.168.1.2", "10.0.1.2", "172.31.255.254", "[::ffff:192.168.22.1]"} {
		base := "http://" + host + ":8317/path/proxy-1"
		for proto, suffix := range map[string]string{"chat": "/chat/completions", "responses": "/responses"} {
			for _, tail := range []string{"", "/", "/v1", "/v1/", "/v1" + suffix + "/", suffix} {
				p := probeInput{Model: "m", Endpoint: base + tail, Confirm: true, Protocol: proto, Secret: "test-key"}
				want := base + "/v1" + suffix
				if tail == suffix {
					want = base + suffix
				}
				if p.endpoint() != want || p.valid() {
					t.Fatal("wrong endpoint or silent plain HTTP", p.endpoint(), want)
				}
				p.PlainHTTP = true
				if !p.valid() {
					t.Fatal(base, tail)
				}
				for _, kind := range []string{"sub", "cpa"} {
					if root, e := cleanSiteRoot(base+tail, kind); e != nil || root != base {
						t.Fatal(root, e)
					}
				}
			}
		}
	}
	for _, raw := range []string{"http://8.8.8.8:8317", "http://[2606:4700::1]", "http://[::ffff:8.8.8.8]", "http://localhost.fake", "http://127.1", "http://169.254.169.254", "http://192.168.1.1.evil.org", "http://0.0.0.0", "http://172.32.0.1", "http://[fe80::a%25eth0]", "http://[::1]:0", "http://::1:80", "https://x:65536", "https://x:", "https://user@x", "https://x/a%2fb", "https://x/a/../b", "https://x/a//b", "https://x/foo#", "https://x/foo?", "https://x/foo\\bar"} {
		if _, e := cleanRoot(raw); e == nil || (probeInput{Endpoint: raw}).endpoint() != "" {
			t.Fatal("unsafe input", raw)
		}
	}
	for _, path := range []string{"/prefix/v1/responses", "/prefix/v1/v1", "/a/api/v1/admin", "/v1/messages", "/v0/management/api-call", "/prefix/v1/anything"} {
		if (probeInput{Endpoint: "https://example.org" + path}).endpoint() != "" {
			t.Fatal("wrong protocol or admin accepted", path)
		}
	}
	if withinSite("https://a/x", "https://a/xx/v1/responses") || withinSite("https://a/x", "http://a/x/v1/responses") || withinSite("https://a/x", "https://b/x/v1/responses") {
		t.Fatal("site scope")
	}
}
func TestHTTPRequiresSpecificSiteConsent(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		if q.URL.Path != "/g/api/v1/admin/accounts" || q.Header.Get("X-API-Key") != "fake-admin" || q.Header.Get("Authorization") != "" {
			t.Error("wrong scope")
		}
		fmt.Fprint(w, `{"data":{"items":[],"pages":1}}`)
	}))
	defer srv.Close()
	var event Fields
	c := Controller{Path: filepath.Join(t.TempDir(), "settings.json"), Vault: vault{}, Notify: func(m Fields) { event = m }}
	c.boot()
	p := Request{Action: "connect", Name: "S", Root: srv.URL + "/g/v1/responses", Key: "fake-admin", Remember: true}
	c.handle(context.Background(), p)
	if calls.Load() != 0 || event.str("event") != "failure" {
		t.Fatal("no confirmation")
	}
	p.PlainHTTP = true
	c.handle(context.Background(), p)
	if calls.Load() != 1 || len(c.prefs.Sites) != 1 {
		t.Fatal(event)
	}
	s := c.prefs.Sites[0]
	if !s.approved() || s.Root != srv.URL+"/g" {
		t.Fatal("missing saved confirmation")
	}
	s.Root += "2"
	if s.approved() {
		t.Fatal("consent carried to another prefix")
	}
	c.prefs.Sites[0].HTTPConsent = ""
	if e := c.save(); e != nil {
		t.Fatal(e)
	}
	c.boot()
	if c.live[s.ID].key != "" {
		t.Fatal("unconfirmed saved root automatically loaded key")
	}
}
func fixtureBook(t *testing.T, root, kind, version string) (*modelBook, []string) {
	t.Helper()
	s := Site{ID: "demo", Name: "Site", Root: root, Platform: kind, HTTPConsent: httpScope(root, kind)}
	x := &connection{key: "fake-management", version: version}
	var marks []string
	for i := 1; i <= 2; i++ {
		name := fmt.Sprintf("private-%d", i)
		r := readRow(Fields{"id": fmt.Sprint(i), "name": name, "type": "oauth", "platform": "openai", "status": "active"}, nil, "", 1)
		if kind == "cpa" {
			ref := cpaRef{index: fmt.Sprintf("index-%d", i), name: name, workspace: fmt.Sprintf("workspace-%d", i), writable: true}
			r.remote = ref
			r.ID = ref.id()
		}
		x.rows = append(x.rows, r)
		marks = append(marks, probeMark(s, r))
	}
	c := Controller{prefs: Preferences{Sites: []Site{s}}, live: map[string]*connection{"demo": x}}
	d := c.probeDirectory()
	b := openModelBook(t.TempDir())
	b.directory.Store(&d)
	return b, marks
}
func drainProbes(t *testing.T, b *modelBook) {
	t.Helper()
	for b.cancel != nil {
		select {
		case e := <-b.events:
			b.receive(e)
		case <-time.After(5 * time.Second):
			t.Fatal("stalled queue")
		}
	}
	for _, secret := range []string{"private-", "workspace-", "index-", "fake-management", "fake-inference", "http://", "mock-sensitive"} {
		if strings.Contains(b.script(), secret) {
			t.Fatal("bridge leak", secret)
		}
	}
}
func TestSubAccountQueue(t *testing.T) {
	var order []string
	var changed, denied atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("X-API-Key") != "fake-management" || q.Header.Get("Authorization") != "" {
			t.Error("wrong Sub auth")
		}
		if q.Method == "GET" && q.URL.Path == "/proxy/api/v1/admin/accounts" && q.URL.Query().Get("lite") == "1" {
			name := "private-1"
			if changed.Load() {
				name = "different"
			}
			fmt.Fprintf(w, `{"data":{"items":[{"id":1,"name":%q,"type":"oauth","platform":"openai","status":"active"},{"id":2,"name":"private-2","type":"oauth","platform":"openai","status":"active"}]}}`, name)
			return
		}
		body, _ := io.ReadAll(q.Body)
		if q.Method != "POST" || string(body) != `{"model_id":"gpt-6.3-astra"}` {
			t.Error("not a fixed admin test")
		}
		order = append(order, q.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if denied.Load() {
			fmt.Fprintln(w, `data: {"type":"error","error":"API returned 401: mock-sensitive"}`)
			return
		}
		fmt.Fprint(w, "data: {\"type\":\"test_start\"}\n\ndata: {\"type\":\"content\",\"text\":\"mock-sensitive\"}\n\ndata: {\"type\":\"test_complete\",\"success\":true}\n\n")
	}))
	defer s.Close()
	b, marks := fixtureBook(t, s.URL+"/proxy", "sub", "")
	p := probeInput{Site: "demo", Model: "gpt-6.3-astra", SelfTest: true, PlainHTTP: true, Accounts: marks}
	b.handle("probeStart", p)
	if b.cancel != nil {
		t.Fatal("unconfirmed")
	}
	p.Confirm = true
	b.handle("probeStart", p)
	drainProbes(t, b)
	if !slices.Equal(order, []string{"/proxy/api/v1/admin/accounts/1/test", "/proxy/api/v1/admin/accounts/2/test"}) || len(b.history) != 2 || b.history[0].Channel == b.history[1].Channel || b.history[0].Fault != "" || b.history[1].Bank != nil || b.number != 2 {
		t.Fatal(order, b.message, b.history)
	}
	changed.Store(true)
	p.Accounts = marks[:1]
	b.handle("probeStart", p)
	drainProbes(t, b)
	if len(order) != 2 || b.history[2].Fault == "" || b.history[2].Requests != 0 {
		t.Fatal("stale record accepted")
	}
	changed.Store(false)
	denied.Store(true)
	p.Accounts = marks
	b.handle("probeStart", p)
	drainProbes(t, b)
	if len(order) != 3 || len(b.history) != 4 || !strings.Contains(b.history[3].Fault, "401") {
		t.Fatal("embedded 401 replayed or missed")
	}
}
func TestCPAAccountQueue(t *testing.T) {
	for _, rt := range routes {
		t.Run(rt.version, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Header.Get("Authorization") != "Bearer fake-management" || q.Header.Get("X-Api-Key") != "" {
					t.Error("wrong CPA auth")
				}
				if q.URL.Path == "/proxy"+rt.list && q.Method == "GET" {
					fmt.Fprint(w, `{"files":[{"name":"private-1","provider":"codex","disabled":false,"auth_index":"index-1","chatgpt_account_id":"workspace-1"},{"name":"private-2","provider":"codex","disabled":false,"auth_index":"index-2","chatgpt_account_id":"workspace-2"}]}`)
					return
				}
				var payload Fields
				json.NewDecoder(q.Body).Decode(&payload)
				n := calls.Add(1)
				if q.URL.Path != "/proxy"+rt.call || q.Method != "POST" || payload.str("auth_index") != fmt.Sprintf("index-%d", n) || payload.obj("header").str("Authorization") != "Bearer $TOKEN$" || payload.str("method") != "GET" || payload.str("url") != "https://chatgpt.com/backend-api/wham/usage" {
					t.Error("untrusted CPA action")
				}
				fmt.Fprint(w, `{"status_code":200,"body":{"account_id":"workspace-1"}}`)
			}))
			defer s.Close()
			b, marks := fixtureBook(t, s.URL+"/proxy", "cpa", rt.version)
			p := probeInput{Site: "demo", SelfTest: true, PlainHTTP: true, Confirm: true, Accounts: marks}
			b.handle("probeStart", p)
			drainProbes(t, b)
			if calls.Load() != 2 || len(b.history) != 2 || b.history[0].Fault != "" || !strings.Contains(b.history[1].Fault, "归属") || b.history[1].Bank != nil {
				t.Fatal(b.message, b.history)
			}
		})
	}
}
func TestIsolatedRoutesAnd401(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	for _, kind := range []string{"sub", "cpa"} {
		for _, proto := range []string{"chat", "responses"} {
			t.Run(kind+"/"+proto, func(t *testing.T) {
				var calls atomic.Int32
				var fail atomic.Bool
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					if kind == "sub" && q.URL.Path == "/gateway/api/v1/admin/usage" {
						n := int(calls.Load())
						serveExactUsage(t, w, q, fmt.Sprintf("mock-%d", n), (n-1)/3+1)
						return
					}
					n := int(calls.Add(1))
					if kind == "sub" {
						w.Header().Set("X-Client-Request-ID", fmt.Sprintf("mock-%d", n))
					}
					id := (n-1)/3 + 1
					if fail.Load() {
						id = 1
					}
					path := "/chat/completions"
					if proto == "responses" {
						path = "/responses"
					}
					if q.Method != "POST" || q.URL.Path != "/gateway/v1"+path || q.Header.Get("Authorization") != fmt.Sprintf("Bearer fake-inference-%d", id) || q.Header.Get("X-API-Key") != "" {
						t.Error("inference scope/credential crossover")
					}
					if fail.Load() {
						w.WriteHeader(401)
						fmt.Fprint(w, "mock-sensitive")
						return
					}
					c, _ := catalog()
					vals := make([]int, c.Questions[(n-1)%3].Count)
					rng := rand.New(rand.NewPCG(123, uint64(n)))
					for i := range vals {
						vals[i] = 1 + rng.IntN(355)
					}
					raw, _ := json.Marshal(vals)
					var body Fields
					json.NewDecoder(q.Body).Decode(&body)
					if proto == "responses" {
						if body["messages"] != nil || body["input"] == nil {
							t.Error("wrong protocol")
						}
						json.NewEncoder(w).Encode(mockResponse(string(raw), 100))
					} else {
						if body["messages"] == nil || body["input"] != nil {
							t.Error("wrong protocol")
						}
						json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": Fields{"content": string(raw)}, "finish_reason": "stop"}}})
					}
				}))
				defer s.Close()
				base := s.URL + "/gateway"
				b, marks := fixtureBook(t, base, kind, "v8")
				p := probeInput{Site: "demo", Confirm: true, PlainHTTP: true, Builtin: true, Model: "gpt-6.3-astra", Protocol: proto, Routes: []probeRoute{{marks[0], base + "/v1", "fake-inference-1"}, {marks[1], base, "fake-inference-2"}}}
				for _, bad := range []probeRoute{{marks[1], base, "fake-management"}, {marks[1], base, "fake-inference-1"}, {marks[1], s.URL + "/other", "x"}, {marks[1], "https://external.invalid", "x"}, {marks[0], base, "fake-inference-2"}, {"unknown", base, "x"}} {
					q := p
					q.Routes = []probeRoute{p.Routes[0], bad}
					b.handle("probeStart", q)
					if b.cancel != nil || calls.Load() != 0 {
						t.Fatal("invalid batch accepted")
					}
				}
				b.handle("probeStart", p)
				drainProbes(t, b)
				if calls.Load() != 6 || len(b.history) != 2 || b.history[0].Channel == b.history[1].Channel || b.history[1].Account != marks[1] || b.history[1].Bank.Samples != 3 {
					t.Fatal("batch mixup", b.message, b.history)
				}
				fail.Store(true)
				b.handle("probeStart", p)
				drainProbes(t, b)
				if calls.Load() != 7 || len(b.history) != 3 || !strings.Contains(b.history[2].Fault, "401") || !strings.Contains(b.history[2].Fault, "推理 Key") || b.history[2].Bank.Samples != 0 {
					t.Fatal("401 replay or insufficient guidance")
				}
			})
		}
	}
}
func TestProbePhaseTimeoutAndCancellation(t *testing.T) {
	for _, body := range []bool{false, true} {
		done := make(chan struct{})
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if body {
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
			}
			<-done
		}))
		c := probeClient()
		c.Timeout = 250 * time.Millisecond
		phase := "等待响应头"
		if body {
			phase = "读取响应体"
		}
		_, _, e := probeCall(context.Background(), c, probeInput{Endpoint: s.URL, Model: "test"}, "bank", "q", &modelReport{})
		close(done)
		s.Close()
		if e == nil || !strings.Contains(e.Error(), phase+"超时") {
			t.Fatal(e)
		}
	}
	started, release := make(chan bool, 2), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { started <- true; <-release }))
	defer s.Close()
	defer close(release)
	b, m := fixtureBook(t, s.URL, "sub", "")
	p := probeInput{Site: "demo", Model: "test", Confirm: true, PlainHTTP: true, Routes: []probeRoute{{m[0], s.URL, "fake-inference-1"}, {m[1], s.URL, "fake-inference-2"}}}
	b.handle("probeStart", p)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("did not start")
	}
	b.handle("probeCancel", probeInput{})
	drainProbes(t, b)
	if len(started) != 0 || len(b.history) != 1 || b.history[0].Fault != "已取消" {
		t.Fatal("late request after cancellation")
	}
}

// Reproduce the visible request counts, not a diagnosis of the user's gateway.
func TestBankInterruptedThenMissingBearer(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		n := calls.Add(1)
		if q.URL.Path != "/g/v1/chat/completions" {
			t.Error("wrong gateway")
		}
		if q.Header.Get("Authorization") == "" {
			w.WriteHeader(401)
			fmt.Fprint(w, "mock-sensitive")
			return
		}
		if q.Header.Get("Authorization") != "Bearer fake-inference" {
			t.Error("wrong auth")
		}
		if n == 2 {
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "cut")
			return
		}
		vals := make([]int, 218)
		rng := rand.New(rand.NewPCG(3, 9))
		for i := range vals {
			vals[i] = 1 + rng.IntN(355)
		}
		raw, _ := json.Marshal(vals)
		json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": Fields{"content": string(raw)}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 141, "completion_tokens": 456, "total_tokens": 597}})
	}))
	defer s.Close()
	b := openModelBook(t.TempDir())
	p := probeInput{Model: "gpt-6.3-astra", Protocol: "chat", Builtin: true, Secret: "fake-inference", Endpoint: s.URL + "/g", Confirm: true, PlainHTTP: true}
	b.handle("probeStart", p)
	drainProbes(t, b)
	if len(b.history) != 1 {
		t.Fatal(b.message)
	}
	r := b.history[0]
	if r.Requests != 2 || r.Bank.Samples != 1 || r.Input+r.Output != 597 || !strings.Contains(r.Fault, "读取响应体") || r.Bank.Candidate != "" {
		t.Fatal(r)
	}
	p.Secret = ""
	b.handle("probeStart", p)
	if b.cancel != nil || calls.Load() != 2 {
		t.Fatal("accidental unauthenticated re-run")
	}
	p.NoAuth = true
	for i := 0; i < 2; i++ {
		b.handle("probeStart", p)
		drainProbes(t, b)
		x := b.history[i+1]
		if x.Requests != 1 || x.Bank.Samples != 0 || x.Channel != r.Channel || !strings.Contains(x.Fault, "401") || !strings.Contains(x.Fault, "未发送认证") {
			t.Fatal(x)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("implicit retry")
	}
}

func TestCPAV8PinnedInferenceTest(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake-management" || r.Header.Get("X-API-Key") != "" {
			t.Error("management auth")
		}
		if r.Method == "GET" && r.URL.Path == "/p/v8/management/credentials" {
			fmt.Fprint(w, `{"files":[{"provider":"codex","name":"private-1","auth_index":"index-1","disabled":false,"chatgpt_account_id":"workspace-1"}]}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/p/v8/management/credentials/verify" {
			t.Error("unexpected endpoint")
		}
		var payload Fields
		json.NewDecoder(r.Body).Decode(&payload)
		if len(payload) != 2 || payload.str("auth_index") != "index-1" || payload.str("model") != "demo-model" {
			t.Error("invalid verify body")
		}
		switch posts.Add(1) {
		case 1:
			fmt.Fprint(w, `{"status":"ok","verified":true,"credential":{"name":"private-1","auth_index":"index-1","chatgpt_account_id":"workspace-1"}}`)
		case 2:
			fmt.Fprint(w, `{"status":"ok","verified":true,"credential":{"name":"private-1","auth_index":"index-2","chatgpt_account_id":"workspace-1"}}`)
		default:
			w.WriteHeader(401)
			fmt.Fprint(w, "mock-sensitive")
		}
	}))
	defer srv.Close()
	base := srv.URL + "/p"
	b, m := fixtureBook(t, base, "cpa", "v8")
	p := probeInput{Site: "demo", SelfTest: true, Verify: true, Confirm: true, PlainHTTP: true, Accounts: m[:1], Model: "demo-model"}
	for i := 0; i < 3; i++ {
		b.handle("probeStart", p)
		drainProbes(t, b)
	}
	if len(b.history) != 3 || b.history[0].SelfTest != "cpa-verify" || b.history[0].Fault != "" || b.history[1].Fault == "" || !strings.Contains(b.history[2].Fault, "401") || posts.Load() != 3 {
		t.Fatal("bad verification", b.history)
	}
	old, _ := fixtureBook(t, base, "cpa", "v0")
	old.handle("probeStart", p)
	if old.cancel != nil || posts.Load() != 3 {
		t.Fatal("unsupported v0 verification")
	}
}
