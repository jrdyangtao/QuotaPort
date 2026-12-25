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

func TestCPAIntegration(t *testing.T) {
	for _, rt := range routes {
		t.Run(rt.version, func(t *testing.T) {
			const name = "private-auth.json"
			const index = "private-index"
			const key = "management-secret"
			var disabled, deny, rateLimit, changed, optionalFailure, hideStatus, loseReadback atomic.Bool
			var patches, hits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-API-Key") != "" {
					t.Error("unexpected authentication")
					w.WriteHeader(401)
					return
				}
				if rt.version == "v0" && r.URL.Path == "/proxy/v8/management/credentials" {
					w.WriteHeader(404)
					return
				}
				encode := func(m Fields) { _ = json.NewEncoder(w).Encode(m) }
				switch {
				case r.Method == "GET" && r.URL.Path == "/proxy"+rt.list:
					if hideStatus.Load() {
						w.WriteHeader(503)
						return
					}
					actual := index
					if changed.Load() {
						actual = "replacement"
					}
					entry := Fields{"name": name, "auth_index": actual, "provider": "codex", "email": "sample@example.org", "disabled": disabled.Load(),
						"status": "active", "access_token": "private-token", "id_token": Fields{"chatgpt_account_id": "private-team", "plan_type": "team",
							"chatgpt_subscription_active_until": "2030-02-02T00:00:00Z"}}
					encode(Fields{"files": []Fields{entry, {"provider": "claude", "name": "other.json"}, {"provider": "codex", "account_type": "api_key", "name": "key.json"}}})
				case r.Method == "POST" && r.URL.Path == "/proxy"+rt.call:
					var req Fields
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.str("auth_index") != index || req.str("method") != "GET" ||
						req.obj("header").str("Authorization") != "Bearer $TOKEN$" || req.obj("header").str("Chatgpt-Account-Id") != "private-team" {
						t.Error("bad fixed query")
						w.WriteHeader(400)
						return
					}
					switch req.str("url") {
					case "https://chatgpt.com/backend-api/wham/usage":
						if rateLimit.Load() {
							encode(Fields{"status_code": 429, "body": "sensitive detail"})
							return
						}
						encode(Fields{"status_code": 200, "body": `{"account_id":"private-team","user_id":"private-member","plan_type":"plus","rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":65,"reset_after_seconds":1000},"secondary_window":{"limit_window_seconds":18000,"used_percent":12.5,"reset_after_seconds":350}},"rate_limit_reset_credits":{"available_count":3}}`})
					case "https://chatgpt.com/backend-api/subscriptions?account_id=private-team":
						if optionalFailure.Load() {
							w.WriteHeader(404)
							return
						}
						encode(Fields{"status_code": 200, "body": Fields{"active_until": 2100000000, "next_billing_at": 2099999999}})
					case "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits":
						if optionalFailure.Load() {
							encode(Fields{"status_code": 403})
							return
						}
						encode(Fields{"status_code": 200, "body": `{"credits":[{"status":"available","reset_type":"codex_rate_limits","expires_at":"2090-06-01T00:00:00Z"},{"status":"used","reset_type":"codex_rate_limits"},{"reset_type":"another_type","status":"available"},{"status":"available","expires_at":"2000-01-01T00:00:00Z"}]}`})
					default:
						t.Error("unexpected upstream")
						w.WriteHeader(400)
					}
				case r.Method == "PATCH" && r.URL.Path == "/proxy"+rt.list+"/status":
					patches.Add(1)
					var req Fields
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.str("auth_index") != index || req.str("name") != name || len(req) != 3 {
						t.Error("wrong status target")
						w.WriteHeader(400)
						return
					}
					if deny.Load() {
						w.WriteHeader(403)
						return
					}
					disabled.Store(req.flag("disabled"))
					if loseReadback.Load() {
						hideStatus.Store(true)
					}
					encode(Fields{"status": "ok", "disabled": disabled.Load()})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer upstream.Close()
			state := trayState{Options: defaults()}
			last := incoming{}
			v := vault{}
			root := upstream.URL + "/proxy"
			c := Controller{Vault: v, Path: filepath.Join(t.TempDir(), "settings.json"), Notify: func(m Fields) {
				data, _ := json.Marshal(m)
				for _, s := range []string{"private-", key, "sensitive detail", "$TOKEN$"} {
					if strings.Contains(string(data), s) {
						t.Errorf("sensitive response value %q on native bridge", s)
					}
				}
				last = incoming{}
				if err := json.Unmarshal(data, &last); err != nil {
					t.Fatal(err)
				}
				state.accept(last, time.Now().Unix())
			}}
			send := func(r Request, want string) {
				t.Helper()
				c.handle(context.Background(), r)
				if last.Event != want {
					t.Fatalf("%s returned %s %s", r.Action, last.Event, last.Message)
				}
			}
			send(Request{Action: "boot"}, "ready")
			req := Request{Action: "test", PlainHTTP: true, Root: root + "/management.html#/quota", Platform: "cpa", Key: key, Name: "CPA", Remember: true}
			send(req, "tested")
			if len(v) != 0 || !strings.Contains(last.Message, rt.version) {
				t.Fatal("test did not negotiate", last.Message)
			}
			req.Action = "connect"
			send(req, "snapshot")
			if len(state.Rows) != 1 || len(state.Sites) != 1 || state.Sites[0].Version != rt.version || v[root] != key {
				t.Fatal("site creation")
			}
			row := state.Rows[0]
			if row.Five.Left != 87.5 || row.Week.Left != 35 || row.Cards.Count != 1 || len(row.Cards.Dates) != 1 || row.Renew != 2099999999 || row.Ends != 2100000000 || row.Plan != "plus" || row.CanManage || row.ID <= 0 || row.ID > 1<<53 {
				t.Fatalf("unexpected row: %+v", row)
			}
			if c.live[row.Site].rows[0].identity != "private-team\x00private-member" {
				t.Fatal("missing identity")
			}
			target := true
			toggle := Request{Action: "accountStatus", Site: row.Site, ID: row.ID, Root: root, Target: &target}
			send(toggle, "failure")
			if patches.Load() != 0 {
				t.Fatal("write when disabled")
			}
			req.Site = row.Site
			req.Key = ""
			req.Manage = true
			send(req, "snapshot")
			if !state.Rows[0].CanManage {
				t.Fatal("permission lost")
			}
			send(Request{Action: "accountStatus", Site: row.Site, ID: row.ID, Root: root}, "failure")
			toggle.OperationMark = state.Rows[0].OperationMark
			changed.Store(true)
			send(toggle, "failure")
			if patches.Load() != 0 {
				t.Fatal("stale account written")
			}
			changed.Store(false)
			deny.Store(true)
			send(toggle, "snapshot")
			if last.Warning == "" || len(last.CardHistory) == 0 || last.CardHistory[0].Status != "unchanged" {
				t.Fatal("missing permission result")
			}
			if patches.Load() != 1 || state.Rows[0].Disabled {
				t.Fatal("unconfirmed change applied")
			}
			deny.Store(false)
			send(toggle, "snapshot")
			if !state.Rows[0].Disabled || patches.Load() != 2 {
				t.Fatal("disable not verified")
			}
			send(toggle, "failure")
			if patches.Load() != 2 {
				t.Fatal("replayed stale change")
			}
			send(Request{Action: "statistics", EnabledOnly: true}, "snapshot")
			if state.label(time.Now().Unix()) != "—" {
				t.Fatal("disabled included")
			}
			target = false
			toggle.OperationMark = state.Rows[0].OperationMark
			send(toggle, "snapshot")
			if state.Rows[0].Disabled || patches.Load() != 3 || state.label(time.Now().Unix()) != "87.5%" {
				t.Fatal("enable")
			}
			send(Request{Action: "boot"}, "ready")
			if !state.EnabledOnly || !state.Connected || !last.Prefs.Sites[0].Manage {
				t.Fatal("settings lost")
			}
			n := hits.Load()
			send(Request{Action: "refresh", Site: "@sub"}, "snapshot")
			if hits.Load() != n {
				t.Fatal("wrong platform queried")
			}
			optionalFailure.Store(true)
			refresh := Request{Action: "refresh", Site: "@cpa"}
			send(refresh, "snapshot")
			if state.Rows[0].Cards.Count != 3 || state.Rows[0].Ends != stamp("2030-02-02T00:00:00Z") || state.Rows[0].Renew != 0 || state.Rows[0].ID != row.ID {
				t.Fatal("partial fallback")
			}
			hideStatus.Store(true)
			send(refresh, "snapshot")
			if !state.Rows[0].Offline || state.Rows[0].CanManage {
				t.Fatal("offline state")
			}
			hideStatus.Store(false)
			rateLimit.Store(true)
			send(refresh, "snapshot")
			if state.Sites[0].RetryAt <= time.Now().Unix()+300 || !strings.Contains(state.Rows[0].Problem, "429") {
				t.Fatal("missing backoff")
			}
			n = hits.Load()
			send(refresh, "snapshot")
			if hits.Load() != n {
				t.Fatal("rate limit not respected")
			}
			c.live[row.Site].retryAt = 0
			rateLimit.Store(false)
			send(refresh, "snapshot")
			if state.Sites[0].RetryAt != 0 || state.Rows[0].Problem != "" {
				t.Fatal("recovery")
			}
			toggle.OperationMark = state.Rows[0].OperationMark
			loseReadback.Store(true)
			target = true
			send(toggle, "snapshot")
			if !disabled.Load() || state.Sites[0].Error == "" || !state.Rows[0].Offline || state.Rows[0].CanManage {
				t.Fatal("unknown write treated as confirmed")
			}
			if patches.Load() != 4 {
				t.Fatal("unverified patch retried")
			}
			hideStatus.Store(false)
			send(refresh, "snapshot")
			if !state.Rows[0].Disabled || state.Rows[0].Offline {
				t.Fatal("did not reconcile remote status")
			}
			data, _ := os.ReadFile(c.Path)
			if strings.Contains(string(data), key) || strings.Contains(string(data), "private-") {
				t.Fatal("credentials persisted")
			}
		})
	}
}

