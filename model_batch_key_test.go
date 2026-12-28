package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func batchFixture(t *testing.T) (*mockWindow, *modelBook, windowConn, probeInput) {
	t.Helper()
	g, b, w, in := quickFixture(t, false)
	pool, e := w.read(context.Background(), true, nil)
	if e != nil {
		t.Fatal(e)
	}
	in.Accounts = pool.order()
	in.Window.Limit = 1
	return g, b, w, in
}

func TestSubBatchKeyLifecycle(t *testing.T) {
	g, b, w, in := batchFixture(t)
	g.n = 4
	in.Window.Limit = 3
	var issued, used []string
	var resumes, pauses int
	g.batchHook = func(req *http.Request, body Fields) {
		switch {
		case req.URL.Path == "/api/v1/keys" && req.Method == "POST":
			issued = append(issued, body.str("custom_key"))
			if body.str("quota") != "0.5" {
				t.Error("quota multiplied")
			}
		case strings.HasPrefix(req.URL.Path, "/v1/"):
			used = append(used, req.Header.Get("Authorization"))
		case req.Method == "PUT" && body.str("status") != "":
			if body.str("status") == "active" {
				resumes++
			} else {
				pauses++
			}
			active := 0
			for i := 1; i <= g.n; i++ {
				if !g.off[i] {
					active++
				}
			}
			if active != 1 {
				t.Error("status change outside target isolation")
			}
		case strings.HasSuffix(req.URL.Path, "/schedulable") && body.flag("schedulable"):
			if g.temp != nil && g.temp.str("status") != "inactive" {
				t.Error("restoration with usable grant")
			}
		case req.URL.Path == "/api/v1/groups/available" && g.temp != nil:
			p, err := g.store.load()
			if err != nil || p.Key == nil || len(p.Writes) != 0 || p.Key.ID != 77 || g.temp.str("status") != "inactive" {
				t.Error("no continuous recovery coverage")
			}
			raw, _ := json.Marshal(p)
			if strings.Contains(string(raw), g.temp.str("key")) {
				t.Error("key in journal")
			}
		}
	}
	g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
		g.temp["quota_used"] = float64((i-1)%9+1) * .01
		g.usage[len(g.usage)-1]["actual_cost"] = float64((i-1)%9/3+1) * .01
		slices.Reverse(g.usage)
		json.NewEncoder(out).Encode(Fields{"status": "completed", "output_text": "大狗叫"})
	}
	for round := 1; round <= 2; round++ {
		pool, e := w.read(context.Background(), true, nil)
		if e != nil {
			t.Fatal(e)
		}
		in.Accounts = pool.order()
		in.Window.Scope = w.consent(pool)
		h, e := testRound(context.Background(), b, w, in)
		if e != nil || len(h) != 3*round || g.infer != round*9 || g.deleted != round || g.issued != round || g.temp != nil || g.store.pending() || g.off[1] || g.off[2] || !g.off[3] || g.off[4] {
			t.Fatalf("round %d: %v records %d inference %d", round, e, len(h), g.infer)
		}
		if pauses != round*2 || resumes != round*2 {
			t.Fatal("missing key transitions")
		}
		for i, r := range h[len(h)-3:] {
			if !r.coherent() || r.Account != in.Accounts[i] || r.CostReports != 3 || fmt.Sprintf("%.2f", r.Cost) != fmt.Sprintf("%.2f", .03*float64(i+1)) || r.NativeCheck.Found != 3 || (r.Recovery == batchPaused) != (i < 2) {
				t.Fatal("cross-account billing", i, r.Cost, r.Fault, r.Recovery)
			}
		}
		for _, v := range used[len(used)-9:] {
			if v != "Bearer "+issued[round-1] {
				t.Fatal("did not reuse batch key")
			}
		}
		if strings.Contains(b.script(), issued[round-1]) {
			t.Fatal("secret in UI")
		}
	}
	if issued[0] == issued[1] {
		t.Fatal("reused key across batches")
	}
}

