package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// No OS item operations. Go test never installs the production login store.
type memoryLogins struct {
	entries                  map[string]siteLogin
	deny                     string
	writes, reads, lookups   int
	beforeRead, beforeRemove func()
}

func (m *memoryLogins) account(s string) (string, error) {
	m.lookups++
	if m.deny == "metadata" {
		return "", errLoginStore
	}
	return m.entries[s].email, nil
}
func (m *memoryLogins) load(s string) (siteLogin, error) {
	m.reads++
	if m.beforeRead != nil {
		m.beforeRead()
	}
	if m.deny == "read" {
		return siteLogin{}, errors.New(m.entries[s].password)
	}
	return m.entries[s], nil
}
func (m *memoryLogins) save(s string, l siteLogin) error {
	if m.deny == "save" {
		return errors.New(l.password)
	}
	m.writes++
	m.entries[s] = l
	return nil
}
func (m *memoryLogins) remove(s string) error {
	if m.beforeRemove != nil {
		m.beforeRemove()
	}
	if m.deny == "remove" {
		return errors.New(m.entries[s].password)
	}
	delete(m.entries, s)
	return nil
}

type loginFixture struct {
	t                      *testing.T
	b                      *modelBook
	store                  *memoryLogins
	root, scope, challenge string
	seq                    int64
	auth, otp, redirect    atomic.Int32
	mode, received         atomic.Value
}

