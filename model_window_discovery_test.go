package main

import (
	"context"
	"encoding/json"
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

func browseReply(t *testing.T, b *modelBook, action string, p probeInput) *windowDiscovery {
	t.Helper()
	b.handle(action, p)
	for b.browser.result == nil {
		select {
		case ev := <-b.events:
			b.receive(ev)
		case <-time.After(6 * time.Second):
			t.Fatal("browse timeout")
		}
	}
	r := b.browser.result
	if r.Seq != p.Browse.Seq || r.Site != p.Site {
		t.Fatal("stale request")
	}
	for _, secret := range []string{mockJWT, mockAdmin, "fake-password", "fake-challenge", "fake-refresh"} {
		if strings.Contains(b.script(), secret) {
			t.Fatal("secret leaked to bridge")
		}
	}
	return r
}
func TestWindowLoginAndDiscovery(t *testing.T) {
	g, b, _, in := newMockWindow(t, false)
	var logins, reads, allowed atomic.Int32
	var mode atomic.Value
	mode.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		fault := mode.Load().(string)
		path := q.URL.Path
		if strings.HasPrefix(path, "/api/v1/auth/") {
			logins.Add(1)
			var body Fields
			if q.Method != "POST" || q.Header.Get("X-API-Key") != "" || q.Header.Get("Authorization") != "" || json.NewDecoder(q.Body).Decode(&body) != nil {
				t.Error("login credentials mixed")
			}
			if path == "/api/v1/auth/login" {
				if body.str("email") != "user@example.invalid" || body.str("password") != "fake-password" {
					t.Error("login body")
				}
				switch fault {
				case "mfa":
					mockReply(out, Fields{"requires_2fa": true, "temp_token": "fake-challenge"})
					return
				case "captcha":
					http.Error(out, "fake-password", 403)
					return
				case "admin":
					mockReply(out, Fields{"user": Fields{"id": 5}, "access_token": mockAdmin})
					return
				}
			} else if path != "/api/v1/auth/login/2fa" || body.str("totp_code") != "123456" || body.str("temp_token") != "fake-challenge" || len(body) != 2 {
				t.Error("invalid 2FA request")
			}
			mockReply(out, Fields{"user": Fields{"id": 5}, "access_token": mockJWT, "refresh_token": "fake-refresh", "expires_in": 600})
			return
		}
		if q.Method != "GET" {
			t.Error("discovery wrote to server")
			return
		}
		reads.Add(1)
		switch path {
		case "/api/v1/admin/groups":
			if q.Header.Get("X-API-Key") != mockAdmin || q.Header.Get("Authorization") != "" {
				t.Error("wrong admin header")
			}
			if fault == "forbidden" {
				out.WriteHeader(403)
				return
			}
			group := Fields{"id": 9, "name": "OpenAI Pool", "platform": "openai", "status": "active", "account_count": 3, "model_routing_enabled": false, "fallback_group_id": nil, "fallback_group_id_on_invalid_request": nil}
			if fault == "missing" {
				delete(group, "fallback_group_id")
			}
			mockPage(out, []Fields{group, {"id": 3, "platform": "openai", "status": "active", "model_routing_enabled": true}, {"id": 8, "platform": "anthropic", "status": "active"}})
			return
		case "/api/v1/groups/available":
			allowed.Add(1)
			if q.Header.Get("Authorization") != "Bearer "+mockJWT || q.Header.Get("X-API-Key") != "" {
				t.Error("mixed bearer")
			}
			if fault == "unauthorized" {
				out.WriteHeader(401)
				return
			}
			if fault == "unbound" {
				mockReply(out, []Fields{})
				return
			}
		case "/api/v1/admin/groups/9/model-allowlist-candidates":
			if q.Header.Get("X-API-Key") != mockAdmin || q.Header.Get("Authorization") != "" {
				t.Error("wrong model credential")
			}
			if fault == "models" {
				out.WriteHeader(403)
				return
			}
			mockReply(out, Fields{"models": []string{mockModel, mockModel, "sk-never", "bad model"}})
			return
		}
		g.gateway(out, q)
	}))
	defer server.Close()
	t0 := b.sites()[in.Site]
	t0.site.Root = server.URL
	t0.site.HTTPConsent = httpScope(server.URL, subPlatform)
	dir := probeDirectory{in.Site: t0}
	b.directory.Store(&dir)
	p := probeInput{Site: in.Site, Browse: browseRequest{Seq: 5, Root: server.URL}}
	if r := browseReply(t, b, "windowBrowse", p); r.Problem == "" || reads.Load() != 0 {
		t.Fatal("no HTTP consent")
	}
	p.PlainHTTP = true
	r := browseReply(t, b, "windowBrowse", p)
	if r.Authorized || r.Group != 9 || len(r.Groups) != 1 || r.Groups[0].Name != "OpenAI Pool" || !slices.Equal(r.Models, []string{mockModel}) || r.Preview == nil || len(r.Preview.Members) != 2 || allowed.Load() != 0 || logins.Load() != 0 {
		t.Fatalf("bad automatic read %+v", r)
	}
	mode.Store("models")
	r = browseReply(t, b, "windowBrowse", p)
	if r.Preview == nil || r.ModelNote == "" || r.Problem != "" {
		t.Fatal("optional models blocked selection")
	}
	for _, fault := range []string{"missing", "forbidden"} {
		mode.Store(fault)
		if r = browseReply(t, b, "windowBrowse", p); r.Preview != nil || r.Problem == "" {
			t.Fatal("ignored denied or incomplete group")
		}
	}
	p.Browse.Email = "user@example.invalid"
	p.Browse.Password = "fake-password"
	p.Browse.Seq++
	for _, fault := range []string{"captcha", "admin"} {
		mode.Store(fault)
		if r = browseReply(t, b, "windowLogin", p); r.Authorized || r.Notice == "" || allowed.Load() != 0 {
			t.Fatal("bad login accepted")
		}
	}
	mode.Store("mfa")
	r = browseReply(t, b, "windowLogin", p)
	if !r.MFA || r.Authorized || allowed.Load() != 0 {
		t.Fatal("MFA bypass")
	}
	otp := p
	otp.Browse = browseRequest{Root: server.URL, Seq: 7, OTP: "123456"}
	r = browseReply(t, b, "windowOTP", otp)
	if !r.Authorized || r.Preview == nil || r.MFA {
		t.Fatalf("OTP failed %+v", r)
	}
	mode.Store("")
	n := logins.Load()
	r = browseReply(t, b, "windowBrowse", otp)
	if !r.Authorized || n != logins.Load() {
		t.Fatal("same-site session not reused")
	}
	in.Browse = browseRequest{Root: server.URL, Seq: r.Seq}
	in.Window.UserToken = ""
	in.Window.Scope = r.Preview.Scope
	in.Accounts = []string{r.Preview.Members[0].Mark}
	w, e := b.windowConn(in)
	if e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*probeInput){func(x *probeInput) { x.Browse.Seq++ }, func(x *probeInput) { x.Window.UserToken = mockJWT }, func(x *probeInput) { x.Window.Scope = "stale" }, func(x *probeInput) { x.Browse.Root += "/other" }} {
		x := in
		mutate(&x)
		if b.bindBrowse(&x, w) {
			t.Fatal("stale or injected session accepted")
		}
	}
	x := in
	if !b.bindBrowse(&x, w) || x.Window.UserToken != mockJWT || b.validateWindow(x, w) != nil {
		t.Fatal("authorized selection could not start")
	}
	pool, e := w.read(context.Background(), true, nil)
	if e != nil || x.Window.Scope != w.consent(pool) {
		t.Fatal("model binding")
	}
	x.Window.Engine = "public"
	x.Window.Address = officialAudit
	x.Window.Metadata = true
	if b.validateWindow(x, w) == nil {
		t.Fatal("metadata consent used for public launch")
	}
	mode.Store("unbound")
	if r = browseReply(t, b, "windowBrowse", otp); r.Problem == "" || r.Preview != nil {
		t.Fatal("unauthorized group available")
	}
	mode.Store("unauthorized")
	if r = browseReply(t, b, "windowBrowse", otp); r.Authorized || r.Preview == nil || r.Notice == "" {
		t.Fatal("401 should preserve read-only accounts")
	}
	mode.Store("")
	browseReply(t, b, "windowLogin", p)
	cred := b.browser.sessions[in.Site]
	cred.expires = time.Now().Add(-time.Second)
	b.browser.sessions[in.Site] = cred
	count := allowed.Load()
	if r = browseReply(t, b, "windowBrowse", otp); r.Authorized || allowed.Load() != count {
		t.Fatal("expired token reused")
	}
	browseReply(t, b, "windowLogin", p)
	b.handle("windowDismiss", probeInput{})
	if b.bindBrowse(&in, w) {
		t.Fatal("dismissed ticket accepted")
	}
	if r = browseReply(t, b, "windowForget", otp); r.Authorized || len(b.browser.sessions) != 0 {
		t.Fatal("session not cleared")
	}
	if g.issued != 0 || g.writes != 0 || g.infer != 0 || g.store.pending() {
		t.Fatal("discovery caused write")
	}
	filepath.Walk(filepath.Dir(b.path), func(path string, info os.FileInfo, e error) error {
		if e == nil && !info.IsDir() {
			raw, _ := os.ReadFile(path)
			for _, s := range []string{mockJWT, mockAdmin, "fake-password", "fake-refresh", "fake-challenge"} {
				if strings.Contains(string(raw), s) {
					t.Error("credential on disk")
				}
			}
		}
		return nil
	})
}
func TestWindowBrowseRaceAndCPA(t *testing.T) {
	g, b, w, in := newMockWindow(t, true)
	p := probeInput{Site: in.Site, PlainHTTP: true, Browse: browseRequest{Seq: 1, Root: w.Site.Root}}
	first := browseReply(t, b, "windowBrowse", p)
	if !slices.Contains(first.Models, mockModel) || first.Preview != nil {
		t.Fatal("CPA model list")
	}
	p.Browse.Seq++
	p.Model = mockModel
	b.handle("windowBrowse", p)
	late := <-b.events
	p.Browse.Seq++
	r := browseReply(t, b, "windowBrowse", p)
	b.receive(late)
	if b.browser.result != r || r.Preview == nil || len(r.Preview.Members) != 2 {
		t.Fatal("late CPA read installed")
	}
	in.Browse = p.Browse
	in.Window.Scope = r.Preview.Scope
	if !b.bindBrowse(&in, w) || b.validateWindow(in, w) != nil {
		t.Fatal("CPA compatibility")
	}
	p.Browse.Seq++
	b.handle("windowBrowse", p)
	late = <-b.events
	changed := b.sites()[p.Site]
	changed.site.Root += "/other"
	dir := probeDirectory{p.Site: changed}
	b.directory.Store(&dir)
	b.receive(late)
	if b.browser.result.Preview != nil || b.browser.result.Problem == "" || g.writes != 0 || g.infer != 0 {
		t.Fatal("changed origin reused")
	}
}

func TestWindowCandidateAllowlist(t *testing.T) {
	a := windowAllowlist{true, []string{"GPT-*-astra", "alpha"}}
	if got := a.candidates([]string{mockModel, "gpt-4", "alpha", "other"}); !slices.Equal(got, []string{mockModel, "alpha"}) {
		t.Fatal("group restriction")
	}
}