func TestSubBatchKeyStops(t *testing.T) {
	for _, fault := range []string{"statusIgnored", "statusDenied", "used", "expiry", "cancel", "edit", "late", "mix", "replay", "lost-reactivation", "pending"} {
		t.Run(fault, func(t *testing.T) {
			g, b, w, in := batchFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			g.fault = fault
			g.batchHook = func(req *http.Request, body Fields) {
				if req.URL.Path == "/api/v1/groups/available" && g.temp != nil {
					switch fault {
					case "used":
						g.temp["quota_used"] = .5
					case "expiry":
						g.temp["expires_at"] = time.Now().Add(-time.Second)
					case "cancel":
						cancel()
					case "edit":
						g.usage[0]["actual_cost"] = 10
					case "late":
						g.usage = append(g.usage, Fields{"request_id": "client:unknown", "api_key_id": 77, "account_id": 3, "group_id": 9})
					case "pending":
						g.fault = "delete"
					}
				}
				if fault == "lost-reactivation" && body.str("status") == "active" {
					g.fault = "statusIgnored"
				}
			}
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				if n == 2 {
					if fault == "mix" {
						g.usage[1]["account_id"] = g.usage[0]["account_id"]
					}
					if fault == "replay" {
						g.usage[1]["request_id"] = g.usage[0]["request_id"]
					}
				}
				fmt.Fprint(out, mockStream())
			}
			h, e := testRound(ctx, b, w, in)
			if e == nil || g.issued != 1 || len(h) == 0 {
				t.Fatalf("failed open %v", e)
			}
			last := h[len(h)-1]
			if fault == "pending" {
				if !g.store.pending() || g.temp == nil || g.deleted != 0 || last.RecoveryFault == "" {
					t.Fatal("lost pending cleanup")
				}
				g.fault = ""
				if e := g.store.recover(); e != nil {
					t.Fatal(e)
				}
			} else if g.infer > 1 && (fault != "mix" && fault != "replay" || last.Account != "" || last.CostReports != 0 || last.coherent()) {
				t.Fatal("wrong attribution")
			}
			if g.deleted != 1 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] || !g.off[3] {
				t.Fatalf("cleanup failed: %v", e)
			}
			if (fault == "mix" || fault == "replay") && g.infer != 2 {
				t.Fatal("did not reach second target", e)
			}
		})
	}
}

func TestSubBatchDelayedCost(t *testing.T) {
	g, b, w, in := batchFixture(t)
	var delayed Fields
	g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
		if i == 2 {
			delayed = g.usage[1]
			delayed["actual_cost"] = .09
			g.usage = g.usage[:1]
		}
		fmt.Fprint(out, mockStream())
	}
	h, e := testRound(context.Background(), b, w, in)
	if e == nil || len(h) != 2 || !h[0].coherent() || h[1].coherent() || g.issued != 1 || g.deleted != 1 {
		t.Fatal(e)
	}
	r := h[1]
	q := b.archive().loadNative(r.NativeCheck.Ref)
	if q == nil || q.Prior == nil || q.Prior.Count != 1 {
		t.Fatal("lost prefix")
	}
	g.usage = append(g.usage, delayed)
	if e = q.verifyNative(context.Background(), w, &r, func() bool { return true }); e != nil || r.Cost != .09 || r.CostReports != 1 || r.Account != "" || g.infer != 2 {
		t.Fatal("delayed bill attributed incorrectly", e)
	}
	g.usage[0]["actual_cost"] = .08
	if e = q.verifyNative(context.Background(), w, &r, func() bool { return true }); !errors.Is(e, errMixed) || r.CostReports != 0 {
		t.Fatal("changed previous row accepted", e)
	}
}

func TestSubBatchChanshui(t *testing.T) {
	g, b, w, in := newMockWindow(t, false)
	in.Window.API = "v1"
	in.Window.Preset = "custom"
	in.Window.Sections = []string{"tools"}
	pool, _ := w.read(context.Background(), true, nil)
	in.Accounts = pool.order()
	// Only age the isolated fake service's rate-limit file.
	g.batchHook = func(req *http.Request, body Fields) {
		if body.str("status") == "inactive" {
			err := g.store.write(filepath.Join(g.store.dir, "last-"+identity(in.Window.Address)), []byte(fmt.Sprint(time.Now().Add(-time.Minute*2).UnixMilli())), false)
			if err != nil {
				t.Error(err)
			}
		}
	}
	h, e := testRound(context.Background(), b, w, in)
	if e != nil || len(h) != 2 || g.infer != 2 || g.deleted != 1 || g.issued != 1 || g.store.pending() || !slices.Equal(g.keyStates, []string{"inactive", "active"}) {
		t.Fatal("Chanshui batch", e, len(h))
	}
	for _, r := range h {
		if !r.coherent() || r.Cost != .01 || r.Audit.Verification.Found != 1 {
			t.Fatal("wrong bill")
		}
	}
}