func loginTest(t *testing.T) *loginFixture {
	g, b, _, _ := newMockWindow(t, false)
	f := &loginFixture{t: t, b: b, store: &memoryLogins{entries: map[string]siteLogin{}}, challenge: rand.Text()}
	f.mode.Store("")
	b.browser.logins = f.store
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.redirect.Add(1); w.WriteHeader(403) }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/tenant"
		if !strings.HasPrefix(r.URL.Path, prefix+"/") {
			t.Error("wrong login prefix")
			w.WriteHeader(403)
			return
		}
		r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
		mode := f.mode.Load().(string)
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			var body Fields
			if r.Method != "POST" || r.Header.Get("Authorization") != "" || r.Header.Get("X-API-Key") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 {
				t.Error("mixed login request")
			}
			switch r.URL.Path {
			case "/api/v1/auth/login":
				f.auth.Add(1)
				f.received.Store(siteLogin{body.str("email"), body.str("password")})
				switch mode {
				case "deny":
					http.Error(w, body.str("password"), 401)
					return
				case "reflect":
					mockReply(w, Fields{"access_token": body.str("password"), "user": Fields{"id": 2}})
					return
				case "redirect":
					http.Redirect(w, r, other.URL, 307)
					return
				case "mfa":
					mockReply(w, Fields{"requires_2fa": true, "temp_token": f.challenge})
					return
				}
			case "/api/v1/auth/login/2fa":
				f.otp.Add(1)
				if body.str("temp_token") != f.challenge || body.str("totp_code") != "123456" || mode != "mfa" {
					w.WriteHeader(403)
					return
				}
			default:
				t.Error("unexpected auth path")
				w.WriteHeader(404)
				return
			}
			mockReply(w, Fields{"access_token": mockJWT, "user": Fields{"id": 88}, "expires_in": 600})
			return
		}
		if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			t.Error("login made a mutation or inference request")
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/api/v1/groups/available" && mode == "expired" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/v1/admin/groups/9/model-allowlist-candidates" {
			names := []string{mockModel}
			if mode == "echo" || mode == "mfa" && f.otp.Load() == 3 {
				names = append(names, f.received.Load().(siteLogin).password)
			}
			mockReply(w, Fields{"models": names})
			return
		}
		g.gateway(w, r)
	}))
	t.Cleanup(srv.Close)
	f.root = srv.URL + "/tenant"
	f.point("mock", f.root)
	f.scope = loginScope(b.sites()["mock"].site)
	t.Cleanup(func() {
		if g.infer != 0 || g.issued != 0 || g.writes != 0 || g.store.pending() {
			t.Error("login changed management or inference state")
		}
	})
	return f
}
func (f *loginFixture) point(id, root string) {
	s := Site{ID: id, Platform: subPlatform, Root: root, ManageRoute: true, HTTPConsent: httpScope(root, subPlatform)}
	d := probeDirectory{id: {site: s, key: mockAdmin, version: "v8"}}
	f.b.directory.Store(&d)
}
func (f *loginFixture) input(q browseRequest) probeInput {
	f.seq++
	q.Previous = f.seq - 1
	q.Seq = f.seq
	q.Root = f.root
	return probeInput{Site: "mock", PlainHTTP: true, Browse: q}
}
func (f *loginFixture) do(action string, q browseRequest) *windowDiscovery {
	f.t.Helper()
	r := browseReply(f.t, f.b, action, f.input(q))
	f.private(q.Password, q.OTP, f.challenge)
	return r
}
func (f *loginFixture) private(secrets ...string) {
	f.t.Helper()
	check := func(text string) {
		for _, v := range secrets {
			if v != "" && strings.Contains(text, v) {
				f.t.Fatal("secret in bridge or app files")
			}
		}
	}
	check(f.b.script())
	e := filepath.WalkDir(filepath.Dir(filepath.Dir(f.b.path)), func(path string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if entry.Type().IsRegular() {
			raw, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			check(string(raw))
		}
		return nil
	})
	if e != nil {
		f.t.Fatal("privacy scan failed")
	}
}
func (f *loginFixture) restart() {
	old := f.b
	f.b = openModelBook(filepath.Dir(filepath.Dir(old.path)))
	f.b.browser.logins = f.store
	f.b.directory.Store(old.directory.Load())
}
func TestLoginRememberRestartForget(t *testing.T) {
	f := loginTest(t)
	s := f.store
	manual := browseRequest{Email: "first@example.invalid", Password: rand.Text()}
	if !f.do("windowLogin", manual).Authorized || len(s.entries) > 0 {
		t.Fatal("not opt-in")
	}
	manual.Remember = true
	if r := f.do("windowLogin", manual); !r.Authorized || r.Remembered != manual.Email || s.writes != 1 {
		t.Fatal("remember")
	}
	f.restart()
	n := f.auth.Load()
	if r := f.do("windowBrowse", browseRequest{}); r.Authorized || r.Remembered != manual.Email || f.auth.Load() != n || s.reads != 0 {
		t.Fatal("unexpected password lookup or background login")
	}
	f.mode.Store("echo")
	if r := f.do("windowSavedLogin", browseRequest{}); !r.Authorized || f.received.Load().(siteLogin) != s.entries[f.scope] || s.reads != 1 || s.writes != 1 {
		t.Fatal("restart use")
	}
	f.private(manual.Password)
	f.mode.Store("expired")
	if f.do("windowBrowse", browseRequest{}).Authorized || f.auth.Load() != n+1 {
		t.Fatal("401 retried")
	}
	f.mode.Store("")
	if !f.do("windowSavedLogin", browseRequest{}).Authorized {
		t.Fatal("reauthorize")
	}
	c := f.b.browser.sessions["mock"]
	c.expires = time.Now().Add(-time.Minute)
	f.b.browser.sessions["mock"] = c
	if r := f.do("windowBrowse", browseRequest{}); r.Authorized || r.Remembered == "" || f.auth.Load() != n+2 {
		t.Fatal("expiry auto-login")
	}
	if !f.do("windowSavedLogin", browseRequest{}).Authorized {
		t.Fatal("post expiry login")
	}
	if r := f.do("windowForget", browseRequest{}); r.Authorized || r.Remembered != manual.Email || len(s.entries) != 1 {
		t.Fatal("clear also forgot password")
	}
	if !f.do("windowSavedLogin", browseRequest{}).Authorized {
		t.Fatal("saved login after clear")
	}
	if r := f.do("windowEraseLogin", browseRequest{}); r.Authorized || r.Remembered != "" || len(f.b.browser.sessions) != 0 || len(s.entries) != 0 {
		t.Fatal("erase")
	}
	f.restart()
	n = f.auth.Load()
	f.do("windowBrowse", browseRequest{})
	f.do("windowSavedLogin", browseRequest{})
	if f.auth.Load() != n || !f.b.persist() {
		t.Fatal("replayed deleted password")
	}
	f.private(manual.Password)
}
func TestLoginMFAUpdateAndDenial(t *testing.T) {
	f := loginTest(t)
	s := f.store
	old := siteLogin{"old@example.invalid", rand.Text()}
	s.entries[f.scope] = old
	q := browseRequest{Email: "next@example.invalid", Password: rand.Text(), Remember: true}
	for _, mode := range []string{"deny", "reflect", "redirect", "expired"} {
		f.mode.Store(mode)
		if r := f.do("windowLogin", q); r.Authorized || s.writes != 0 || s.entries[f.scope] != old || f.redirect.Load() != 0 {
			t.Fatal("invalid login or redirect accepted", mode)
		}
	}
	f.mode.Store("mfa")
	if !f.do("windowLogin", q).MFA || s.writes != 0 {
		t.Fatal("saved before OTP")
	}
	if f.do("windowOTP", browseRequest{OTP: "654321"}).Authorized || s.writes != 0 {
		t.Fatal("wrong OTP")
	}
	f.do("windowOTP", browseRequest{OTP: "123456"})
	if f.otp.Load() != 1 {
		t.Fatal("OTP replay")
	}
	f.do("windowLogin", q)
	f.b.handle("windowDismiss", probeInput{})
	f.do("windowOTP", browseRequest{OTP: "123456"})
	if s.writes != 0 || f.otp.Load() != 1 {
		t.Fatal("dismissed challenge replayed")
	}
	f.do("windowLogin", q)
	if r := f.do("windowOTP", browseRequest{OTP: "123456", Password: rand.Text(), Remember: false}); !r.Authorized || r.ActiveEmail != q.Email || s.entries[f.scope] != (siteLogin{q.Email, q.Password}) || s.writes != 1 {
		t.Fatal("first factor replaced at OTP")
	}
	f.restart()
	f.do("windowBrowse", browseRequest{})
	if !f.do("windowSavedLogin", browseRequest{}).MFA {
		t.Fatal("saved login bypassed MFA")
	}
	if !f.do("windowOTP", browseRequest{OTP: "123456"}).Authorized || s.writes != 1 {
		t.Fatal("failed saved MFA")
	}
	f.private(q.Password)
	f.mode.Store("")
	q.Password = rand.Text()
	q.Remember = false
	if !f.do("windowLogin", q).Authorized || s.writes != 1 {
		t.Fatal("temporary sign-in overwrote login")
	}
	q.Remember = true
	s.deny = "save"
	if r := f.do("windowLogin", q); !r.Authorized || !strings.Contains(r.LoginNote, "写入失败") || s.writes != 1 {
		t.Fatal("save denial lost temporary login")
	}
	s.deny = ""
	if !f.do("windowLogin", q).Authorized || s.entries[f.scope].password != q.Password || s.writes != 2 {
		t.Fatal("password update")
	}
	s.deny = "read"
	n := f.auth.Load()
	if r := f.do("windowSavedLogin", browseRequest{}); r.LoginNote == "" || r.Authorized || f.auth.Load() != n {
		t.Fatal("read denial ignored")
	}
	s.deny = "metadata"
	if r := f.do("windowBrowse", browseRequest{}); r.LoginNote == "" || r.Remembered != "" {
		t.Fatal("metadata denial ignored")
	}
	s.deny = "remove"
	f.do("windowBrowse", browseRequest{})
	if r := f.do("windowEraseLogin", browseRequest{}); !strings.Contains(r.LoginNote, "删除失败") || len(s.entries) == 0 {
		t.Fatal("erase denial ignored")
	}
	f.private(q.Password, old.password)
	f.b.browser.logins = nil
	if r := f.do("windowLogin", q); !r.Authorized || r.LoginNote == "" {
		t.Fatal("missing store blocked temporary sign in")
	}
}
func TestLoginScopeAndStaleResults(t *testing.T) {
	scope := func(id, root string) string { return loginScope(Site{ID: id, Root: root}) }
	base := scope("a", "https://LOCALHOST:443/T/")
	if base == "" || base != scope("a", "https://localhost/T") || scope("a", "http://[::1]:80/") != scope("a", "http://[0:0:0:0:0:0:0:1]") {
		t.Fatal("normalization")
	}
	for _, root := range []string{"http://localhost:443/T", "https://localhost:444/T", "https://localhost/t", "https://localhost/T/b", "https://127.0.0.1/T", "https://localhost/T?x", "https://u@localhost/T"} {
		if scope("a", root) == base {
			t.Fatal("scope collision")
		}
	}
	if scope("b", "https://localhost/T") == base || loginScope(Site{Platform: cpaPlatform, ID: "a", Root: "https://localhost/T"}) != "" {
		t.Fatal("site or platform collision")
	}
	f := loginTest(t)
	s := f.store
	s.entries[f.scope] = siteLogin{"mock@example.invalid", rand.Text()}
	p := f.input(browseRequest{})
	p.PlainHTTP = false
	browseReply(t, f.b, "windowBrowse", p)
	if s.lookups != 0 {
		t.Fatal("metadata before HTTP consent")
	}
	f.do("windowBrowse", browseRequest{})
	p = f.input(browseRequest{})
	p.PlainHTTP = false
	browseReply(t, f.b, "windowSavedLogin", p)
	if s.reads != 0 || f.auth.Load() != 0 {
		t.Fatal("password read before consent")
	}
	f.do("windowBrowse", browseRequest{})
	f.point("other", f.root)
	p = f.input(browseRequest{})
	p.Site = "other"
	browseReply(t, f.b, "windowSavedLogin", p)
	if s.reads != 0 {
		t.Fatal("cross-site lookup")
	}
	f.point("mock", f.root)
	f.do("windowBrowse", browseRequest{})
	s.beforeRead = func() { f.point("mock", f.root+"/new") }
	if r := f.do("windowSavedLogin", browseRequest{}); r.Authorized || f.auth.Load() != 0 || r.Remembered != "" {
		t.Fatal("address changed during store access")
	}
	f.point("mock", f.root)
	s.beforeRead = nil
	q := browseRequest{Email: "other@example.invalid", Password: rand.Text(), Remember: true}
	f.b.handle("windowLogin", f.input(q))
	select {
	case ev := <-f.b.events:
		f.b.handle("windowDismiss", probeInput{})
		f.b.receive(ev)
	case <-time.After(4 * time.Second):
		t.Fatal("missing login")
	}
	if s.writes != 0 || f.b.browser.result != nil {
		t.Fatal("stale login committed")
	}
	f.do("windowBrowse", browseRequest{})
	started, release := make(chan struct{}), make(chan struct{})
	s.beforeRemove = func() { close(started); <-release }
	f.b.handle("windowEraseLogin", f.input(browseRequest{}))
	<-started
	f.b.handle("windowDismiss", probeInput{})
	close(release)
	if r := f.do("windowBrowse", browseRequest{}); r.Remembered != "" || len(s.entries) != 0 {
		t.Fatal("forget overtaken by newer read")
	}
}
