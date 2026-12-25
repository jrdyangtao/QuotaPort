package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type controlFixture struct {
	*Controller
	paused, disabled atomic.Bool
	writes           atomic.Int32
	mode             atomic.Value
	last             incoming
	site             string
	root             string
}

func controlSetup(t *testing.T) *controlFixture {
	t.Helper()
	f := &controlFixture{Controller: &Controller{Path: filepath.Join(t.TempDir(), "settings.json"), Vault: vault{}}}
	f.mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := f.mode.Load().(string)
		if r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("Authorization") != "" {
			t.Error("wrong credential")
		}
		const path = "/proxy/api/v1/admin/"
		const detail = path + "accounts/17"
		account := Fields{"id": 17, "name": "Sample", "type": "oauth", "platform": "openai", "status": "active",
			"schedulable": !f.paused.Load(), "created_at": "2024-01-01", "credentials": Fields{"email": "secret-identity", "token": "ignored-private-token"}}
		if f.disabled.Load() {
			account["status"] = "inactive"
		}
		success := func(data Fields) { _ = json.NewEncoder(w).Encode(Fields{"code": 0, "data": data}) }
		switch {
		case r.Method == "GET" && r.URL.Path == path+"accounts":
			if mode == "lite" {
				delete(account, "created_at")
				delete(account, "credentials")
			}
			success(Fields{"pages": 1, "items": []Fields{account}})
		case r.Method == "GET" && r.URL.Path == path+"openai/accounts/17/quota":
			success(Fields{"account_id": "secret-workspace", "user_id": "secret-owner",
				"rate_limit": Fields{"primary_window": Fields{"limit_window_seconds": 18000, "used_percent": 30, "reset_at": time.Now().Unix() + 800}}})
		case r.Method == "GET" && r.URL.Path == detail:
			switch mode {
			case "name":
				account["name"] = "Other"
			case "replaced":
				account["created_at"] = "2025-04-08"
			case "workspace":
				account["credentials"] = Fields{"email": "other"}
			case "shadow":
				account["is_spark_shadow"] = true
			case "state":
				account["schedulable"] = false
			case "error":
				account["status"] = "error"
			case "missing":
				delete(account, "schedulable")
			case "wrongPlatform":
				account["platform"] = "other"
			case "readback":
				if f.writes.Load() > 0 {
					w.WriteHeader(503)
					return
				}
			}
			success(account)
		case r.Method == "PUT" && r.URL.Path == detail || r.Method == "POST" && r.URL.Path == detail+"/schedulable":
			f.writes.Add(1)
			b, err := os.ReadFile(f.historyPath())
			if err != nil || !strings.Contains(string(b), `"Status":"unverified"`) {
				t.Error("missing write-ahead entry")
			}
			var input Fields
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 1 {
				t.Error("write must change exactly one field")
			}
			switch mode {
			case "deny":
				w.WriteHeader(403)
				return
			case "limited":
				w.WriteHeader(429)
				return
			case "redirect":
				http.Redirect(w, r, "/must-not-follow", 307)
				return
			case "ignored":
				success(account)
				return
			}
			if r.Method == "PUT" {
				status := input.str("status")
				if status != "active" && status != "inactive" {
					t.Error("invalid status")
				}
				f.disabled.Store(status == "inactive")
			} else {
				on, ok := input["schedulable"].(bool)
				if !ok {
					t.Error("invalid route payload")
				}
				f.paused.Store(!on)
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
			success(Fields{"id": 17, "status": account["status"]})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	f.root = srv.URL + "/proxy"
	f.Notify = func(data Fields) {
		b, err := json.Marshal(data)
		if err != nil || strings.Contains(string(b), "test-key") || strings.Contains(string(b), "secret-") || strings.Contains(string(b), "private-token") {
			t.Error("leak on bridge")
		}
		f.last = incoming{}
		if err = json.Unmarshal(b, &f.last); err != nil {
			t.Fatal(err)
		}
	}
	f.boot()
	f.handle(context.Background(), Request{Action: "connect", PlainHTTP: true, Platform: "sub", Root: f.root, Name: "Demo", Key: "test-key", Remember: true})
	if len(f.last.Rows) != 1 || f.last.Rows[0].CanManage || f.last.Rows[0].CanRoute || f.last.Rows[0].OperationMark != "" {
		t.Fatal("new site must be read-only", f.last.Event, f.last.Message)
	}
	f.site = f.last.Rows[0].Site
	f.handle(context.Background(), Request{Action: "connect", PlainHTTP: true, Site: f.site, Platform: "sub", Root: f.root, Name: "Demo", Manage: true, ManageRoute: true, Remember: true})
	if len(f.last.Rows) != 1 || !f.last.Rows[0].CanManage || !f.last.Rows[0].CanRoute || f.last.Rows[0].OperationMark == "" {
		t.Fatal("authorization failed")
	}
	return f
}
func (f *controlFixture) requestControl(route, off bool) Request {
	action := "accountStatus"
	if route {
		action = "accountSchedule"
	}
	return Request{Site: f.site, ID: 17, Action: action, Target: &off, OperationMark: f.last.Rows[0].OperationMark}
}
func TestControlsSwitchesAndHistory(t *testing.T) {
	f := controlSetup(t)
	ctx := context.Background()
	// Same upstream account on a second, independent server.
	peer := f.live[f.site].rows[0]
	f.prefs.Sites = append(f.prefs.Sites, Site{ID: "mirror", Name: "Copy", Platform: "sub", Root: "https://copy.invalid", Manage: true, ManageRoute: true})
	f.live["mirror"] = &connection{key: "second-key", rows: []Row{peer}}
	for i, step := range []struct{ route, off, disabled, paused bool }{
		{true, true, false, true}, {false, true, true, true}, {false, false, false, true}, {true, false, false, false},
	} {
		req := f.requestControl(step.route, step.off)
		if i == 0 {
			if _, err := f.addEntry(f.prefs.Sites[0], peer, 1, "failed", "previous record"); err != nil {
				t.Fatal(err)
			}
		}
		f.handle(ctx, req)
		if f.last.Event != "snapshot" || len(f.last.Rows) != 2 || f.writes.Load() != int32(i+1) || len(f.last.CardHistory) != i+2 {
			t.Fatalf("step %d: %s %s", i, f.last.Event, f.last.Message)
		}
		a, b := f.last.Rows[0], f.last.Rows[1]
		if a.Disabled != step.disabled || a.Schedulable == nil || *a.Schedulable == step.paused || b.Disabled || !*b.Schedulable ||
			f.paused.Load() != step.paused || f.disabled.Load() != step.disabled || a.Five.Left != 70 {
			t.Fatalf("wrong switches or peer update at %d", i)
		}
		if e := f.last.CardHistory[0]; e.Status != "changed" || e.Operation == "" || e.Actual != e.To || e.From == e.To {
			t.Fatal(e)
		}
		f.handle(ctx, req)
		if f.last.Event != "failure" || f.writes.Load() != int32(i+1) {
			t.Fatal("replay")
		}
		f.snapshot("snapshot", "refresh", "")
	}
	if msg := f.cardBlock(f.prefs.Sites[0], peer); msg != "" {
		t.Fatal("unrelated card lock", msg)
	}
	f.handle(ctx, Request{Action: "statistics", RoutingOnly: true})
	f.boot()
	if !f.prefs.RoutingOnly || !f.prefs.Sites[0].ManageRoute || !f.prefs.Sites[0].Manage || len(f.last.CardHistory) != 5 || f.last.CardHistory[4].Operation != "" {
		t.Fatal("migration or restart")
	}
	data, err := os.ReadFile(f.historyPath())
	if err != nil || strings.Contains(string(data), "secret-") || strings.Contains(string(data), f.root) || strings.Contains(string(data), "test-key") {
		t.Fatal("sensitive operation log")
	}
}
func TestControlsGuards(t *testing.T) {
	for _, mode := range []string{"name", "replaced", "workspace", "shadow", "state", "missing", "wrongPlatform", "error", "site", "mark", "noTarget", "routePermission", "statusPermission", "offline", "locked"} {
		t.Run(mode, func(t *testing.T) {
			f := controlSetup(t)
			f.mode.Store(mode)
			req := f.requestControl(mode != "statusPermission", true)
			switch mode {
			case "mark":
				req.OperationMark = ""
			case "site":
				req.Site = "unknown"
			case "noTarget":
				req.Target = nil
			case "routePermission", "statusPermission":
				s := &f.prefs.Sites[0]
				s.ManageRoute = mode == "statusPermission"
				s.Manage = !s.ManageRoute
				req.OperationMark = operationMark(*s, f.live[f.site].rows[0])
			case "offline":
				f.live[f.site].problem = "offline"
			case "locked":
				lock, err := f.lockHistory()
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			}
			f.handle(context.Background(), req)
			if f.writes.Load() != 0 || f.last.Event != "failure" {
				t.Fatal("unsafe write", f.last.Event)
			}
		})
	}
}
func TestControlsReadback(t *testing.T) {
	for _, mode := range []string{"disconnect", "readback", "limited", "ignored", "redirect", "deny"} {
		t.Run(mode, func(t *testing.T) {
			f := controlSetup(t)
			req := f.requestControl(false, true)
			f.mode.Store(mode)
			f.handle(context.Background(), req)
			if f.writes.Load() != 1 || len(f.last.CardHistory) != 1 {
				t.Fatal("write repeated or missing log")
			}
			record := f.last.CardHistory[0]
			switch mode {
			case "disconnect":
				if record.Status != "changed" || !f.last.Rows[0].Disabled {
					t.Fatal("lost response not verified")
				}
			case "readback", "limited":
				if record.Status != "unverified" || !f.last.Rows[0].Offline || f.last.Rows[0].CanManage {
					t.Fatal("uncertain result trusted")
				}
				if mode == "limited" && f.last.Sites[0].RetryAt <= 0 {
					t.Fatal("missing backoff")
				}
				f.mode.Store("")
				f.live[f.site].retryAt = 0
				f.handle(context.Background(), Request{Action: "refresh"})
				if f.last.Rows[0].Disabled != (mode == "readback") || f.writes.Load() != 1 {
					t.Fatal("unexpected refresh")
				}
			default:
				if record.Status != "unchanged" || f.last.Rows[0].Disabled {
					t.Fatal("false success")
				}
				if mode == "deny" && !strings.Contains(f.last.Warning, "accounts.status") {
					t.Fatal("missing permission hint")
				}
			}
		})
	}
}
func TestRoutingOnly(t *testing.T) {
	now := time.Now().Unix()
	on, off := true, false
	r := Row{ID: 1, Site: "a", Group: 1, Local: 1, Platform: "sub", Status: "active", Five: &Window{45, now + 600}, Week: &Window{85, now + 6000}, Schedulable: &on, Sample: now, Cards: &Cards{Count: 1, Dates: []int64{now + 600}}}
	paused := r
	paused.ID, paused.Group, paused.Schedulable, paused.Status = 2, 2, &off, "paused"
	disabled := r
	disabled.ID, disabled.Group, disabled.Disabled, disabled.Excluded = 3, 3, true, true
	cpa := r
	cpa.ID, cpa.Group, cpa.Platform, cpa.Site, cpa.Schedulable = 4, 4, "cpa", "b", nil
	duplicate := paused
	duplicate.Group, duplicate.Site, duplicate.Sample, duplicate.Five = 1, "b", now+1, &Window{25, now + 300}
	s := trayState{Rows: []Row{r, paused, disabled, cpa, duplicate}}
	for i, v := range []int{160, 115, 90} {
		s.EnabledOnly = i != 0
		s.RoutingOnly = i == 2
		five, week := s.totals(now, "")
		if five.Sum != float64(v) || week.N != 4-i {
			t.Fatal("wrong scope", i, five, week)
		}
	}
	if five, _ := s.totals(now, "@cpa"); five.Sum != 45 {
		t.Fatal("CPA missing")
	}
	var alerts cardAlerts
	alerts.review(&s, now, false)
	if len(s.Expiring) != 2 {
		t.Fatal("unexpected scope", s.Expiring)
	}
	for _, change := range []func(*Row){
		func(x *Row) { x.ValidUntil = now - 1 }, func(x *Row) { x.Limited = true }, func(x *Row) { x.Retry = now + 30 }, func(x *Row) { x.Status = "rate_limited" },
		func(x *Row) { x.Status = "unavailable" }, func(x *Row) { x.Status = "error" }, func(x *Row) { x.Schedulable = nil },
		func(x *Row) { x.Five = &Window{0, now + 5} }, func(x *Row) { x.Week = &Window{50, now - 1} },
	} {
		bad := r
		change(&bad)
		if s.includes(bad, now) {
			t.Fatal("included unavailable account")
		}
	}
}

func TestSubStatusSingleConsentLiteList(t *testing.T) {
	f := controlSetup(t)
	ctx := context.Background()
	f.mode.Store("lite")
	f.handle(ctx, Request{Action: "connect", PlainHTTP: true, Site: f.site, Platform: "sub", Root: f.root, Name: "Demo", Remember: true})
	for i, off := range []bool{true, false} {
		r := f.last.Rows[0]
		if r.CanManage || r.CanRoute || r.StatusOnce == "" || r.OperationMark != "" {
			t.Fatalf("no single consent available: %+v", r)
		}
		req := Request{Action: "accountStatus", Site: f.site, ID: r.ID, Target: &off, OperationMark: r.StatusOnce}
		f.handle(ctx, req)
		if f.last.Event != "failure" || int(f.writes.Load()) != i {
			t.Fatal("missing consent accepted")
		}
		req.AuthorizeOnce = true
		bad := req
		bad.Action = "accountSchedule"
		f.handle(ctx, bad)
		if f.last.Event != "failure" || int(f.writes.Load()) != i {
			t.Fatal("unexpected route authorization")
		}
		f.handle(ctx, req)
		if f.last.Event != "snapshot" || f.last.Warning != "" || int(f.writes.Load()) != i+1 || f.disabled.Load() != off || f.last.Rows[0].Disabled != off || f.prefs.Sites[0].Manage || f.paused.Load() {
			t.Fatal("unexpected write or authorization", f.last.Event, f.last.Warning, f.last.Message)
		}
		f.handle(ctx, req)
		if int(f.writes.Load()) != i+1 || f.last.Event != "failure" {
			t.Fatal("replayed request")
		}
		f.handle(ctx, Request{Action: "refresh", Site: f.site})
	}
}

func TestProfileChoice(t *testing.T) {
	home := t.TempDir()
	if filepath.Base(supportDirectory(home)) != "QuotaPort" {
		t.Fatal("wrong new profile")
	}
	prior := filepath.Join(home, "Library", "Application Support", "QuotaLens")
	if err := os.MkdirAll(prior, 0700); err != nil {
		t.Fatal(err)
	}
	if supportDirectory(home) != prior {
		t.Fatal("existing profile lost")
	}
}
