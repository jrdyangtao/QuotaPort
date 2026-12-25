package cpaguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const admin = "admin-synthetic-0123456789"
const upstreamKey = "upstream-synthetic-0123456789"
const origin = "https://site.example/tenant"
const valid = `{"model":"gpt-test","input":[{"role":"user","content":"fixture"}],"max_output_tokens":200}`
const path = Prefix + "/v1/responses"

type fixture struct {
	h     *Server
	key   string
	calls atomic.Int32
	scope Scope
}

func setup(t *testing.T, limit int, life time.Duration) *fixture {
	f := &fixture{key: "sk-qp-" + Random()}
	f.scope = Scope{ID: Random(), Digest: Digest(f.key), Protocol: "responses", Model: "gpt-test", Index: "idx", Limit: limit, Expires: time.Now().Add(life).Unix()}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Injected") != "" || r.Header.Get("Cookie") != "" {
			t.Error("forwarded headers")
		}
		if r.Method == "GET" && r.URL.Path == "/v8/management/observability/requests/in-flight" && r.Header.Get("Authorization") == "Bearer "+admin {
			io.WriteString(w, `{"in_flight":0,"by_provider":{}}`)
			return
		}
		if r.Method == "GET" && r.URL.Path == credentials && r.Header.Get("Authorization") == "Bearer "+admin {
			io.WriteString(w, `{"files":[{"auth_index":"idx","name":"one","provider":"codex","status":"active","disabled":false}]}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+upstreamKey {
			t.Error("unexpected upstream")
			w.WriteHeader(403)
			return
		}
		n := f.calls.Add(1)
		w.Header().Set("X-CPA-TRACE-ID", fmt.Sprintf("20261221124200-idx-r%d", n))
		w.Header().Set("X-Upstream-Key", upstreamKey)
		io.WriteString(w, `{"message":"ok"}`)
	}))
	t.Cleanup(up.Close)
	var e error
	f.h, e = New(origin, strings.TrimPrefix(up.URL, "http://"), admin, upstreamKey)
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) send(cmd Command) (State, int) {
	b, _ := json.Marshal(cmd)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest("POST", Control, bytes.NewReader(b)))
	var st State
	json.Unmarshal(rec.Body.Bytes(), &st)
	return st, rec.Code
}
func (f *fixture) command(action, cas string) Command {
	cmd := Command{Site: origin, Action: action, Scope: f.scope, Nonce: Random(), At: time.Now().Unix(), CAS: cas}
	cmd.Sign(admin)
	return cmd
}
func (f *fixture) step(t *testing.T, action, cas string) State {
	cmd := f.command(action, cas)
	st, code := f.send(cmd)
	if code != 200 || !st.Valid(admin, cmd.Nonce) || st.Valid(admin, "other") {
		t.Fatalf("%s: %d", action, code)
	}
	return st
}
func (f *fixture) start(t *testing.T) State {
	idle := f.step(t, "status", "")
	reserved := f.step(t, "reserve", idle.CAS)
	return f.step(t, "activate", reserved.CAS)
}
func (f *fixture) post(t *testing.T, path, key, body string) int {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Cookie", "a=b")
	req.Header.Set("X-Injected", "1")
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Upstream-Key") != "" || rec.Header().Get("X-CPA-TRACE-ID") != "" || strings.Contains(rec.Body.String(), upstreamKey) {
		t.Error("credential or trace leak")
	}
	return rec.Code
}
func TestHardExpiryNoMac(t *testing.T) {
	f := setup(t, 3, 2*time.Second)
	f.start(t)
	if f.post(t, path, f.key, valid) != 200 {
		t.Fatal("valid grant")
	}
	// No revocation or client heartbeat. The server itself cancels and rejects.
	select {
	case <-f.h.lease.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("deadline not enforced")
	}
	if f.post(t, path, f.key, valid) != 403 || f.calls.Load() != 1 {
		t.Fatal("expired grant")
	}
}
func TestExclusiveCASAndReplay(t *testing.T) {
	f := setup(t, 2, time.Minute)
	idle := f.step(t, "status", "")
	c := f.command("reserve", idle.CAS)
	bad := c
	bad.Scope.Limit = 100
	if _, code := f.send(bad); code != 403 {
		t.Fatal("tampered control")
	}
	other := c
	other.Scope.ID = Random()
	other.Sign(admin)
	st, code := f.send(c)
	if code != 200 {
		t.Fatal(code)
	}
	for _, cmd := range []Command{other, c, f.command("close", idle.CAS)} {
		if _, code = f.send(cmd); code != 409 {
			t.Fatal("stale CAS")
		}
	}
	late := f.command("activate", st.CAS)
	revoked := f.step(t, "revoke", st.CAS)
	if _, code = f.send(late); code != 409 {
		t.Fatal("late activation")
	}
	f.step(t, "close", revoked.CAS)
	if _, code = f.send(c); code != 409 {
		t.Fatal("replayed reserve")
	}
	if f.post(t, path, f.key, valid) != 403 {
		t.Fatal("revoked key usable")
	}
}
func TestRequestLimits(t *testing.T) {
	f := setup(t, 3, time.Minute)
	f.start(t)
	for _, p := range []string{Prefix + "/v1/chat/completions", Prefix + "/v8/management/credentials", path + "?key=abc", path + "/", Control} {
		if f.post(t, p, f.key, valid) == 200 {
			t.Fatal("path")
		}
	}
	for _, key := range []string{upstreamKey, admin, "sk-qp-guess"} {
		if f.post(t, path, key, valid) == 200 {
			t.Fatal("bad auth")
		}
	}
	for _, extra := range []string{`"model":"other"`, `"backGround":true`, `"max_tokens":2`, `"MODEL":"gpt-test"`, `"store":true`, `"n":2`, `"tools":[{"type":"web_search"}]`, `"webhook_url":"https://example.org"`} {
		if f.post(t, path, f.key, strings.TrimSuffix(valid, "}")+","+extra+"}") == 200 {
			t.Fatal("unsafe fields")
		}
	}
	for _, b := range []string{strings.Replace(valid, "200", "32769", 1), strings.Replace(valid, "gpt-test", "other", 1), strings.Replace(valid, `"fixture"`, `[{"type":"input_image","image_url":"https://example.org"}]`, 1)} {
		if f.post(t, path, f.key, b) == 200 {
			t.Fatal("unsafe body")
		}
	}
	if f.calls.Load() != 0 {
		t.Fatal("admitted invalid request")
	}
	var wg sync.WaitGroup
	var ok atomic.Int32
	for range 20 {
		wg.Go(func() {
			if f.post(t, path, f.key, valid) == 200 {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	st := f.step(t, "status", "")
	if st.Used != 3 || st.InFlight != 0 || len(st.Traces) != 3 || ok.Load() != 3 || f.calls.Load() != 3 {
		t.Fatal("concurrent cap")
	}
}
func TestStrictLimitsAndChat(t *testing.T) {
	for _, life := range []time.Duration{-time.Minute, TTL + time.Minute} {
		f := setup(t, 1, life)
		if _, code := f.send(f.command("reserve", f.step(t, "status", "").CAS)); code != 409 {
			t.Fatal("unbounded TTL")
		}
	}
	if inferenceBody([]byte(`{"model":"m","messages":[{"role":"user","content":"hello"}],"max_tokens":10,"stream":true,"tools":[{"type":"function","function":{"name":"hello"}}]}`), Scope{Model: "m", Protocol: "chat"}) == nil {
		t.Fatal("compatible chat")
	}
	if _, e := New(origin, "10.0.0.1:8317", admin, upstreamKey); e == nil {
		t.Fatal("non-loopback upstream")
	}
}
