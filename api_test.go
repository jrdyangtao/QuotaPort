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
)

func TestRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-API-Key") != "test-key" {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			q := r.URL.Query()
			if q.Get("type") != "oauth" || q.Get("platform") != "openai" {
				t.Error("bad scope")
			}
			switch q.Get("page") {
			case "1":
				w.Write([]byte(`{"code":0,"data":{"items":[{"id":1,"name":"one","platform":"openai","type":"oauth","credentials":{"access_token":"SENSITIVE","expires_at":2000000000,"subscription_expires_at":"2030-01-01T00:00:00Z"}},{"id":2,"type":"apikey","platform":"openai"},{"id":3,"type":"oauth","platform":"openai","parent_account_id":1},{"id":4,"type":"oauth","platform":"anthropic"}],"pages":2}}`))
			case "2":
				w.Write([]byte(`{"data":{"items":[{"id":1,"type":"oauth","platform":"openai"},{"id":5,"name":"five","type":"oauth","platform":"openai","expires_at":2000000000,"extra":{"codex_7d_used_percent":12,"codex_usage_updated_at":1800000000}},{"id":6,"type":"oauth","platform":"openai","extra":{"next_billing_date":"2030-01-01T00:00:00Z"}}],"pages":2}}`))
			default:
				t.Error("too many pages")
				w.WriteHeader(400)
			}
		case "/api/v1/admin/openai/accounts/1/quota", "/api/v1/admin/openai/accounts/6/quota":
			w.Write([]byte(`{"code":0,"data":{"user_id":"member","account_id":"team","plan_type":"plus","fetched_at":1800000000,"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":12.25,"reset_at":1800000900},"secondary_window":{"limit_window_seconds":18000,"used_percent":100,"reset_after_seconds":135}},"rate_limit_reset_credits":{"available_count":2,"credits":[{"expires_at":"2030-01-01T00:00:00Z"},{"expires_at":"2029-01-01T00:00:00Z"}]}}}`))
		case "/api/v1/admin/openai/accounts/5/quota":
			w.WriteHeader(403)
			w.Write([]byte("SENSITIVE"))
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	n := 0
	rows, e := newAPI(srv.URL, "test-key").read(context.Background(), func(done, total int) {
		if total != 3 || done != n {
			t.Error("progress")
		}
		n++
	})
	if e != nil || len(rows) != 3 || n != 4 {
		t.Fatal(rows, e)
	}
	a, b, c := rows[0], rows[1], rows[2]
	if a.Week == nil || a.Week.Left != 87.75 || a.Week.Reset != 1800000900 || a.Five == nil || a.Five.Left != 0 || a.Five.Reset != 1800000135 || a.Duplicate || a.Ends != 1893456000 || a.Renew != 0 {
		t.Fatalf("wrong values %+v", a)
	}
	if a.Cards == nil || a.Cards.Count != 2 || len(a.Cards.Dates) != 2 || a.Cards.Dates[0] >= a.Cards.Dates[1] {
		t.Fatal(a.Cards)
	}
	if b.Ends != 0 || b.Renew != 0 || b.Cards != nil || b.Week == nil || b.Week.Left != 88 || !strings.Contains(b.Problem, "403") {
		t.Fatal(b)
	}
	if !c.Duplicate || c.Renew != a.Ends {
		t.Fatal(c)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "SENSITIVE") || strings.Contains(string(raw), "member") {
		t.Fatal("private data reached the web view")
	}
}

func TestInvalidAndUnknown(t *testing.T) {
	var q Fields
	json.Unmarshal([]byte(`{"rate_limit":{"primary_window":{"limit_window_seconds":600,"used_percent":50},"secondary_window":{"limit_window_seconds":604800,"used_percent":-1}},"rate_limit_reset_credits":{"available_count":0}}`), &q)
	a := readRow(nil, q, "", 1)
	if a.Five != nil || a.Week != nil || a.Cards == nil || a.Cards.Count != 0 || a.Problem == "" {
		t.Fatal(a)
	}
	for _, v := range []any{nil, "NaN", "", 101.0, -1.0, true} {
		if getWindow(Fields{"used_percent": v}, "used_percent", "reset_at", 100) != nil {
			t.Fatal(v)
		}
	}
	if stamp("1800000000000") != 1800000000 || stamp("bad") != 0 {
		t.Fatal("time conversion")
	}
}

func TestTransport(t *testing.T) {
	for _, url := range []string{"http://example.net", "https://user:pass@example.net", "https://example.net/?key=x", "file:///etc", "https://example.net/#x", "http://localhost.fake"} {
		if _, err := cleanRoot(url); err == nil {
			t.Error("accepted", url)
		}
	}
	if u, e := cleanRoot(" https://example.net:1234/sub/v1/ "); e != nil || u != "https://example.net:1234/sub" {
		t.Fatal(u, e)
	}
	var called atomic.Bool
	unexpected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called.Store(true) }))
	defer unexpected.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, unexpected.URL, 302) }))
	defer redirect.Close()
	if _, e := newAPI(redirect.URL, "secret").accounts(context.Background()); e == nil || called.Load() {
		t.Fatal("redirect followed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := newAPI(unexpected.URL, "secret").read(ctx, func(int, int) {}); e == nil || called.Load() {
		t.Fatal("ignored cancellation")
	}
}

type vault map[string]string

func (v vault) Read(s string) (string, error) { return v[s], nil }
func (v vault) Store(s, key string) error     { v[s] = key; return nil }
func (v vault) Delete(s string) error         { delete(v, s); return nil }

func TestController(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "private-value" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"data":{"items":[],"pages":0}}`))
	}))
	defer srv.Close()
	v := vault{}
	last := Fields{}
	c := Controller{Path: filepath.Join(t.TempDir(), "prefs.json"), Vault: v, Notify: func(m Fields) { last = m }}
	send := func(r Request, event string) {
		t.Helper()
		last = nil
		c.handle(context.Background(), r)
		if last.str("event") != event {
			t.Fatal(event, last)
		}
	}
	send(Request{Action: "boot"}, "ready")
	send(Request{Action: "connect", PlainHTTP: true, Name: "主站", Root: srv.URL, Key: "bad"}, "failure")
	send(Request{Action: "connect", PlainHTTP: true, Name: "主站", Root: srv.URL, Key: "private-value", Minutes: 5, Remember: true}, "snapshot")
	site := c.prefs.Sites[0].ID
	send(Request{Action: "note", Site: site, Root: srv.URL, ID: 1, Date: 1950000000}, "snapshot")
	b, _ := os.ReadFile(c.Path)
	if strings.Contains(string(b), "private-value") || v[srv.URL] != "private-value" {
		t.Fatal("unsafe storage")
	}
	c.live = nil
	send(Request{Action: "boot"}, "ready")
	if !last.flag("hasKey") || c.prefs.Sites[0].Renewals["1"] != 1950000000 {
		t.Fatal("restore")
	}
	send(Request{Action: "connect", PlainHTTP: true, Name: "主站", Root: srv.URL + "/other"}, "failure")
	if last.str("message") != "请填写此站点的管理员访问密钥" {
		t.Fatal("key reused")
	}
	send(Request{Action: "refresh"}, "snapshot")
	send(Request{Action: "forget", Site: site}, "snapshot")
	if len(v) != 0 || len(c.live) > 0 || len(c.prefs.Sites) != 0 {
		t.Fatal("forget")
	}
}
