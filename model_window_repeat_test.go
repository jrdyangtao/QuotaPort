package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use one site, book, journal and login across rounds. Vary *only* the live
// management GETs; mutations, receipts and audit tasks use the real test relay.
func repeatSite(t *testing.T) (*mockWindow, *modelBook, probeInput, *atomic.Value) {
	g, b, _, in := newMockWindow(t, false)
	expired := time.Now().Add(-time.Minute)
	mode := new(atomic.Value)
	mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		fault := mode.Load().(string)
		switch q.URL.Path {
		case "/api/v1/auth/login":
			mockReply(out, Fields{"user": Fields{"id": 88}, "access_token": mockJWT, "expires_in": 600})
			return
		case "/api/v1/admin/groups/9/model-allowlist-candidates":
			mockReply(out, Fields{"models": []string{mockModel}})
			return
		case "/api/v1/admin/groups":
			if fault == "count" || fault == "links" {
				group := Fields{"id": 9, "platform": "openai", "status": "active", "account_count": 4, "model_routing_enabled": false, "fallback_group_id": nil, "fallback_group_id_on_invalid_request": nil}
				if fault == "links" {
					group["account_count"] = 3
					group["account_groups"] = []Fields{{"account_id": 1, "group_id": 9}, {"account_id": 2, "group_id": 9}, {"account_id": 4, "group_id": 9}}
				}
				mockPage(out, []Fields{group})
				return
			}
		case "/api/v1/admin/accounts":
			if fault != "" {
				g.mu.Lock()
				defer g.mu.Unlock()
				if q.Method != "GET" || q.Header.Get("X-API-Key") != mockAdmin || q.URL.Query().Get("group") != "9" || q.URL.Query().Get("lite") != "1" {
					t.Error("invalid inventory request")
				}
				rows := []Fields{g.member(1), g.member(2), g.member(3)}
				a := rows[0]
				switch fault {
				case "cooldown":
					a["temp_unschedulable_until"] = time.Now().Add(75 * time.Second)
				case "expired":
					a["temp_unschedulable_until"] = expired
				case "unknown":
					delete(a, "current_concurrency")
				case "busy":
					a["current_concurrency"] = 1
				case "status":
					delete(a, "schedulable")
				case "changed":
					a["updated_at"] = "concurrent-admin"
				case "rev":
					delete(a, "updated_at")
				case "foreign":
					a["group_ids"] = []int{8}
				case "conflict":
					a["account_groups"] = []Fields{{"group_id": 8, "account_id": 1}}
				case "forbidden":
					out.WriteHeader(403)
					fmt.Fprint(out, mockJWT)
					return
				case "cache":
					out.Header().Set("Age", "60")
				case "pages", "duplicate", "drift":
					delete(a, "group_ids")
					a["account_groups"] = []Fields{{"group_id": 9, "account_id": 1}}
					page := q.URL.Query().Get("page")
					pages := 2
					if page == "1" {
						rows = rows[:2]
					} else if page == "2" {
						if fault == "duplicate" {
							rows = rows[:1]
						} else {
							rows = rows[2:]
						}
						if fault == "drift" {
							pages = 3
						}
					} else {
						t.Error("read beyond changed pagination")
						out.WriteHeader(400)
						return
					}
					mockReply(out, Fields{"page": int(page[0] - '0'), "pages": pages, "total": 3, "page_size": 2, "items": rows})
					return
				}
				mockPage(out, rows)
				return
			}
		}
		g.gateway(out, q)
	}))
	t.Cleanup(srv.Close)
	s := b.sites()[in.Site]
	s.site.Root = srv.URL
	s.site.HTTPConsent = httpScope(srv.URL, subPlatform)
	d := probeDirectory{in.Site: s}
	b.directory.Store(&d)
	in.Browse = browseRequest{Seq: 1, Root: srv.URL, Email: "user@example.invalid", Password: "fake-password"}
	in.Window.UserToken = ""
	in.Window.Preset = "deep"
	return g, b, in, mode
}