func TestPlatformScopes(t *testing.T) {
	c := Controller{prefs: Preferences{Sites: []Site{{ID: "a", Name: "HK"}, {ID: "b", Platform: "cpa", Name: "JP"}}}, live: map[string]*connection{
		"a": {key: "1", rows: []Row{{ID: 1, identity: "shared", Five: &Window{20, 100}, Week: &Window{70, 100}, Sample: 1}}},
		"b": {key: "2", rows: []Row{{ID: 2, identity: "shared", Five: &Window{55, 100}, Sample: 2, Excluded: true}, {ID: 3, identity: "separate", Five: &Window{40, 100}, Week: &Window{15, 100}, Sample: 2}}},
	}}
	state := trayState{Options: MenuOptions{Mode: "both"}}
	c.Notify = func(m Fields) {
		raw, _ := json.Marshal(m)
		var e incoming
		_ = json.Unmarshal(raw, &e)
		state.accept(e, 10)
	}
	c.snapshot("snapshot", "refresh", "")
	for k, v := range map[string]string{"": "95% / 85%", "platforms": "SUB 20% / 70% · CPA 95% / 15%", "@cpa": "CPA 95% / 15%", "@sub": "SUB 20% / 70%"} {
		state.Options.Scope = k
		if state.label(10) != v {
			t.Error(k, state.label(10))
		}
	}
	state.Options.Scope = ""
	state.EnabledOnly = true
	if state.label(10) != "60% / 85%" {
		t.Fatal("filtered duplicate handling")
	}
}

func TestCPARefusesRedirectAndAuthFallback(t *testing.T) {
	for _, status := range []int{401, 403, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			api := newAPI(srv.URL, "sample")
			defer api.http.CloseIdleConnections()
			if _, e := api.cpaFiles(context.Background()); e == nil || hits.Load() != 1 {
				t.Fatal("redirect or unsafe retry")
			}
		})
	}
	if _, e := cleanSiteRoot("http://example.org/v8/management", "cpa"); e == nil {
		t.Fatal("accepted insecure remote root")
	}
}
