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
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const mockAdmin = "private-administrator"
const mockJWT = "private-user-token"
const mockInference = "private-inference"
const mockModel = "gpt-6.3-astra"
const mockReportID = "0123456789abcdef0123456789abcdef"

type mockWindow struct {
	nativeReply                               func(http.ResponseWriter, Fields, int)
	batchHook                                 func(*http.Request, Fields)
	keyStates                                 []string
	t                                         *testing.T
	mu                                        sync.Mutex
	cpa                                       bool
	fault                                     string
	off                                       [6]bool
	revision, success                         [6]int
	writes, issued, deleted, infer, active, n int
	temp                                      Fields
	usage                                     []Fields
	store                                     windowStore
	root, engine                              *httptest.Server
	started                                   chan struct{}
	once                                      sync.Once
}

func newMockWindow(t *testing.T, cpa bool) (*mockWindow, *modelBook, windowConn, probeInput) {
	b := openModelBook(t.TempDir())
	g := &mockWindow{t: t, cpa: cpa, n: 3, store: recoveryStore(b.path), started: make(chan struct{})}
	g.off[3] = true
	g.root = httptest.NewServer(http.HandlerFunc(g.gateway))
	g.engine = httptest.NewServer(http.HandlerFunc(g.audit))
	t.Cleanup(g.root.Close)
	t.Cleanup(g.engine.Close)
	s := Site{ID: "mock", Root: g.root.URL, Platform: subPlatform, Manage: true, ManageRoute: true}
	o := windowOptions{Engine: "local", Preset: "fast", Limit: 20, Address: g.engine.URL, UserToken: mockJWT, Group: 9, Quota: 0.5, Drained: true, Billing: true}
	secret := ""
	if cpa {
		s.Platform = cpaPlatform
		o.UserToken = ""
		o.Group = 0
		secret = mockInference
	}
	s.HTTPConsent = httpScope(s.Root, s.Platform)
	d := probeDirectory{s.ID: {site: s, key: mockAdmin, version: "v8"}}
	b.directory.Store(&d)
	in := probeInput{Model: mockModel, Protocol: "responses", PlainHTTP: true, Site: "mock", Confirm: true, Secret: secret, Window: o}
	w, e := b.windowConn(in)
	if e != nil {
		t.Fatal(e)
	}
	w.User = o.UserToken
	pool, e := w.read(context.Background(), true, nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(pool.order()) != 2 {
		t.Fatal("wrong selectable set")
	}
	in.Accounts = pool.order()[:1]
	in.Window.Scope = w.consent(pool)
	return g, b, w, in
}
func mockReply(out http.ResponseWriter, v any) {
	json.NewEncoder(out).Encode(Fields{"code": 0, "data": v})
}
func mockPage(out http.ResponseWriter, list []Fields) {
	if list == nil {
		list = []Fields{}
	}
	mockReply(out, Fields{"total": len(list), "items": list, "page": 1, "pages": 1})
}
func (g *mockWindow) member(i int) Fields {
	rev := fmt.Sprint("r", g.revision[i])
	name := fmt.Sprint("private-account-", i)
	if g.cpa {
		state := "active"
		if g.off[i] {
			state = "disabled"
		}
		return Fields{"provider": "codex", "account_type": "oauth", "auth_index": fmt.Sprint("idx", i), "name": name, "disabled": g.off[i], "unavailable": false, "status": state, "chatgpt_account_id": fmt.Sprint("workspace", i), "success": g.success[i], "failed": 0, "updated_at": rev}
	}
	return Fields{"platform": "openai", "type": "oauth", "name": name, "id": i, "status": "active", "schedulable": !g.off[i], "updated_at": rev, "created_at": "2026-01-01T01:02:03Z", "group_ids": []int{9}, "current_concurrency": g.active}
}
func (g *mockWindow) gateway(out http.ResponseWriter, q *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	path := q.URL.Path
	bearer := q.Header.Get("Authorization")
	query := q.URL.Query()
	var body Fields
	if q.Method == "POST" || q.Method == "PATCH" || q.Method == "PUT" {
		json.NewDecoder(q.Body).Decode(&body)
	}
	if g.batchHook != nil {
		g.batchHook(q, body)
	}
	if strings.HasPrefix(path, "/v1/") {
		target := 0
		for i := 1; i <= g.n; i++ {
			if !g.off[i] {
				if target != 0 {
					g.t.Error("not exclusive")
				}
				target = i
			}
		}
		if target == 0 || target == 3 {
			g.t.Error("disabled account")
		}
		want := mockInference
		if !g.cpa {
			want = g.temp.str("key")
			if g.temp.str("status") != "active" {
				g.t.Error("sent request through disabled key")
			}
		}
		if bearer != "Bearer "+want || want == "" || q.Header.Get("X-API-Key") != "" || body.str("model") != mockModel || q.Method != "POST" {
			g.t.Error("inference credentials or model")
		}
		g.infer++
		g.success[target]++
		id := fmt.Sprint("tx-", g.infer)
		if g.fault == "mixed" {
			target = 3
		}
		if g.fault == "redirect" {
			out.Header().Set("Location", "/unexpected")
			out.WriteHeader(307)
			return
		}
		if g.cpa {
			if g.fault != "trace" {
				out.Header().Set("X-CPA-TRACE-ID", fmt.Sprintf("20261223010000-idx%d-%s", target, id))
			}
		} else {
			out.Header().Set("X-Client-Request-ID", id)
			g.usage = append(g.usage, Fields{"request_id": "client:" + id, "account_id": target, "api_key_id": 77, "group_id": 9, "model": mockModel, "inbound_endpoint": path, "actual_cost": .01})
		}
		if g.nativeReply != nil {
			g.nativeReply(out, body, g.infer)
			return
		}
		if path == "/v1/chat/completions" {
			json.NewEncoder(out).Encode(Fields{"choices": []Fields{{"message": Fields{"content": accountBankText(g.infer)}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}})
		} else {
			out.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(out, mockStream())
		}
		return
	}
	if g.cpa {
		if bearer != "Bearer "+mockAdmin {
			g.t.Error("CPA management credential")
		}
	} else if strings.HasPrefix(path, "/api/v1/admin/") {
		if q.Header.Get("X-API-Key") != mockAdmin || bearer != "" {
			g.t.Error("admin credential")
		}
	} else if bearer != "Bearer "+mockJWT || q.Header.Get("X-API-Key") != "" {
		g.t.Error("user credential")
	}
	if q.Method != "GET" && !g.store.pending() {
		g.t.Error("write before journal")
	}
	if g.fault == "offline" {
		out.WriteHeader(503)
		return
	}
	switch path {
	case "/v8/management/credentials", "/api/v1/admin/accounts":
		if !g.cpa && (query.Get("group") != "9" || query.Get("lite") != "1" || query.Has("type")) {
			g.t.Error("wrong member filter")
		}
		var rows []Fields
		for i := 1; i <= g.n; i++ {
			rows = append(rows, g.member(i))
		}
		if g.writes%2 == 1 {
			slices.Reverse(rows)
		}
		if g.cpa {
			json.NewEncoder(out).Encode(Fields{"files": rows})
		} else {
			mockPage(out, rows)
		}
	case "/v8/management/credentials/models":
		json.NewEncoder(out).Encode(Fields{"models": []Fields{{"id": mockModel}}})
	case "/v8/management/observability/requests/in-flight":
		json.NewEncoder(out).Encode(Fields{"in_flight": g.active, "by_provider": Fields{}})
	case "/api/v1/admin/groups":
		mockPage(out, []Fields{{"id": 9, "account_count": g.n, "status": "active", "platform": "openai", "model_routing_enabled": g.fault == "fallback", "fallback_group_id": nil, "fallback_group_id_on_invalid_request": nil}})
	case "/api/v1/groups/available":
		if g.fault == "denied" {
			out.WriteHeader(403)
			return
		}
		mockReply(out, []Fields{{"id": 9, "platform": "openai", "status": "active"}})
	case "/api/v1/admin/usage":
		var matches []Fields
		for _, v := range g.usage {
			if query.Get("api_key_id") == "77" || query.Get("request_id") == v.str("request_id") {
				matches = append(matches, v)
			}
		}
		mockPage(out, matches)
	case "/api/v1/keys":
		if q.Method == "GET" {
			if g.temp != nil && query.Get("search") == g.temp.str("name") {
				mockPage(out, []Fields{g.temp})
			} else {
				mockPage(out, nil)
			}
			return
		}
		if g.temp != nil || body.str("expires_in_days") != "1" || body.str("group_id") != "9" || (body.str("quota") != "0.5" && body.str("quota") != "5") {
			g.t.Error("lease setup")
		}
		g.issued++
		g.usage = nil
		g.temp = Fields{"id": 77, "user_id": 88, "name": body.str("name"), "key": body.str("custom_key"), "group_id": 9, "quota": body["quota"], "quota_used": 0, "status": "active", "expires_at": time.Now().Add(24 * time.Hour)}
		mockReply(out, g.temp)
	case "/api/v1/keys/77":
		if g.temp == nil {
			if q.Method != "GET" {
				g.t.Error("touched missing key")
			}
			out.WriteHeader(404)
			return
		}
		if q.Method == "PUT" {
			if next := body.str("status"); next != "" {
				if len(body) != 1 || (next != "active" && next != "inactive") || g.temp.str("status") == next {
					g.t.Error("bad batch key transition")
				}
				g.keyStates = append(g.keyStates, next)
				if g.fault == "statusDenied" {
					out.WriteHeader(403)
					return
				}
				if g.fault != "statusIgnored" {
					g.temp["status"] = next
				}
			} else {
				g.temp["expires_at"] = body.str("expires_at")
			}
			if g.fault == "quota" {
				g.temp["quota"] = 0
			}
		}
		if q.Method == "DELETE" {
			if g.fault == "delete" {
				out.WriteHeader(403)
				return
			}
			g.deleted++
			g.temp = nil
			mockReply(out, Fields{"message": "ok"})
			return
		}
		mockReply(out, g.temp)
	default:
		var id int
		off := false
		if g.cpa && path == "/v8/management/credentials/status" && q.Method == "PATCH" {
			fmt.Sscanf(body.str("auth_index"), "idx%d", &id)
			off = body.flag("disabled")
			if body.str("name") != fmt.Sprint("private-account-", id) || len(body) != 3 {
				g.t.Error("wrong patch")
			}
		} else if !g.cpa && strings.HasSuffix(path, "/schedulable") && q.Method == "POST" {
			fmt.Sscanf(path, "/api/v1/admin/accounts/%d/schedulable", &id)
			off = !body.flag("schedulable")
			if len(body) != 1 {
				g.t.Error("non-minimal update")
			}
		}
		if id < 1 || id > g.n || id == 3 || g.off[id] == off {
			g.t.Errorf("unexpected update: %s %s", q.Method, path)
			out.WriteHeader(404)
			return
		}
		if g.fault == "write" {
			out.WriteHeader(403)
			return
		}
		g.off[id] = off
		g.revision[id]++
		g.writes++
		if g.cpa {
			json.NewEncoder(out).Encode(Fields{"status": "ok", "disabled": off})
		} else {
			mockReply(out, g.member(id))
		}
	}
}
func (g *mockWindow) audit(out http.ResponseWriter, q *http.Request) {
	if q.Header.Get("Authorization") != "" || q.Header.Get("X-API-Key") != "" {
		g.t.Error("management reached audit")
	}
	path := "/api/v1/audits/" + mockReportID
	reply := Fields{"id": mockReportID, "report_id": mockReportID, "report_url": "/history?id=" + mockReportID, "poll_url": path, "status": "queued"}
	switch q.URL.Path {
	case "/api/v1":
		json.NewEncoder(out).Encode(Fields{"name": "chanshui", "version": "v1", "presets": []string{"fast", "deep"}, "sections": auditSections, "rate_limit": Fields{"limit": 1, "window_seconds": 60}})
	case "/api/v1/audits":
		var b Fields
		json.NewDecoder(q.Body).Decode(&b)
		if b.str("model") != mockModel || b.str("protocol") != "openai" || !strings.HasPrefix(b.str("base_url"), "http://127.0.0.1:") || !strings.HasPrefix(b.str("api_key"), "sk-qp-") {
			g.t.Error("audit received wrong capability")
		}
		g.once.Do(func() { close(g.started) })
		if g.fault == "wait" {
			out.WriteHeader(202)
			json.NewEncoder(out).Encode(reply)
			return
		}
		if g.fault == "rate" {
			out.WriteHeader(429)
			return
		}
		req, _ := http.NewRequest("POST", b.str("base_url")+"/v1/responses", strings.NewReader(`{"model":"gpt-6.3-astra","max_output_tokens":36,"stream":true,"input":"mock"}`))
		req.Header.Set("Authorization", "Bearer "+b.str("api_key"))
		res, e := probeClient().Do(req)
		if e == nil {
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if bytes.Contains(raw, []byte(mockInference)) {
				g.t.Error("credential relayed")
			}
		}
		out.WriteHeader(202)
		json.NewEncoder(out).Encode(reply)
	case path:
		reply["status"] = "done"
		reply["model"] = mockModel
		reply["probes"] = []Fields{{"status": "done"}}
		reply["verdict"] = Fields{"usage": Fields{"requests": 1, "input_tokens": 11, "output_tokens": 2}, "total": Fields{"mode": "channel", "score": 83, "max": 100, "parts": []Fields{{"key": "tools", "applicable": true, "known": true, "points": 1, "max_points": 1}}}, "raw": "never-persist-this"}
		json.NewEncoder(out).Encode(reply)
	default:
		g.t.Error("unexpected audit path")
		out.WriteHeader(404)
	}
}
func noGuard() (func(), error) { return func() {}, nil }
func testRound(ctx context.Context, b *modelBook, w windowConn, in probeInput) ([]modelReport, error) {
	b.events = make(chan probeEvent, 128)
	e := b.windowBatch(ctx, recoveryStore(b.path), w, in, noGuard)
	for len(b.events) > 0 {
		b.receive(<-b.events)
	}
	return b.history, e
}
func TestWindowEndToEnd(t *testing.T) {
	for _, cpa := range []bool{false, true} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprint(cpa, "-", native), func(t *testing.T) {
				g, b, w, in := newMockWindow(t, cpa)
				if native {
					in.Window.Engine = "native"
					in.Window.Limit = 3
					in.Protocol = "chat"
					pool, _ := w.read(context.Background(), true, nil)
					in.Accounts = pool.order()
				}
				if e := b.validateWindow(in, w); e != nil {
					t.Fatal(e)
				}
				list, e := testRound(context.Background(), b, w, in)
				if e != nil {
					t.Fatal(e)
				}
				if len(list) != len(in.Accounts) {
					t.Fatal("reports")
				}
				for i, r := range list {
					if r.Fault != "" || !r.coherent() || r.Target != in.Accounts[i] || r.Account != r.Target || !native && (r.Audit == nil || r.Audit.Score != 83) || native && (r.Bank == nil || r.Bank.Samples != 3) {
						t.Fatalf("bad result %s %v", r.Fault, r.Audit)
					}
				}
				if g.store.pending() || g.writes != 2*len(list) || g.off[1] || g.off[2] || !g.off[3] || g.temp != nil || !cpa && (g.deleted != 1 || g.issued != 1) {
					t.Fatal("restoration or Key mismatch")
				}
				for _, s := range []string{mockAdmin, mockJWT, mockInference, "private-account", "never-persist-this", "tx-", "sk-qp-", mockReportID} {
					if strings.Contains(b.script(), s) {
						t.Fatal("sensitive history")
					}
				}
			})
		}
	}
}
func TestWindowStopsAndRestores(t *testing.T) {
	for _, fault := range []string{"mixed", "trace", "redirect", "write", "denied", "quota", "fallback", "rate", "wait", "delete"} {
		t.Run(fault, func(t *testing.T) {
			g, b, w, in := newMockWindow(t, fault == "trace" || fault == "redirect")
			g.fault = fault
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if fault == "wait" {
				go func() {
					select {
					case <-ctx.Done():
					case <-g.started:
						cancel()
					}
				}()
			}
			list, e := testRound(ctx, b, w, in)
			if e == nil || g.off[1] || g.off[2] || !g.off[3] {
				t.Fatalf("not stopped/restored: %v", e)
			}
			for _, r := range list {
				if r.Fault == "" || r.Account != "" || r.Audit != nil && r.Audit.Max != 0 {
					t.Fatal("untrusted rating")
				}
			}
			if fault == "delete" {
				if !g.store.pending() {
					t.Fatal("lost cleanup")
				}
				g.mu.Lock()
				g.fault = ""
				g.mu.Unlock()
				if g.store.recover() != nil {
					t.Fatal("emergency recovery")
				}
			}
			if g.store.pending() || g.temp != nil {
				t.Fatalf("pending %v", e)
			}
			if (fault == "denied" || fault == "quota" || fault == "fallback") && g.writes != 0 {
				t.Fatal("wrote before permission check")
			}
		})
	}
}
func TestWindowRecoveryConflictAndLock(t *testing.T) {
	for _, cpa := range []bool{false, true} {
		g, _, w, in := newMockWindow(t, cpa)
		s := g.store
		unlock, e := s.lock()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.lock(); !errors.Is(e, errLocked) {
			t.Fatal("missing mutex")
		}
		pool, _ := w.read(context.Background(), true, nil)
		p := &recoveryPlan{Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
		if s.save(p) != nil || p.isolate(context.Background(), s) != nil {
			t.Fatal("isolation")
		}
		raw, _ := os.ReadFile(s.pathName())
		if bytes.Contains(raw, []byte(mockAdmin)) || bytes.Contains(raw, []byte(mockJWT)) || bytes.Contains(raw, []byte("private-account")) {
			t.Fatal("plaintext snapshot")
		}
		unlock()
		g.mu.Lock()
		g.fault = "offline"
		g.mu.Unlock()
		if s.recover() == nil || !s.pending() {
			t.Fatal("lost crash recovery")
		}
		g.mu.Lock()
		g.fault = ""
		var changed int
		for i := 1; i <= 2; i++ {
			if g.off[i] {
				changed = i
				g.revision[i]++
			}
		}
		g.mu.Unlock()
		if s.recover() == nil || !s.pending() || !g.off[changed] {
			t.Fatal("overwrote administrator")
		}
		g.mu.Lock()
		g.off[changed] = false
		g.mu.Unlock()
		if s.recover() != nil || s.pending() {
			t.Fatal("manual reconciliation failed")
		}
	}
}
func TestWindowScopeAndNetwork(t *testing.T) {
	g, b, w, in := newMockWindow(t, true)
	for _, n := range []int{4, 2, 3} {
		g.mu.Lock()
		g.n = n
		g.active = 0
		if n == 3 {
			g.active = 1
		}
		g.mu.Unlock()
		_, e := testRound(context.Background(), b, w, in)
		if e == nil || g.writes > 0 {
			t.Fatal("scope changed")
		}
	}
	for _, a := range []string{"127.0.0.1", "10.0.0.1", "::1", "::ffff:192.168.1.2", "100.64.0.1", "203.0.113.8", "2001:db8::2"} {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Fatal(a)
		}
	}
	in.Window.Engine = "public"
	in.Window.Address = officialAudit
	in.Window.Transfer = true
	if b.validateWindow(in, w) == nil {
		t.Fatal("public CPA")
	}
	in.Window.Engine = "local"
	if _, e := auditBase(in.Window); e == nil {
		t.Fatal("silent public fallback")
	}
	in.Window.Address = g.engine.URL
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"tools"}
	if e := auditPing(context.Background(), in.Window); e != nil {
		t.Fatal(e)
	}
	s := g.store
	if s.checkDirectory(true) != nil {
		t.Fatal("dir")
	}
	if e := s.throttle(context.Background(), g.engine.URL, true, nil); e != nil {
		t.Fatal(e)
	}
	if s.throttle(context.Background(), g.engine.URL, true, nil) == nil {
		t.Fatal("unlimited submit")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s.throttle(ctx, g.engine.URL, false, func(string) {}) == nil {
		t.Fatal("limit not cancellable")
	}
	if strings.Contains(windowPrompt(), g.engine.URL) {
		t.Fatal("prompt leaks")
	}
}
func TestWindowRelayBoundary(t *testing.T) {
	g, b, w, in := newMockWindow(t, true)
	pool, _ := w.read(context.Background(), true, nil)
	p := &recoveryPlan{Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}}
	s := g.store
	if s.checkDirectory(true) != nil || s.save(p) != nil || p.isolate(context.Background(), s) != nil {
		t.Fatal("setup")
	}
	in.Window.Limit = 1
	r, e := newRelay(context.Background(), p, in, mockInference, &b.receipts)
	if e != nil {
		t.Fatal(e)
	}
	defer r.close()
	for i, tc := range []struct {
		path, key, model string
		code             int
	}{{"/v8/management/credentials", r.capability, mockModel, 403}, {r.path, "other", mockModel, 403}, {r.path, r.capability, "other", 400}, {r.path + "?x=1", r.capability, mockModel, 403}, {r.path, r.capability, mockModel, 200}, {r.path, r.capability, mockModel, 429}} {
		req, _ := http.NewRequest("POST", r.base+tc.path, strings.NewReader(`{"max_output_tokens":12,"model":`+strconv.Quote(tc.model)+`}`))
		req.Header.Set("Authorization", "Bearer "+tc.key)
		res, e := probeClient().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.code {
			t.Fatal(i, res.StatusCode)
		}
	}
	if g.infer != 1 {
		t.Fatal("cap bypass")
	}
	if e = s.recover(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(s.dir, "pending.v1")); !os.IsNotExist(e) {
		t.Fatal("journal not retired")
	}
}

