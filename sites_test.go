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

func TestTwoSites(t *testing.T) {
	var offline, blocked atomic.Bool
	release := make(chan struct{})
	var hits atomic.Int64
	server := func(secret string, used int, delayed bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-API-Key") != secret || r.Method != "GET" {
				t.Error("credentials crossed site boundary")
				w.WriteHeader(401)
				return
			}
			if delayed {
				hits.Add(1)
				if blocked.Load() {
					select {
					case <-release:
					case <-time.After(3 * time.Second):
						t.Error("synchronization was serialized")
					}
				}
				if offline.Load() {
					w.WriteHeader(503)
					return
				}
			}
			switch r.URL.Path {
			case "/api/v1/admin/accounts":
				fmt.Fprint(w, `{"data":{"items":[{"id":7,"name":"same name","platform":"openai","type":"oauth"}],"pages":1}}`)
			case "/api/v1/admin/openai/accounts/7/quota":
				fmt.Fprintf(w, `{"data":{"user_id":"private-member","account_id":"private-workspace","fetched_at":%d,"rate_limit":{"primary_window":{"limit_window_seconds":18000,"used_percent":%d,"reset_after_seconds":300},"secondary_window":{"limit_window_seconds":604800,"used_percent":40,"reset_after_seconds":3600}}}}`, time.Now().Unix()-int64(used), used)
			default:
				t.Error("unexpected endpoint")
				w.WriteHeader(404)
			}
		}))
	}
	a, b := server("alpha-token", 70, true), server("beta-token", 20, false)
	defer a.Close()
	defer b.Close()
	path := filepath.Join(t.TempDir(), "settings.json")
	original := fmt.Sprintf(`{"root":%q,"remember":true,"minutes":15,"renewals":{"7":1877777777}}`, a.URL)
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	v := vault{}
	legacy := vault{a.URL: "alpha-token"}
	imports := 0
	state := trayState{Options: defaults()}
	last := ""
	c := Controller{Path: path, Vault: v, LegacyRead: func(root string) (string, error) { imports++; return legacy.Read(root) }, Notify: func(m Fields) {
		msg, _ := json.Marshal(m)
		if strings.Contains(string(msg), "private-") || strings.Contains(string(msg), "-token") {
			t.Error("secret in bridge")
		}
		var e incoming
		if err := json.Unmarshal(msg, &e); err != nil {
			t.Fatal(err)
		}
		last = e.Event
		state.accept(e, time.Now().Unix())
		if e.Event == "partial" && blocked.Swap(false) {
			if state.Sites[1].At == 0 || !state.Busy {
				t.Error("fast site not published while waiting")
			}
			close(release)
		}
	}}
	send := func(r Request, want string) {
		t.Helper()
		state.Busy = true
		c.handle(context.Background(), r)
		if last != want || state.Busy {
			t.Fatal("unexpected result", r.Action, last, state.Message)
		}
	}
	send(Request{Action: "boot"}, "ready")
	if state.Connected || imports != 0 || len(v) != 0 {
		t.Fatal("legacy credential read automatically")
	}
	send(Request{Action: "importKey", PlainHTTP: true, Site: "first", Root: a.URL}, "snapshot")
	if imports != 1 || v[a.URL] != "alpha-token" || !c.prefs.Sites[0].LocalKey {
		t.Fatal("manual import failed")
	}
	if !state.Connected || c.prefs.Minutes != 15 || state.Notes["first:7"] != 1877777777 {
		t.Fatal("migration failed")
	}
	send(Request{Action: "refresh"}, "snapshot")
	req := Request{Action: "test", PlainHTTP: true, Root: b.URL + "/v1", Key: "beta-token", Name: "US", Remember: true, Color: "teal"}
	send(req, "tested")
	if len(v) != 1 || len(c.prefs.Sites) != 1 {
		t.Fatal("test saved a site")
	}
	req.Action = "connect"
	send(req, "snapshot")
	if len(v) != 2 || v[b.URL] != "beta-token" || v[a.URL] != "alpha-token" {
		t.Fatal("vault isolation")
	}
	id := c.prefs.Sites[1].ID
	send(Request{Action: "note", Site: id, Root: b.URL, ID: 7, Date: 1977777777}, "snapshot")
	send(Request{Action: "boot"}, "ready")
	if imports != 1 || !state.Connected || state.Notes[id+":7"] != 1977777777 || state.Notes["first:7"] != 1877777777 {
		t.Fatal("note collision")
	}
	blocked.Store(true)
	send(Request{Action: "refresh"}, "snapshot")
	if blocked.Load() {
		t.Fatal("no intermediate snapshot")
	}
	now := time.Now().Unix()
	if state.label(now) != "80%" || len(state.Rows) != 2 {
		t.Fatal("global dedup", state.label(now))
	}
	state.Options.Scope = "split"
	if state.label(now) != "主站 30% · US 80%" {
		t.Fatal("split", state.label(now))
	}
	state.Options.Scope = "first"
	if state.label(now) != "主站 30%" {
		t.Fatal("selected", state.label(now))
	}
	state.Options.Scope = ""
	send(Request{Action: "general", Minutes: 1, NoDedup: true}, "snapshot")
	if state.label(now) != "110%" {
		t.Fatal("automatic merge toggle")
	}
	n := hits.Load()
	send(Request{Action: "refresh", Site: id}, "snapshot")
	if hits.Load() != n {
		t.Fatal("unexpected refresh of unselected site")
	}
	at := state.Sites[0].At
	offline.Store(true)
	send(Request{Action: "refresh"}, "snapshot")
	if state.label(now) != "80% !" || !state.Rows[0].Offline || state.Sites[0].At != at || state.Sites[0].Error == "" {
		t.Fatal("failed server lost cache or counted stale data", state.label(now))
	}
	offline.Store(false)
	send(Request{Action: "refresh"}, "snapshot")
	if state.label(now) != "110%" || state.Rows[0].Offline {
		t.Fatal("did not recover")
	}
	send(Request{Action: "toggle", Site: id, Disabled: true}, "snapshot")
	if state.label(now) != "30%" || len(state.Sites) != 1 {
		t.Fatal("disabled site included")
	}
	send(Request{Action: "toggle", Site: id}, "snapshot")
	if state.label(now) != "110%" || len(state.Sites) != 2 {
		t.Fatal("site not restored")
	}
	send(Request{Action: "connect", PlainHTTP: true, Site: id, Name: "US", Root: a.URL + "/other"}, "failure")
	if len(v) != 2 || c.prefs.Sites[1].Root != b.URL {
		t.Fatal("unexpected credential change")
	}
	send(Request{Action: "forget", Site: id}, "snapshot")
	if len(v) != 1 || v[a.URL] != "alpha-token" || state.Notes["first:7"] == 0 || state.Notes[id+":7"] != 0 {
		t.Fatal("removed wrong settings")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "-token") || strings.Contains(string(data), b.URL) {
		t.Fatal("sensitive or deleted data on disk")
	}
}