func TestWindowRepeatDiscovery(t *testing.T) {
	g, b, in, mode := repeatSite(t)
	read := func(action string) *windowDiscovery {
		in.Browse.Seq++
		r := browseReply(t, b, action, in)
		in.Browse.Email = ""
		in.Browse.Password = ""
		return r
	}
	run := func(r *windowDiscovery) {
		t.Helper()
		if !r.Authorized || r.Problem != "" || r.Preview == nil || len(r.Preview.Members) != 2 || !slices.Contains(r.Models, mockModel) {
			t.Fatalf("no fresh selection: %+v", r)
		}
		x := in
		x.Accounts = []string{r.Preview.Members[0].Mark}
		x.Window.Scope = r.Preview.Scope
		w, e := b.windowConn(x)
		if e != nil || !b.bindBrowse(&x, w) || b.validateWindow(x, w) != nil {
			t.Fatal("fresh scope refused")
		}
		b.browser.invalidate()
		w.User = x.Window.UserToken
		list, e := testRound(context.Background(), b, w, x)
		if e != nil {
			t.Fatal(e)
		}
		last := list[len(list)-1]
		if last.Account != x.Accounts[0] || last.Fault != "" || last.Audit == nil || last.Audit.Score != 83 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] || !g.off[3] || g.deleted != g.issued {
			t.Fatal("incomplete cleanup or attribution")
		}
	}
	run(read("windowLogin"))
	t.Logf("first round: issued=%d revoked=%d writes=%d pending=%v", g.issued, g.deleted, g.writes, g.store.pending())
	b.handle("windowRecover", probeInput{})
	b.receive(<-b.events)
	if b.cancel != nil || !strings.Contains(b.message, "无待处理项") {
		t.Fatal(b.message)
	}
	mode.Store("cooldown")
	r := read("windowBrowse")
	t.Logf("after recovery with short cooldown: authorized=%v group=%d preview=%v models=%v problem=%s", r.Authorized, r.Group, r.Preview != nil, r.Models, r.Problem)
	if !r.Authorized || r.Preview == nil || r.Preview.Scope != "" || len(r.Preview.Members) != 1 || !strings.Contains(r.Problem, "冷却") || !slices.Contains(r.Models, mockModel) {
		t.Fatal("cooling member erased inventory or authorized execution")
	}
	mode.Store("expired")
	// Move only this test's isolated 61s rate-limit record into the past.
	if e := g.store.write(filepath.Join(g.store.dir, "last-"+identity(in.Window.Address)), []byte(fmt.Sprint(time.Now().Add(-time.Minute*2).UnixMilli())), false); e != nil {
		t.Fatal(e)
	}
	run(read("windowBrowse"))
	if len(b.history) != 2 || g.issued != 2 || g.deleted != 2 || g.infer != 2 || g.writes != 4 {
		t.Fatal("second round was not independent")
	}
	t.Logf("second round: issued=%d revoked=%d writes=%d pending=%v", g.issued, g.deleted, g.writes, g.store.pending())
}