func TestWindowGuardProcess(t *testing.T) {
	if os.Getenv("QP_SYNTHETIC_GUARD") == "1" {
		windowGuard(supportDirectory(os.Getenv("HOME")))
		return
	}
	g, _, w, in := newMockWindow(t, true)
	home := t.TempDir()
	store := recoveryStore(filepath.Join(supportDirectory(home), "ModelChecks", "history.json"))
	g.store = store
	unlock, e := store.lock()
	if e != nil {
		t.Fatal(e)
	}
	pool, _ := w.read(context.Background(), true, nil)
	p := &recoveryPlan{Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
	if store.save(p) != nil || p.isolate(context.Background(), store) != nil {
		unlock()
		t.Fatal("preparing synthetic crash")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowGuardProcess$")
	cmd.Env = []string{"QP_SYNTHETIC_GUARD=1", "HOME=" + home, "CFFIXED_USER_HOME=" + home, "PATH=/usr/bin:/bin"}
	inPipe, _ := cmd.StdinPipe()
	outPipe, _ := cmd.StdoutPipe()
	if e := cmd.Start(); e != nil {
		unlock()
		t.Fatal(e)
	}
	var ready [1]byte
	if _, e = io.ReadFull(outPipe, ready[:]); e != nil || ready[0] != 1 {
		unlock()
		t.Fatal("guard handshake")
	}
	unlock()
	inPipe.Close()
	if cmd.Wait() != nil || store.pending() {
		t.Fatal("independent guard did not recover")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.off[1] || g.off[2] || !g.off[3] {
		t.Fatal("wrong crash restoration")
	}
}
func TestWindowRefusesUnownedKey(t *testing.T) {
	g, _, w, in := newMockWindow(t, false)
	s := g.store
	pool, _ := w.read(context.Background(), true, nil)
	p := &recoveryPlan{Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
	if s.checkDirectory(true) != nil || s.save(p) != nil {
		t.Fatal("store")
	}
	if _, e := p.lease(context.Background(), s, .5); e != nil {
		t.Fatal(e)
	}
	g.mu.Lock()
	secret := g.temp.str("key")
	g.temp["key"] = "existing-user-key"
	g.mu.Unlock()
	if s.recover() == nil || !s.pending() || g.deleted != 0 {
		t.Fatal("deleted unrelated key")
	}
	g.mu.Lock()
	g.temp["key"] = secret
	g.mu.Unlock()
	if e := s.recover(); e != nil {
		t.Fatal(e)
	}
}
func TestWindowValidateConsentAndPreview(t *testing.T) {
	g, b, w, in := newMockWindow(t, false)
	pool, _ := w.read(context.Background(), true, nil)
	v, e := g.store.preview(w, pool)
	if e != nil || len(v.Members) != 2 || v.Skipped != 1 {
		t.Fatal("preview")
	}
	g.mu.Lock()
	g.n++
	g.mu.Unlock()
	live, _ := w.read(context.Background(), true, nil)
	v, e = g.store.preview(w, live)
	if e != nil || v.Scope == in.Window.Scope || len(v.Members) != 3 {
		t.Fatal("missing addition")
	}
	for _, m := range v.Members {
		if m.New != (m.Name == "private-account-4") {
			t.Fatal("mark not stable")
		}
	}
	for _, change := range []func(*probeInput){func(q *probeInput) { q.Window.Drained = false }, func(q *probeInput) { q.Confirm = false }, func(q *probeInput) { q.Window.Billing = false }, func(q *probeInput) { q.Window.Quota = 0 }, func(q *probeInput) { q.Window.UserToken = mockAdmin }, func(q *probeInput) { q.Window.Engine = "public"; q.Window.Address = officialAudit }, func(q *probeInput) { q.Window.Limit = 101 }} {
		q := in
		change(&q)
		if b.validateWindow(q, w) == nil {
			t.Fatal("invalid consent")
		}
	}
	for _, address := range []string{"http://127.0.0.1:1/#x", "https://10.0.0.1:443", "http://example.invalid:3", "https://user:pw@127.0.0.1:1", "https://127.0.0.1:1?q=1"} {
		if _, e := auditBase(windowOptions{Engine: "local", Address: address}); e == nil {
			t.Fatal("invalid local endpoint")
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Nanosecond)
	defer stop()
	<-ctx.Done()
	if _, e := testRound(ctx, b, w, in); e == nil || g.writes != 0 {
		t.Fatal("timeout allowed writes")
	}
}
func TestWindowAuditNoRedirectOrLog(t *testing.T) {
	var redirected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1" {
			redirected.Store(true)
		}
		w.Header().Set("Location", "/other")
		w.WriteHeader(307)
		fmt.Fprint(w, mockAdmin)
	}))
	defer server.Close()
	e := auditPing(context.Background(), windowOptions{Engine: "local", Address: server.URL})
	if e == nil || strings.Contains(e.Error(), mockAdmin) || redirected.Load() {
		t.Fatal("redirect or body exposed")
	}
	var out = httptest.NewRecorder()
	e = relayStream(out, io.MultiReader(strings.NewReader("text-private-"), strings.NewReader("inference")), mockInference)
	if e == nil || strings.Contains(out.Body.String(), mockInference) {
		t.Fatal("reflected key")
	}
}