func TestSubBatchPagedInventory(t *testing.T) {
	var all []probeReceipt
	prev := map[string]probeReceipt{}
	for i := 1; i <= 101; i++ {
		r := probeReceipt{Account: int64((i-1)/100 + 1), Key: 77, Group: 9, Request: fmt.Sprint("client:req-", i)}
		all = append(all, r)
		if i <= 100 {
			prev[r.Request] = r
		}
	}
	prior := inventoryOf(prev)
	slices.Reverse(all)
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		page := 1
		items := all[:100]
		if req.URL.Query().Get("page") == "2" {
			page = 2
			items = all[100:]
		}
		mockReply(out, Fields{"page": page, "pages": 2, "total": 101, "items": items})
	}))
	defer srv.Close()
	w := windowConn{Site: Site{Root: srv.URL, Platform: subPlatform}, Admin: mockAdmin, Group: 9}
	w.Site.HTTPConsent = httpScope(w.Site.Root, w.Site.Platform)
	q := auditBinding{Prior: &prior, Expected: 1, Group: 9, KeyID: 77, Account: 2, Until: time.Now().Add(time.Minute).Unix()}
	rows, e := q.list(context.Background(), w, "", &auditVerification{}, func() bool { return true })
	if e != nil || len(rows) != 1 || rows["client:req-101"].Account != 2 || q.next == nil || q.next.Count != 101 {
		t.Fatal(e)
	}
}

func TestSubBatchPublicUsesOnlyCurrentRows(t *testing.T) {
	g, _, w, _ := batchFixture(t)
	first := probeReceipt{Request: "client:first", Key: 77, Group: 9, Account: 1, Model: mockModel, Endpoint: "/v1/responses"}
	cost := .04
	first.Cost = &cost
	prior := inventoryOf(map[string]probeReceipt{first.Request: first})
	g.usage = []Fields{
		{"request_id": "client:next", "api_key_id": 77, "group_id": 9, "account_id": 2, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .07},
		{"request_id": "client:first", "api_key_id": 77, "group_id": 9, "account_id": 1, "model": mockModel, "inbound_endpoint": "/v1/responses", "actual_cost": .04},
	}
	q := auditBinding{Origin: auditOrigin(w), Prior: &prior, Expected: 1, Account: 2, Group: 9, KeyID: 77, Until: time.Now().Add(time.Minute).Unix()}
	r := modelReport{Target: "second", Model: mockModel, Protocol: responsesProtocol, Requests: 1, Audit: &auditSummary{Public: true, Reported: 1, Ref: mockReportID}}
	var seen receiptWindow
	seen.take(w.Site.Root, "first")
	if err := q.verify(context.Background(), w, &r, func() bool { return true }, &seen); err != nil || r.Cost != .07 || r.CostReports != 1 || r.Account != "second" || len(seen) != 2 || q.next == nil || q.next.Count != 2 {
		t.Fatal("wrong public attribution", err)
	}
	g.usage[1]["account_id"] = 3
	if err := q.verify(context.Background(), w, &r, func() bool { return true }, &seen); !errors.Is(err, errMixed) || r.CostReports != 0 || r.Account != "" {
		t.Fatal("prefix substitution", err)
	}
}

func TestSubBatchParkedCrashRecovery(t *testing.T) {
	g, _, w, in := batchFixture(t)
	ctx := context.Background()
	pool, err := w.read(ctx, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.store.checkDirectory(true); err != nil {
		t.Fatal(err)
	}
	p := &recoveryPlan{Drain: true, Conn: w, Before: pool, Target: in.Accounts[0], Writes: map[string]string{}, Created: time.Now().Unix()}
	if _, err := p.lease(ctx, g.store, .5); err != nil {
		t.Fatal(err)
	}
	if err := p.isolate(ctx, g.store); err != nil {
		t.Fatal(err)
	}
	if err := p.setBatchKey(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := g.store.restoreTarget(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if !g.store.pending() || g.off[1] || g.off[2] || g.temp.str("status") != "inactive" {
		t.Fatal("unprotected handover")
	}
	if err := g.store.recover(); err != nil || g.store.pending() || g.issued != 1 || g.deleted != 1 || g.temp != nil || g.infer != 0 || !slices.Equal(g.keyStates, []string{"inactive"}) {
		t.Fatal("crash cleanup", err)
	}
}