func TestIdentityAndExplicitPairing(t *testing.T) {
	a := Site{ID: "a", Name: "A"}
	b := Site{ID: "b", Name: "B"}
	c := Controller{prefs: Preferences{Sites: []Site{a, b}}, live: map[string]*connection{
		"a": {key: "a", rows: []Row{{ID: 1, Name: "same", Five: &Window{70, 100}, Week: &Window{60, 100}, Sample: 5}}},
		"b": {key: "b", rows: []Row{{ID: 1, Name: "same", Five: &Window{40, 100}, Week: &Window{20, 9}, Sample: 8}}},
	}}
	var rows []Row
	c.Notify = func(m Fields) { rows = m["rows"].([]Row) }
	check := func(want string, unknown bool) {
		t.Helper()
		c.snapshot("snapshot", "refresh", "")
		s := trayState{Connected: true, Options: MenuOptions{Mode: "both"}, Rows: rows}
		if s.label(10) != want || rows[0].Unknown != unknown {
			t.Fatal("pairing", s.label(10), rows)
		}
		if five, _ := s.totals(10, "a"); five.text() != "70%" {
			t.Fatal("per-site view affected by merge")
		}
	}
	check("110% / 60%", true)
	c.prefs.Sites[1].Mirror = "a"
	check("40% / 60%", false)
	c.prefs.Sites[1].Mirror = ""
	c.prefs.Sites[0].Links = map[string]string{"1": "pair"}
	c.prefs.Sites[1].Links = map[string]string{"1": "pair"}
	check("40% / 60%", false)
	c.prefs.Sites[1].Links = nil
	c.prefs.Sites[0].Links = nil
	c.live["a"].rows[0].identity = "workspace\x00member1"
	c.live["b"].rows[0].identity = "workspace\x00member2"
	check("110% / 60%", false)
	c.live["b"].rows[0].identity = "workspace\x00member1"
	check("40% / 60%", false)
	c.live["b"].problem = "503"
	check("70% / 60%", false)
}
