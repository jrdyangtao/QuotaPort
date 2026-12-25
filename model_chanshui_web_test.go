package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const mineSVG = `<svg viewBox="0 0 100 100"><circle cx="25" cy="30" r="5" fill="red"/></svg>`

func TestWebChanshuiWindow(t *testing.T) {
	pk, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&pk.PublicKey)
	for _, mode := range []string{"local", "public", "rate", "cancel", "paid-cancel", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := newMockWindow(t, false)
			o := &in.Window
			o.API = "web"
			o.Concurrency = 3
			o.Pelican = true
			o.DrawConsent = true
			var posts atomic.Int32
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
				enc := json.NewEncoder(out)
				if q.Header.Get("Authorization") != "" || q.Header.Get("X-API-Key") != "" {
					t.Error("management headers leaked")
				}
				switch q.URL.Path {
				case "/api/v1":
					enc.Encode(Fields{"name": "chanshui", "version": "v1", "presets": []string{"fast"}, "sections": []string{"pelican"}, "rate_limit": Fields{"limit": 1, "window_seconds": 60}})
				case "/api/seal":
					if mode == "unsupported" {
						out.WriteHeader(404)
						return
					}
					enc.Encode(Fields{"alg": "RSA-OAEP-256+A256GCM", "spki": spki})
				case "/api/detect":
					posts.Add(1)
					var env struct {
						V          int
						EK, IV, CT []byte
					}
					if q.Method != "POST" || json.NewDecoder(q.Body).Decode(&env) != nil || env.V != 1 || len(env.IV) != 12 {
						t.Error("bad envelope")
						return
					}
					secret, e := rsa.DecryptOAEP(sha256.New(), rand.Reader, pk, env.EK, nil)
					if e != nil {
						t.Error(e)
						return
					}
					block, _ := aes.NewCipher(secret)
					a, _ := cipher.NewGCM(block)
					raw, e := a.Open(nil, env.IV, env.CT, nil)
					var v Fields
					if e != nil || json.Unmarshal(raw, &v) != nil || v.str("timeout") != "360" || v.str("concurrency") != "3" || !v.flag("pelican") || v.str("protocol") != "openai" || v.str("model") != mockModel || v.str("preset") != "fast" || v["api_key"] != nil {
						t.Error("wrong Web options")
						return
					}
					for _, s := range []string{mockAdmin, mockJWT, mockInference, "private-account"} {
						if bytes.Contains(raw, []byte(s)) {
							t.Error("credential or account leakage")
						}
					}
					dest := v.str("base_url")
					if mode == "public" {
						if dest != "https://gateway.example.org" || !strings.HasPrefix(v.str("key"), "sk-") || strings.Contains(string(raw), "127.0.") {
							t.Error("public payload")
							return
						}
						dest = g.root.URL
					} else if !strings.HasPrefix(dest, "http://127.0.0.1:") || !strings.HasPrefix(v.str("key"), "sk-qp-") {
						t.Error("not relay capability")
						return
					}
					if mode == "rate" {
						out.WriteHeader(429)
						return
					}
					if mode == "cancel" {
						cancel()
						return
					}
					req, _ := http.NewRequest("POST", dest+"/v1/responses", strings.NewReader(`{"model":"gpt-6.3-astra","input":"synthetic","max_output_tokens":100,"stream":true}`))
					req.Header.Set("Authorization", "Bearer "+v.str("key"))
					res, e := probeClient().Do(req)
					if e != nil {
						t.Error(e)
						return
					}
					io.Copy(io.Discard, res.Body)
					res.Body.Close()
					if res.StatusCode != 200 {
						t.Error(res.StatusCode)
					}
					if mode == "paid-cancel" {
						cancel()
						return
					}
					out.WriteHeader(202)
					enc.Encode(Fields{"task_id": mockReportID, "job_id": mockReportID, "report_id": mockReportID, "control_token": "never-save-control"})
				case "/api/detect/" + mockReportID:
					enc.Encode(Fields{"id": mockReportID, "job_id": mockReportID, "task_id": mockReportID, "report_id": mockReportID, "model": mockModel, "status": "done", "probes": []Fields{{"status": "done", "id": "pelican"}}, "verdict": Fields{"usage": Fields{"requests": 1}, "total": Fields{"mode": "channel", "score": 83, "max": 100, "parts": []Fields{{"key": "tools", "applicable": true, "known": true, "points": 1, "max_points": 1}}}}})
				case "/api/reports/" + mockReportID + "/pelican":
					enc.Encode(Fields{"report_id": mockReportID, "model": mockModel, "mine": Fields{"report_id": mockReportID, "model": mockModel, "html": "<script>discard</script>" + mineSVG}, "peers": []Fields{{"html": "peer-secret"}}})
				default:
					t.Errorf("unexpected endpoint %s", q.URL.Path)
					out.WriteHeader(404)
				}
			}))
			defer srv.Close()
			o.Address = srv.URL
			if mode == "public" {
				o.Engine = "public"
				o.Address = officialAudit
				o.Transfer = true
				w.Site.Root = "https://gateway.example.org"
				w.Site.HTTPConsent = ""
				w.Site.ManageRoute = true
				d := probeDirectory{in.Site: {site: w.Site, key: w.Admin, version: w.Version}}
				b.directory.Store(&d)
				oldL, oldS := lookupPublicIPs, sendWindow
				defer func() { lookupPublicIPs = oldL; sendWindow = oldS }()
				lookupPublicIPs = func(context.Context, string, string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
				}
				sendWindow = func(_ *http.Client, q *http.Request) (*http.Response, error) {
					target := srv
					switch q.URL.Hostname() {
					case "chanshui.dev":
					case "gateway.example.org":
						target = g.root
					default:
						return nil, errPublic
					}
					u, _ := url.Parse(target.URL)
					q.URL.Scheme = u.Scheme
					q.URL.Host = u.Host
					q.Host = u.Host
					return sendProbe(target.Client(), q)
				}
				live, e := w.read(ctx, true, nil)
				if e != nil {
					t.Fatal(e)
				}
				o.Scope = w.consent(live)
				in.Accounts = live.order()[:1]
			}
			if e := b.validateWindow(in, w); e != nil {
				t.Fatal(e)
			}
			rows, e := testRound(ctx, b, w, in)
			if g.store.pending() || g.off[1] || g.off[2] || !g.off[3] || g.temp != nil || g.deleted != g.issued {
				t.Fatal("not restored")
			}
			if mode == "unsupported" {
				if e == nil || posts.Load() != 0 || g.writes != 0 || g.issued != 0 {
					t.Fatal("unsupported service modified site")
				}
				return
			}
			if posts.Load() != 1 || g.issued != 1 {
				t.Fatal("repeated submission or wrong lease count", posts.Load(), g.issued, e)
			}
			if mode == "paid-cancel" {
				if e == nil || g.infer != 1 || len(rows) != 1 || rows[0].Cost != .01 || rows[0].Account != "" {
					t.Fatal("missing post-cancel bill or promoted result", e)
				}
				return
			}
			if mode == "rate" || mode == "cancel" {
				if e == nil || g.infer != 0 {
					t.Fatal("should stop")
				}
				return
			}
			if e != nil || len(rows) != 1 || rows[0].Art == nil || rows[0].Art.Ref == "" || rows[0].Account != in.Accounts[0] || rows[0].Cost != .01 {
				t.Fatalf("report / art / usage: %v %#v", e, rows)
			}
			_, img := b.artAction("artRead", rows[0].Art.Ref, "")
			if !bytes.Contains(img, []byte("circle")) || bytes.Contains(img, []byte("script")) {
				t.Error("unsafe or missing preview")
			}
			for _, s := range []string{mockJWT, mockAdmin, mockReportID, "never-save-control", "peer-secret", "discard", "sk-qp-"} {
				if strings.Contains(b.script(), s) {
					t.Error("unexpected persistence")
				}
			}
		})
	}
}
func TestWebOptionsAndOldClients(t *testing.T) {
	base := windowOptions{Engine: "public", API: "web", Preset: "fast", Address: officialAudit, Concurrency: 1, Transfer: true}
	for _, v := range []int{-1, 0, 1, 2, 32, 33, 1000} {
		o := base
		o.Concurrency = v
		if (o.checkService(true) == nil) != (v >= 1 && v <= 32) {
			t.Fatal(v)
		}
	}
	b := openHistoryBook(t.TempDir())
	for _, name := range []string{"native", "embedded", "local", "public", "", "invalid"} {
		b.startWindow("windowStart", probeInput{Window: windowOptions{Engine: name}})
		if b.cancel != nil || b.message != errAuditMode.Error() {
			t.Fatal("accepted old config", name)
		}
	}
	for i, change := range []func(*windowOptions){func(o *windowOptions) { o.Transfer = false }, func(o *windowOptions) { o.Address = "https://127.0.0.1" }, func(o *windowOptions) { o.Pelican = true }, func(o *windowOptions) { o.Preset = "custom" }, func(o *windowOptions) { o.Engine = "local"; o.Transfer = false }, func(o *windowOptions) { o.API = "v1"; o.Sections = []string{"tools"}; o.Preset = "custom" }} {
		o := base
		change(&o)
		if o.checkService(true) == nil {
			t.Fatal(i)
		}
	}
}
func TestWebRejectArtwork(t *testing.T) {
	for i, s := range []string{mineSVG, `<svg><script>unsafe()</script></svg>`, `<svg><image href="https://example.org"/></svg>`, mineSVG + mineSVG} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
				id := mockReportID
				if i == 0 {
					id = strings.Repeat("f", 32)
				}
				json.NewEncoder(out).Encode(Fields{"model": mockModel, "report_id": mockReportID, "mine": Fields{"model": mockModel, "report_id": id, "html": s}, "best_match": Fields{"html": mineSVG}})
			}))
			defer srv.Close()
			r := modelReport{}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			readMine(ctx, srv.Client(), srv.URL, mockReportID, mockModel, &r)
			if r.Art.Ref != "" || len(r.artwork) != 0 {
				t.Fatal("unsafe/peer art")
			}
		})
	}
}
func TestWebV1Options(t *testing.T) {
	g, _, _, in := newMockWindow(t, false)
	in.Window.API = "v1"
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"tools"}
	in.Window.Pelican = true
	in.Window.DrawConsent = true
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, q *http.Request) {
		var p Fields
		if q.URL.Path != "/api/v1/audits" || q.Method != "POST" || json.NewDecoder(q.Body).Decode(&p) != nil || !p.flag("pelican") || p["concurrency"] != nil || p["key"] != nil || p.str("api_key") != "sk-qp-synthetic" || fmt.Sprint(p["sections"]) != "[tools]" {
			t.Error("unexpected v1 wire shape")
		}
		out.WriteHeader(202)
		fmt.Fprint(out, "{}")
	}))
	defer srv.Close()
	in.Window.Address = srv.URL
	if g.store.checkDirectory(true) != nil {
		t.Fatal("store")
	}
	if _, e := createAudit(context.Background(), srv.Client(), g.store, srv.URL, in, "http://127.0.0.1:6789", "sk-qp-synthetic", "chat", nil); e != nil {
		t.Fatal(e)
	}
}
func TestWebRevokeBeforeRestore(t *testing.T) {
	g, b, w, in := newMockWindow(t, false)
	in.Window.API = "v1"
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"tools"}
	g.fault = "delete"
	rows, e := testRound(context.Background(), b, w, in)
	if e == nil || len(rows) != 1 || rows[0].Account != "" || g.writes != 1 || g.temp == nil || !g.store.pending() {
		t.Fatal("restored with live lease", e)
	}
	g.mu.Lock()
	g.fault = ""
	g.mu.Unlock()
	if e = g.store.recover(); e != nil || g.store.pending() || g.writes != 2 || g.temp != nil {
		t.Fatal("recovery failed", e)
	}
}
