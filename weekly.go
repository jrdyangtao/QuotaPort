package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
)

const shortWindow int64 = 5 * 3600

// A calibration contains only a baseline and a bounded set of paired
// percentage-point changes. Never combine observations across window resets.
type weeklyPair struct {
	Five, Week float64
	At         int64
}
type weeklyMeter struct {
	Owner      string
	Five, Week Window
	At         int64
	Pairs      []weeklyPair
}
type weeklyBook struct {
	meters map[string]*weeklyMeter
	path   string
	sent   map[string]int64
}
type weekAdvice struct {
	Level                        string
	Source                       string
	Windows                      int64
	Rate, Capacity, Miss, Need   float64
	FiveLeft, WeekLeft, Required float64
	Samples                      int
}

func loadBook(dir string) *weeklyBook {
	b := &weeklyBook{path: filepath.Join(dir, "weekly-calibration.json"), sent: map[string]int64{}}
	if data, err := os.ReadFile(b.path); err == nil {
		if json.Unmarshal(data, &b.meters) != nil {
			b.meters = nil
		}
	}
	if b.meters == nil {
		b.meters = map[string]*weeklyMeter{}
	}
	return b
}
func (b *weeklyBook) save() {
	if b.path == "" {
		return
	}
	if os.MkdirAll(filepath.Dir(b.path), 0700) != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(b.path), "week-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(b.meters)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), b.path)
	}
}
func (m *weeklyMeter) observe(r Row) bool {
	if r.Sample <= m.At {
		return false
	}
	f, w := *r.Five, *r.Week
	if m.At > 0 && r.Sample < m.Five.Reset && r.Sample < m.Week.Reset &&
		math.Abs(float64(f.Reset-m.Five.Reset)) <= 90 && math.Abs(float64(w.Reset-m.Week.Reset)) <= 90 {
		df, dw := m.Five.Left-f.Left, m.Week.Left-w.Left
		if df >= 0 && dw >= 0 {
			// Accumulate small moves to limit errors from rounded percentages.
			if df < 20 || dw < 2 {
				return false
			}
			if dw <= df {
				m.Pairs = append(m.Pairs, weeklyPair{df, dw, r.Sample})
				if len(m.Pairs) > 8 {
					m.Pairs = m.Pairs[len(m.Pairs)-8:]
				}
			}
		}
	}
	m.At, m.Five, m.Week = r.Sample, f, w
	return true
}
func (m *weeklyMeter) rate(now int64) (float64, int) {
	var f, w float64
	n := 0
	for _, p := range m.Pairs {
		if p.At <= now && now-p.At <= 30*86400 && p.Five >= 20 && p.Five <= 100 && p.Week >= 2 && p.Week <= p.Five {
			f += p.Five
			w += p.Week
			n++
		}
	}
	if f < 30 || w < 3 {
		return 0, n
	}
	return 100 * w / f, n
}

