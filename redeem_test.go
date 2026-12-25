package main

import (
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
	"time"
)

type resetFixture struct {
	*Controller
	rt             cpaRoutes
	now            int64
	writes, clears atomic.Int32
	picked         atomic.Value
	mode           atomic.Value
	last           Fields
}

func setupReset(t *testing.T, version string) *resetFixture {
	f := &resetFixture{now: time.Now().Unix()}
	f.mode.Store("")
	for _, rt := range routes {
		if rt.version == version {
			f.rt = rt
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := f.mode.Load().(string)
		main := "/proxy/api/v1/admin/"
		encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		sub := func(m Fields) { encode(Fields{"code": 0, "data": m}) }
		upstream := func(m Fields) { b, _ := json.Marshal(m); encode(Fields{"status_code": 200, "body": string(b)}) }
		entry := Fields{"id": 17, "type": "oauth", "platform": "openai", "name": "test-user", "status": "active"}
		credits := []Fields{}
		left := 4
		used := f.writes.Load() > 0 && mode != "deny"
		if used {
			left = 89
		}
		for i := 2; i >= 1; i-- {
			id := fmt.Sprintf("secret-card-%d", i)
			if used && f.picked.Load() == id && mode != "stale" {
				continue
			}
			if mode == "swapped" && i == 1 {
				id = "new-card"
			}
			expiry := f.now + int64(i)*86400
			if mode == "dates" {
				expiry += 500
			}
			credits = append(credits, Fields{"status": "available", "reset_type": "codex_rate_limits", "id": id, "expires_at": expiry})
		}
		details := Fields{"available_count": len(credits), "credits": credits}
		q := Fields{"account_id": "secret-workspace", "user_id": "secret-member", "rate_limit_reset_credits": details,
			"rate_limit": Fields{"primary_window": Fields{"used_percent": 100 - left, "limit_window_seconds": 18000, "reset_at": f.now + 3300},
				"secondary_window": Fields{"used_percent": 78, "limit_window_seconds": 604800, "reset_at": f.now + 9400}}}
		if mode == "changed" {
			q["user_id"] = "wrong-user"
		}
		if mode == "oldSample" {
			q["fetched_at"] = f.now - 600
		}
		if mode == "newQuota" {
			q["rate_limit"].(Fields)["primary_window"].(Fields)["used_percent"] = 85
		}
		spend := func(id string) {
			f.writes.Add(1)
			f.picked.Store(id)
			b, err := os.ReadFile(f.historyPath())
			if err != nil || !strings.Contains(string(b), `"Status":"pending"`) {
				t.Error("write before journal")
			}
			if mode == "deny" {
				w.WriteHeader(403)
				return
			}
			if mode == "disconnect" {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
				return
			}
			if mode == "lost" {
				w.WriteHeader(502)
				return
			}
			if mode == "malformed" {
				encode(Fields{"error": "unrelated"})
				return
			}
			code := "reset"
			if mode == "seen" {
				code = "already_redeemed"
			}
			res := Fields{"code": code, "windows_reset": 1, "credit": Fields{"id": id}, "account": Fields{"token": "secret-token"}}
			if version == "sub" {
				sub(res)
			} else {
				upstream(res)
			}
		}
		if version == "sub" {
			if r.Header.Get("X-API-Key") != "secret-key" {
				t.Error("auth")
			}
			switch r.Method + " " + r.URL.Path {
			case "GET " + main + "accounts":
				if mode == "auto" {
					entry["extra"] = Fields{"auto_reset_credit_enabled": true}
				}
				sub(Fields{"items": []Fields{entry}, "pages": 1})
			case "GET " + main + "openai/accounts/17/quota":
				if mode == "failback" && used {
					w.WriteHeader(500)
					return
				}
				sub(q)
			case "POST " + main + "openai/accounts/17/reset-quota":
				spend("secret-card-1")
			default:
				t.Errorf("unexpected route %s", r.URL.Path)
				w.WriteHeader(404)
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret-key" {
			t.Error("auth")
		}
		if r.Method == "GET" && r.URL.Path == "/proxy/v8/management/credentials" && version == "v0" {
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/proxy"+f.rt.list {
			a := Fields{"provider": "codex", "auth_index": "secret-index", "name": "secret-file.json", "email": "test-user", "disabled": mode == "disabled", "id_token": Fields{"chatgpt_account_id": "secret-workspace"}}
			encode(Fields{"files": []Fields{a}})
			return
		}
		var payload Fields
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload.str("auth_index") != "secret-index" {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		recovery := "/proxy/v8/management/routing/cooldown/reset"
		if version == "v0" {
			recovery = "/proxy/v0/management/reset-quota"
		}
		if r.URL.Path == recovery {
			f.clears.Add(1)
			if mode == "cooldown" {
				w.WriteHeader(404)
				return
			}
			encode(Fields{"status": "ok", "auth_index": "secret-index"})
			return
		}
		if r.URL.Path != "/proxy"+f.rt.call {
			t.Error("unexpected CPA endpoint")
			w.WriteHeader(404)
			return
		}
		const prefix = "https://chatgpt.com/backend-api/"
		switch payload.str("method") + " " + payload.str("url") {
		case "GET " + prefix + "wham/usage":
			upstream(q)
		case "GET " + prefix + "wham/rate-limit-reset-credits":
			upstream(details)
		case "GET " + prefix + "subscriptions?account_id=secret-workspace":
			upstream(Fields{})
		case "POST " + prefix + "wham/rate-limit-reset-credits/consume":
			var data Fields
			if json.Unmarshal([]byte(payload.str("data")), &data) != nil || len(data.str("redeem_request_id")) != 36 || payload.obj("header").str("Authorization") != "Bearer $TOKEN$" || payload.obj("header").str("Chatgpt-Account-Id") != "secret-workspace" {
				t.Error("invalid redemption")
			}
			spend(data.str("credit_id"))
		default:
			t.Error("unexpected upstream call")
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(server.Close)
	kind := "cpa"
	if version == "sub" {
		kind = "sub"
	}
	f.Controller = &Controller{Path: filepath.Join(t.TempDir(), "settings.json"), live: map[string]*connection{}, Notify: func(e Fields) { f.last = e }}
	f.handle(context.Background(), Request{Action: "connect", PlainHTTP: true, Root: server.URL + "/proxy", Platform: kind, Name: "Site", Key: "secret-key", AllowCards: true})
	if f.last.str("event") != "snapshot" || len(f.last["rows"].([]Row)) != 1 {
		t.Fatal("connection", f.last.str("message"))
	}
	return f
}

func (f *resetFixture) request(req Request) *cardReply {
	f.handle(context.Background(), req)
	return f.last["cardReply"].(*cardReply)
}
func (f *resetFixture) preview(t *testing.T) Request {
	t.Helper()
	row := f.last["rows"].([]Row)[0]
	req := Request{Action: "cardPreview", Site: row.Site, ID: row.ID, CardMark: row.CardMark}
	r := f.request(req)
	if r.Status != "preview" || r.Ticket == "" || r.Before.Cards.Count != 2 || r.Before.Cards.Dates[0] != f.now+86400 {
		t.Fatal("preview", r)
	}
	req.Action = "cardUse"
	req.Ticket = r.Ticket
	return req
}
func TestRedeemBothPlatforms(t *testing.T) {
	for _, version := range []string{"sub", "v0", "v8"} {
		t.Run(version, func(t *testing.T) {
			f := setupReset(t, version)
			req := f.preview(t)
			if f.writes.Load() != 0 {
				t.Fatal("preflight sent a write")
			}
			if version != "sub" {
				req.Choice = 1
			}
			reply := f.request(req)
			if reply.Status != "done" || reply.After == nil || reply.Before.Five.Left != 4 || reply.After.Five.Left != 89 || reply.After.Cards.Count != 1 || reply.After.Week.Left != 22 {
				t.Fatal("bad result", reply)
			}
			if f.picked.Load() != fmt.Sprintf("secret-card-%d", req.Choice+1) || int(f.clears.Load()) != req.Choice {
				t.Fatal("wrong card or cooldown", f.picked.Load())
			}
			if f.request(req).Status != "failed" || f.writes.Load() != 1 {
				t.Fatal("double submission")
			}
			out, _ := json.Marshal(f.last)
			stored, _ := os.ReadFile(f.historyPath())
			st, _ := os.Stat(f.historyPath())
			if strings.Contains(string(out)+string(stored), "secret-") || st.Mode().Perm() != 0600 {
				t.Fatal("private data exposed")
			}
			if f.loadCardHistory() != nil || len(f.cardOps.history) != 1 || f.cardOps.history[0].Status != "done" {
				t.Fatal("history")
			}
		})
	}
}
func TestRedeemGuards(t *testing.T) {
	for _, mode := range []string{"changed", "oldSample", "newQuota", "dates", "swapped", "disabled", "auto", "ticket", "panel", "permission", "expired", "cached", "offline", "invalidChoice", "locked"} {
		t.Run(mode, func(t *testing.T) {
			version := "v8"
			if mode == "auto" {
				version = "sub"
			}
			f := setupReset(t, version)
			req := f.preview(t)
			f.mode.Store(mode)
			switch mode {
			case "panel":
				req.Panel = true
			case "ticket":
				req.Ticket = "unknown"
			case "permission":
				f.prefs.Sites[0].AllowCards = false
			case "expired":
				f.cardOps.offer.preview.Until = 0
			case "cached":
				f.live[req.Site].rows[0].Cards.Cached = true
			case "offline":
				f.live[req.Site].problem = "offline"
			case "invalidChoice":
				req.Choice = 2
			case "locked":
				lock, err := f.lockHistory()
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			if reply := f.request(req); reply.Status != "failed" || f.writes.Load() != 0 {
				t.Fatal("unsafe spend", reply)
			}
		})
	}
}
func TestRedeemPartialAndPending(t *testing.T) {
	for _, mode := range []string{"deny", "disconnect", "lost", "malformed", "cooldown", "failback", "seen", "stale"} {
		t.Run(mode, func(t *testing.T) {
			v := "sub"
			if mode == "cooldown" || mode == "seen" || mode == "malformed" {
				v = "v8"
			}
			f := setupReset(t, v)
			req := f.preview(t)
			f.mode.Store(mode)
			r := f.request(req)
			if f.writes.Load() != 1 {
				t.Fatal("unexpected write count")
			}
			switch mode {
			case "deny":
				if r.Status != "failed" || !strings.Contains(r.Note, "openai.quota.reset") {
					t.Fatal(r)
				}
			case "cooldown":
				if r.Status != "done" || !strings.Contains(r.Note, "调度恢复未确认") {
					t.Fatal(r)
				}
			case "failback":
				if r.Status != "done" || r.After != nil || f.last["rows"].([]Row)[0].Cards != nil {
					t.Fatal(r)
				}
			case "stale":
				if r.Status != "done" || r.After.Cards != nil {
					t.Fatal(r)
				}
			case "seen":
				if r.Status != "seen" || f.clears.Load() != 0 {
					t.Fatal(r)
				}
			default:
				if r.Status != "pending" || r.After == nil || f.clears.Load() != 0 {
					t.Fatal(r)
				}
				restart := &Controller{Path: f.Path}
				restart.bootForTest(t)
				e := restart.cardOps.history[0]
				if e.Status != "pending" || restart.cardBlock(Site{ID: "copy", Platform: "sub"}, Row{identity: "secret-workspace\x00secret-member"}) == "" {
					t.Fatal("lost mirror lock")
				}
				check := Request{Action: "cardResolve", Ticket: e.ID}
				if f.request(check).Status != "failed" {
					t.Fatal("early unlock")
				}
				f.cardOps.history[0].At -= 121
				if f.saveCardHistory() != nil || f.request(check).Status != "checked" || f.writes.Load() != 1 {
					t.Fatal("manual resolution")
				}
			}
		})
	}
}
func (c *Controller) bootForTest(t *testing.T) {
	c.Notify = func(Fields) {}
	c.boot()
	if len(c.cardOps.history) != 1 {
		t.Fatal("restart")
	}
}