func TestWindowRepeatSafety(t *testing.T) {
	g, b, in, mode := repeatSite(t)
	mode.Store("pages")
	r := browseReply(t, b, "windowLogin", in)
	if r.Problem != "" || !r.Authorized || r.Preview == nil || len(r.Preview.Members) != 2 {
		t.Fatalf("paged links: %+v", r)
	}
	in.Browse.Email = ""
	in.Browse.Password = ""
	in.Window.Scope = r.Preview.Scope
	in.Accounts = []string{r.Preview.Members[0].Mark}
	w, e := b.windowConn(in)
	if e != nil {
		t.Fatal(e)
	}
	x := in
	if !b.bindBrowse(&x, w) {
		t.Fatal("fresh ticket refused")
	}
	w.User = x.Window.UserToken
	mode.Store("changed")
	if _, err := testRound(context.Background(), b, w, x); err != errDrift || g.issued != 0 {
		t.Fatalf("changed version accepted: %v", err)
	}
	// A clean preview does not authorize a later unsafe or incomplete pool.
	for _, tc := range []struct{ fault, reason string }{{"cooldown", "冷却"}, {"unknown", "current_concurrency"}, {"busy", "在途"}, {"status", "schedulable"}, {"rev", "updated_at"}, {"foreign", "归属"}, {"conflict", "归属"}, {"cache", "缓存"}, {"duplicate", "重复"}, {"drift", "分页"}, {"forbidden", "403"}, {"count", "声明"}, {"links", "归属"}} {
		t.Run(tc.fault, func(t *testing.T) {
			mode.Store(tc.fault)
			if _, e := testRound(context.Background(), b, w, x); e == nil || !strings.Contains(e.Error(), tc.reason) {
				t.Fatalf("live preflight: %v", e)
			}
			in.Browse.Seq++
			r := browseReply(t, b, "windowBrowse", in)
			if !strings.Contains(r.Problem, tc.reason) || !slices.Contains(r.Models, mockModel) || r.Preview != nil && r.Preview.Scope != "" || b.browser.poolScope != "" || g.issued != 0 || g.writes != 0 || g.infer != 0 {
				t.Fatalf("unsafe or unclear: %+v", r)
			}
			replay := in
			replay.Window.Scope = ""
			if b.bindBrowse(&replay, w) {
				t.Fatal("accepted read-only preview")
			}
		})
	}
	mode.Store("")
	in.Browse.Seq++
	b.handle("windowBrowse", in)
	late := <-b.events
	b.handle("windowRecover", probeInput{})
	b.receive(<-b.events)
	b.receive(late)
	if b.browser.result != nil || b.browser.poolScope != "" {
		t.Fatal("pre-recovery response resurrected")
	}
	in.Browse.Seq++
	r = browseReply(t, b, "windowBrowse", in)
	if r.Problem != "" || !r.Authorized || r.Preview == nil || r.Preview.Scope == in.Window.Scope || b.bindBrowse(&in, w) {
		t.Fatal("replayed stale authorization")
	}
	for _, m := range r.Preview.Members {
		if m.New {
			t.Fatal("partial preview poisoned last good baseline")
		}
	}
}

func TestWindowRepeatAfterInterruption(t *testing.T) {
	for _, fault := range []string{"wait", "delete"} {
		t.Run(fault, func(t *testing.T) {
			g, b, in, _ := repeatSite(t)
			r := browseReply(t, b, "windowLogin", in)
			in.Browse.Email = ""
			in.Browse.Password = ""
			in.Accounts = []string{r.Preview.Members[0].Mark}
			in.Window.Scope = r.Preview.Scope
			x := in
			w, e := b.windowConn(x)
			if e != nil || !b.bindBrowse(&x, w) {
				t.Fatal("login")
			}
			b.browser.invalidate()
			w.User = x.Window.UserToken
			g.mu.Lock()
			g.fault = fault
			g.mu.Unlock()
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
			if _, e := testRound(ctx, b, w, x); e == nil || g.off[1] || g.off[2] || !g.off[3] {
				t.Fatalf("unsafe interruption: %v", e)
			}
			if fault == "delete" {
				in.Browse.Seq++
				blocked := browseReply(t, b, "windowBrowse", in)
				if !g.store.pending() || blocked.Preview != nil || blocked.Problem == "" {
					t.Fatal("pending cleanup bypassed")
				}
			}
			g.mu.Lock()
			g.fault = ""
			g.mu.Unlock()
			b.handle("windowRecover", probeInput{})
			b.receive(<-b.events)
			in.Browse.Seq++
			fresh := browseReply(t, b, "windowBrowse", in)
			if !fresh.Authorized || fresh.Problem != "" || fresh.Preview == nil || fresh.Preview.Scope == in.Window.Scope || g.temp != nil || g.deleted != 1 || g.store.pending() {
				t.Fatalf("failed post-recovery read: %+v", fresh)
			}
		})
	}
}