// Count future starts strictly BEFORE the weekly reset. A final partial
// window can still be spent quickly, so count it as a full one (optimistic).
func weekForecast(r Row, rate float64, source string, n int) weekAdvice {
	f, w := r.Five, r.Week
	a := weekAdvice{Source: source, Rate: rate, Samples: n, FiveLeft: f.Left, WeekLeft: w.Left}
	if f.Reset < w.Reset {
		a.Windows = 1 + (w.Reset-f.Reset-1)/shortWindow
	}
	if w.Left <= 0 {
		return a
	}
	if a.Windows == 0 && f.Left == 0 {
		a.Level = "miss"
		a.Miss = w.Left
		return a
	}
	if rate <= 0 {
		a.Source = "learning"
		if a.Windows == 0 {
			a.Level = "last"
		} else if a.Windows == 1 && w.Left >= 20 {
			// A timing reminder only. Without a rate, report the minimum
			// conversion needed, not an invented prediction.
			a.Level = "check"
			a.Required = w.Left / (1 + f.Left/100)
		}
		return a
	}
	future := float64(a.Windows) * rate
	a.Capacity = math.Min(100, future+f.Left*rate/100)
	a.Miss = math.Max(0, w.Left-a.Capacity)
	// Only claim a shortfall beyond rounding noise.
	if a.Miss > 0.5 {
		a.Level = "miss"
	} else if w.Left > future && f.Left > 0 {
		a.Level = "now"
		a.Need = math.Min(f.Left, 100*(w.Left-future)/rate)
	} else if f.Left == 0 && a.Windows > 0 && w.Left > future-rate {
		a.Level = "next"
	}
	return a
}
func eligibleWeek(r Row, now int64) bool {
	good := func(w *Window) bool { return w != nil && w.Left >= 0 && w.Left <= 100 && w.Reset > now }
	return !r.Offline && !r.Disabled && !r.Excluded && (r.Schedulable == nil || *r.Schedulable) && !r.Duplicate && r.Problem == "" &&
		r.Status != "error" && r.Status != "expired" && r.Status != "paused" && r.Status != "disabled" && r.Status != "inactive" &&
		r.Sample > 0 && r.Sample <= now+60 && now-r.Sample <= 3600 && good(r.Five) && good(r.Week)
}
func rowKey(r Row) string {
	id := strconv.FormatInt(r.ID, 10)
	if r.Site == "" {
		return id
	}
	return r.Site + ":" + id
}
func meterKey(r Row) string { return identity("weekly", r.Site, r.ID, r.Name, r.Plan) }
func (b *weeklyBook) review(s *trayState, now int64, observe bool) int {
	s.Outlook = make(map[string]weekAdvice)
	dirty := false
	if observe {
		for key, m := range b.meters {
			if m == nil || m.At < now-30*86400 || len(m.Pairs) > 8 {
				delete(b.meters, key)
				dirty = true
			}
		}
	}
	selected := map[string]Row{}
	groups := map[string]string{}
	firstID := map[string]string{}
	for _, r := range s.Rows {
		if s.Options.NoWeekly || !s.includes(r, now) || !eligibleWeek(r, now) {
			continue
		}
		key := meterKey(r)
		m := b.meters[key]
		if m == nil {
			m = &weeklyMeter{Owner: identity("site", r.Site)}
		}
		if observe && !s.Demo && m.observe(r) {
			b.meters[key] = m
			dirty = true
		}
		g := key
		if r.Group > 0 {
			g = fmt.Sprint(r.Group)
		}
		id := rowKey(r)
		groups[id] = g
		if firstID[g] == "" || id < firstID[g] {
			firstID[g] = id
		}
		if old, ok := selected[g]; !ok || r.Sample > old.Sample {
			selected[g] = r
		}
	}
	if dirty {
		b.save()
	}
	// Mirror copies share a notification and the newest pair of windows.
	rates := map[string]float64{}
	counts := map[string]int{}
	for _, r := range s.Rows {
		g, ok := groups[rowKey(r)]
		if !ok {
			continue
		}
		if m := b.meters[meterKey(r)]; m != nil && r.Plan == selected[g].Plan {
			if v, n := m.rate(now); v > 0 && n > counts[g] {
				rates[g], counts[g] = v, n
			}
		}
	}
	for key, g := range groups {
		r := selected[g]
		rate, source := rates[g], "learned"
		if s.Options.WeekRate > 0 {
			rate, source = s.Options.WeekRate, "manual"
		}
		if s.Demo {
			rate, source = 15, "demo"
		}
		s.Outlook[key] = weekForecast(r, rate, source, counts[g])
	}
	alerts := 0
	if !s.Demo && observe && s.Options.WeekNotify && !s.Busy {
		for k, end := range b.sent {
			if end <= now {
				delete(b.sent, k)
			}
		}
		for g, r := range selected {
			a := s.Outlook[rowKey(r)]
			if a.Level == "" {
				continue
			}
			// Stable key across order changes and different mirror samples.
			k := identity(firstID[g], a.Level)
			if end := b.sent[k]; end > now && math.Abs(float64(end-r.Week.Reset)) <= 90 {
				continue
			}
			b.sent[k] = r.Week.Reset
			alerts++
		}
	}
	return alerts
}
func (s *trayState) weekFlag() bool {
	for _, v := range s.Outlook {
		if v.Level != "" {
			return true
		}
	}
	return false
}
func (b *weeklyBook) retainSites(sites []Site) {
	if len(sites) == 0 {
		b.clear()
		return
	}
	known := map[string]bool{}
	for _, s := range sites {
		known[identity("site", s.ID)] = true
	}
	for k, m := range b.meters {
		if m == nil || !known[m.Owner] {
			delete(b.meters, k)
		}
	}
	b.save()
}
func (b *weeklyBook) clear() {
	b.meters = map[string]*weeklyMeter{}
	b.sent = map[string]int64{}
	b.save()
}
