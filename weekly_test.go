package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testWeekRow(now int64, f, w float64) Row {
	return Row{Site: "office", ID: 42, Name: "private@example.com", Plan: "plus", Status: "active", Sample: now,
		Five: &Window{Left: f, Reset: now + 3600}, Week: &Window{Left: w, Reset: now + 7*3600}}
}

func TestWeekWindowLimits(t *testing.T) {
	r := testWeekRow(1700000000, 50, 45)
	a := weekForecast(r, 15, "manual", 0)
	if a.Level != "miss" || a.Windows != 2 || a.Capacity != 37.5 || a.Miss != 7.5 {
		t.Fatal(a)
	}
	r.Week.Left = 35
	a = weekForecast(r, 15, "manual", 0)
	if a.Level != "now" || math.Abs(a.Need-100.0/3) > 1e-6 {
		t.Fatal(a)
	}
	r.Week.Left = 30
	if a = weekForecast(r, 15, "manual", 0); a.Level != "" {
		t.Fatal(a)
	}
	r.Five.Left = 0
	if a = weekForecast(r, 15, "manual", 0); a.Level != "next" {
		t.Fatal(a)
	}
	r.Week.Left = 15
	if a = weekForecast(r, 15, "manual", 0); a.Level != "" {
		t.Fatal(a)
	}
	for _, c := range []struct{ delta, n int64 }{{-1, 0}, {0, 0}, {1, 1}, {shortWindow, 1}, {shortWindow + 1, 2}, {shortWindow * 2, 2}} {
		r.Week.Reset = r.Five.Reset + c.delta
		if a = weekForecast(r, 0, "", 0); a.Windows != c.n {
			t.Fatal(c, a)
		}
	}
	r.Week.Reset = r.Five.Reset
	if a = weekForecast(r, 0, "", 0); a.Level != "miss" || a.Miss != 15 {
		t.Fatal(a)
	}
	r.Five.Left = 50
	if a = weekForecast(r, 0, "", 0); a.Level != "last" {
		t.Fatal(a)
	}
	r.Week.Reset++
	r.Week.Left = 45
	if a = weekForecast(r, 0, "", 0); a.Level != "check" || a.Required != 30 || a.Miss != 0 {
		t.Fatal(a)
	}
	r.Week.Left = 0
	if a = weekForecast(r, 15, "", 0); a.Level != "" {
		t.Fatal(a)
	}
}

func TestWeekLearning(t *testing.T) {
	const now int64 = 1700000000
	dir := t.TempDir()
	b := loadBook(dir)
	r := testWeekRow(now, 95, 70)
	s := trayState{Rows: []Row{r}}
	change := func(dt int64, f, w float64) weekAdvice {
		r.Sample = now + dt
		r.Five.Left, r.Week.Left = f, w
		s.Rows[0] = r
		b.review(&s, r.Sample, true)
		return s.Outlook[rowKey(r)]
	}
	if a := change(0, 95, 70); a.Source != "learning" || a.Level != "" {
		t.Fatal(a)
	}
	change(50, 85, 69)
	if a := change(100, 55, 64); a.Source != "learned" || a.Samples != 1 || a.Rate != 15 {
		t.Fatal(a)
	}
	data, err := os.ReadFile(b.path)
	info, staterr := os.Stat(b.path)
	if err != nil || staterr != nil || info.Mode().Perm() != 0600 || strings.Contains(string(data), r.Name) || strings.Contains(string(data), r.Site) {
		t.Fatal("calibration must be private", err, staterr)
	}
	b = loadBook(dir)
	if a := change(150, 55, 64); a.Rate != 15 || a.Samples != 1 {
		t.Fatal(a)
	}
	r.Five.Reset += shortWindow
	if a := change(3800, 15, 50); a.Rate != 15 || a.Samples != 1 {
		t.Fatal("crossed reset", a)
	}
	change(3900, 90, 52)
	if a := change(4000, 50, 44); a.Rate != 17.5 || a.Samples != 2 {
		t.Fatal("credit", a)
	}
	if v, n := b.meters[meterKey(r)].rate(now + 31*86400); v != 0 || n != 0 {
		t.Fatal("stale pairs", v, n)
	}
	s.Options.WeekRate = 12
	if a := change(4100, 50, 44); a.Rate != 12 || a.Source != "manual" {
		t.Fatal(a)
	}
	b.clear()
	if len(loadBook(dir).meters) != 0 {
		t.Fatal("reset")
	}
}

func TestWeekMirrorsAndNotifications(t *testing.T) {
	const now int64 = 1700000000
	b := loadBook(t.TempDir())
	r := testWeekRow(now, 50, 45)
	r.Group = 9
	other := testWeekRow(now-120, 90, 50)
	other.Group, other.Site = 9, "replica"
	s := trayState{Rows: []Row{other, r}, Options: MenuOptions{WeekRate: 15, WeekNotify: true}}
	if b.review(&s, now, false) != 0 || len(b.meters) != 0 {
		t.Fatal("partial")
	}
	if b.review(&s, now, true) != 1 || !s.weekFlag() || len(s.Outlook) != 2 || s.Outlook[rowKey(other)].Miss != 7.5 {
		t.Fatal(s.Outlook)
	}
	s.Rows[0], s.Rows[1] = r, other
	if b.review(&s, now+1, true) != 0 {
		t.Fatal("notification repeated")
	}
	r.Week.Left = 34
	if b.review(&s, now+2, true) != 1 || b.review(&s, now+3, true) != 0 {
		t.Fatal("new level")
	}
	r.Week.Reset += 2
	if b.review(&s, now+3, true) != 0 {
		t.Fatal("minor reset jitter")
	}
	b.retainSites([]Site{{ID: r.Site}})
	if stored := loadBook(filepath.Dir(b.path)); len(stored.meters) != 1 || stored.meters[meterKey(r)] == nil {
		t.Fatal("forget site")
	}
	s.Options.NoWeekly = true
	if b.review(&s, now+4, true) != 0 || s.weekFlag() || len(s.Outlook) != 0 {
		t.Fatal("opt out")
	}
	s.Options.NoWeekly = false
	if b.review(&s, now+3601, true) != 0 || s.weekFlag() {
		t.Fatal("stale")
	}
	for _, bad := range []func(*Row){
		func(v *Row) { v.Sample = now - 3601 }, func(v *Row) { v.Disabled = true }, func(v *Row) { v.Excluded = true }, func(v *Row) { v.Problem = "offline" },
		func(v *Row) { v.Offline = true }, func(v *Row) { v.Duplicate = true }, func(v *Row) { v.Week = nil }, func(v *Row) { v.Five = &Window{Left: 101, Reset: now + 60} }, func(v *Row) { v.Five = &Window{Left: 0, Reset: now} },
	} {
		v := r
		bad(&v)
		if eligibleWeek(v, now) {
			t.Fatal("bad sample", v)
		}
	}
}
