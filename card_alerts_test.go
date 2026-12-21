package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestCardExpiryBoundary(t *testing.T) {
	const now int64 = 1800000000
	c := &Cards{Count: 7, Dates: []int64{now - 1, now, now + 1, now + 1, now + 604799, now + 604800, now + 604801}}
	if got := expiringCards(c, now); !slices.Equal(got, []int64{now + 1, now + 1, now + 604799}) {
		t.Fatal("strict 7 day boundary", got)
	}
	if got := expiringCards(c, now+1); !slices.Equal(got, []int64{now + 604799, now + 604800}) {
		t.Fatal("cross boundary", got)
	}
	for _, v := range []*Cards{nil, {Count: 3}, {Count: 1, Dates: []int64{now + 10}, Cached: true}, {Count: 0, Dates: []int64{now + 10}}} {
		if len(expiringCards(v, now)) != 0 {
			t.Fatal(v)
		}
	}
}

func TestCardNormalize(t *testing.T) {
	const now int64 = 1800000000
	var q Fields
	if err := json.Unmarshal([]byte(`{"available_count":4,"credits":[
        {"expires_at":1800000000},
        {"expires_at":1800000300,"status":"used"},
        {"expires_at":1800000040,"reset_type":"other"},
        {"expires_at":1800000100000,"status":"available","reset_type":"codex_rate_limits"},
        {"expires_at":1800000050},
        {"expires_at":"unknown"}
    ]}`), &q); err != nil {
		t.Fatal(err)
	}
	c := cards(q, false, now)
	if c.Count != 3 || !slices.Equal(c.Dates, []int64{now + 50, now + 100}) {
		t.Fatal(c)
	}
	q["available_count"] = float64(3)
	if n := cards(q, false, now).Count; n != 3 {
		t.Fatal("expired card subtracted twice", n)
	}
	delete(q, "available_count")
	if n := cards(q, false, now).Count; n != 3 {
		t.Fatal("available count fallback", n)
	}
	if !cards(q, true, now).Cached {
		t.Fatal("cache not marked")
	}
}

func TestCardMirrorNotifications(t *testing.T) {
	const now int64 = 1800000000
	var alerts cardAlerts
	old := Row{Site: "hk", ID: 7, Group: 1, Sample: now - 30, Cards: &Cards{Count: 1, Dates: []int64{now + 60}}}
	fresh := Row{Site: "us", ID: 7, Group: 1, Sample: now, Cards: &Cards{Count: 3, Dates: []int64{now + 60, now + 60, now + 604800}}}
	s := trayState{Rows: []Row{old, fresh}, Options: MenuOptions{NoWeekly: true}}
	check := func(ts int64, n int, date int64) {
		t.Helper()
		count, first := alerts.review(&s, ts, true)
		if count != n || first != date {
			t.Fatalf("expected %d at %d, got %d at %d", n, date, count, first)
		}
	}
	check(now, 0, 0)
	if !s.cardFlag || len(s.Expiring["hk:7"]) != 1 || len(s.Expiring["us:7"]) != 2 {
		t.Fatal("independent of opt-in", s.Expiring)
	}
	s.Options.CardNotify = true
	s.Demo = true
	check(now, 0, 0)
	s.Demo = false
	s.Busy = true
	check(now, 0, 0)
	s.Busy = false
	if n, _ := alerts.review(&s, now, false); n != 0 {
		t.Fatal("settings update consumed alert")
	}
	check(now, 2, now+60)
	s.Rows = []Row{fresh, old}
	check(now, 0, 0)
	check(now+1, 1, now+604800)
	s.Rows = []Row{old}
	check(now+2, 0, 0)
	s.Rows = []Row{fresh}
	check(now+60, 0, 0)
	check(now+604800, 0, 0)
	if len(alerts.sent) > 0 || s.cardFlag || len(s.Expiring) > 0 {
		t.Fatal("expired warnings", s.Expiring, alerts.sent)
	}
}

func TestCardReadingSelection(t *testing.T) {
	const now int64 = 1800000000
	v := Row{Site: "hk", ID: 7, Group: 1, Sample: now, Cards: &Cards{Count: 1, Dates: []int64{now + 200}}}
	for _, change := range []func(*Row){
		func(r *Row) { r.Offline = true }, func(r *Row) { r.Duplicate = true }, func(r *Row) { r.Problem = "timeout" },
		func(r *Row) { r.Excluded = true }, func(r *Row) { r.Cards = nil }, func(r *Row) { r.Cards = &Cards{Count: 1, Dates: v.Cards.Dates, Cached: true} },
	} {
		bad := v
		change(&bad)
		s := trayState{Rows: []Row{bad}, Options: MenuOptions{CardNotify: true}, EnabledOnly: true}
		var a cardAlerts
		if n, _ := a.review(&s, now, true); n != 0 || s.cardFlag || len(s.Expiring) > 0 {
			t.Fatal("ignored row", bad)
		}
	}
	var a cardAlerts
	other := v
	other.Site = "us"
	other.Sample++
	other.Cards = &Cards{}
	s := trayState{Rows: []Row{v, other}, Options: MenuOptions{CardNotify: true}}
	if n, _ := a.review(&s, now, true); n != 0 || s.cardFlag {
		t.Fatal("fresher zero supersedes old reading")
	}
	other.Group = 2
	other.Cards = &Cards{Count: 1, Dates: []int64{now + 100}}
	s.Rows = []Row{v, other}
	if n, first := a.review(&s, now, true); n != 2 || first != now+100 {
		t.Fatal("distinct sites share a local row ID", n, first)
	}
}
