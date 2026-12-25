package main

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Deliberately separate from the management-key vault, recovery journal and
// inference inputs. Only main installs a native store; tests opt into a fake.
type siteLogin struct{ email, password string }
type loginStore interface {
	account(scope string) (string, error) // metadata only, empty if missing
	load(scope string) (siteLogin, error)
	save(scope string, login siteLogin) error
	remove(scope string) error
}

var errLoginStore = errors.New("本地加密库不可用")

func validLoginEmail(v string) bool {
	return strings.Contains(v, "@") && len(v) <= 320 && !strings.ContainsAny(v, "\x00\r\n\t ") && utf8.ValidString(v)
}
func (l siteLogin) valid() bool {
	return validLoginEmail(l.email) && l.password != "" && len(l.password) <= 1024 && utf8.ValidString(l.password)
}

// Use the already validated installation prefix, not an inference URL or a
// display name. Preserve path case, scheme, non-default port and site UUID.
func loginScope(s Site) string {
	u, e := gatewayURL(s.Root)
	if e != nil || s.ID == "" || platform(s.Platform) != subPlatform {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if ip, e := netip.ParseAddr(host); e == nil {
		host = ip.String()
	}
	port, _ := strconv.Atoi(u.Port())
	if port == 0 {
		port = 443
		if u.Scheme == "http" {
			port = 80
		}
	}
	return identity("sub-login-v1", s.ID, u.Scheme, host, port, u.Path)
}

// Only an opted-in first factor can stage a write. A challenge is single use;
// retain a saved login only for response redaction, never for a second write.
// Release on expiry even if the dialog stays open.
type pendingLogin struct {
	mu       sync.Mutex
	login    siteLogin
	remember bool
}

func holdLogin(l siteLogin, remember bool, until time.Time) *pendingLogin {
	p := &pendingLogin{login: l, remember: remember}
	time.AfterFunc(time.Until(until), func() { p.take() })
	return p
}
func (p *pendingLogin) take() siteLogin {
	if p == nil {
		return siteLogin{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.login
	p.login = siteLogin{}
	return l
}

// Reserve turns on AppKit in command order. Local file access may block, so all
// vault work runs off the UI thread. A later forget always follows any
// in-flight save, and later metadata/password reads wait for that deletion.
func (h *windowBrowser) loginTurn() func(func(loginStore)) {
	prev, done, store := h.loginTail, make(chan struct{}), h.logins
	h.loginTail = done
	return func(f func(loginStore)) {
		if prev != nil {
			<-prev
		}
		defer close(done)
		f(store)
	}
}

func (ev *browseEvent) prepareLogin(store loginStore, action, expected string, q *browseRequest) bool {
	r := &ev.result
	scope := loginScope(ev.conn.Site)
	if action == "windowEraseLogin" {
		if store == nil || scope == "" || store.remove(scope) != nil {
			r.LoginNote = "已清除会话，但本地加密库删除失败。请检查文件权限与完整性后刷新并重试。"
		} else {
			r.LoginNote = "已忘记本站账号和密码，并清除会话。"
		}
		return false // strictly local; no login or inventory request
	}
	if store == nil || scope == "" {
		r.LoginNote = "本地加密库不可用，可手动临时登录。"
		return action != "windowSavedLogin"
	}
	if action == "windowSavedLogin" {
		l, err := store.load(scope)
		if err != nil || !l.valid() || l.email != expected {
			r.LoginNote = "本地加密库读取失败或账号已更改，请刷新或手动临时登录。"
			return false
		}
		q.Email, q.Password = l.email, l.password
		r.Remembered = l.email
		return true
	}
	account, err := store.account(scope)
	if err != nil {
		r.LoginNote = "无法读取本地加密库，请检查文件权限与完整性后刷新或手动临时登录。"
	} else {
		r.Remembered = account
	}
	return true
}

// Stage two starts only after the UI thread accepted the complete, current
// login result. Recheck the live binding after waiting for an older dialog.
func (b *modelBook) commitLogin(ev *browseEvent) {
	h := &b.browser
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	turn := h.loginTurn()
	go func() {
		defer cancel()
		turn(func(store loginStore) {
			r := &ev.result
			l := ev.save
			ev.save = siteLogin{}
			if ctx.Err() != nil || b.sites()[r.Site].windowBinding() != ev.binding {
				return
			}
			scope := loginScope(ev.conn.Site)
			if store == nil || scope == "" || store.save(scope, l) != nil {
				r.LoginNote = "登录成功，但本地加密库写入失败。本次仅临时登录，未更新已存凭据。"
				return
			}
			r.Remembered = l.email
			r.LoginNote = "已将本站账号和密码保存在本地加密库。"
		})
		select {
		case b.events <- probeEvent{browse: ev}:
		case <-ctx.Done():
		}
	}()
}
