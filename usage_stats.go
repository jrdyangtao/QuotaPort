package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// USD per million: normal input, cache read, output, 5m write, 1h write.
//
//go:embed prices.json
var priceData []byte

type Price [5]float64

var builtinPrices = func() map[string]Price {
	p := map[string]Price{}
	if json.Unmarshal(priceData, &p) != nil {
		return nil
	}
	return p
}()
var datedModel = regexp.MustCompile(`-(?:20\d\d-\d\d-\d\d|20\d{6})$`)
var projectColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type ProjectRule struct {
	Alias, Color, Merge string
	Hidden              bool
}
type UsageConfig struct {
	CodexHomes                         []string
	ModelNotify                        bool
	Orca                               orcaOptions
	DisableSessions, SessionTitles     bool
	Codex, Claude, Paused              bool
	Paths                              []string
	Currency                           string
	Rate, Subscription                 float64
	Prices                             map[string]Price
	PriceAliases                       map[string]string
	AutoPrices, AutoRate, LatestPrices bool
	Projects                           map[string]ProjectRule
}

func defaultUsage() UsageConfig {
	return UsageConfig{AutoPrices: true, AutoRate: true, PriceAliases: map[string]string{}, Codex: true, Claude: true, Paths: []string{}, Currency: "USD", Rate: 7, Prices: map[string]Price{}, Projects: map[string]ProjectRule{}}
}
func (c UsageConfig) valid() bool {
	if !c.validAliases() || !c.Orca.valid() || c.Currency != "USD" && c.Currency != "CNY" || c.Rate <= 0 || c.Rate > 10000 || c.Subscription < 0 || c.Subscription > 1e7 || len(c.CodexHomes) > 32 || len(c.Paths) > 32 || len(c.Prices) > 500 || len(c.Projects) > 5000 {
		return false
	}
	for _, path := range append(append([]string{}, c.Paths...), c.CodexHomes...) {
		if !(filepath.IsAbs(path) || strings.HasPrefix(path, "~/")) || len(path) > 2048 || filepath.Clean(path) == "/" || filepath.Clean(path) == "~" || strings.Contains(path, "..") || strings.ContainsAny(path, "\x00\r\n") {
			return false
		}
	}
	for m, p := range c.Prices {
		if m == "" || len(m) > 160 {
			return false
		}
		for _, v := range p {
			if !validUnit(v) {
				return false
			}
		}
	}
	for path, r := range c.Projects {
		if !filepath.IsAbs(path) || len(path) > 4096 || len([]rune(r.Alias)) > 60 || r.Color != "" && !projectColor.MatchString(r.Color) {
			return false
		}
		if r.Merge != "" && (!filepath.IsAbs(r.Merge) || c.Projects[r.Merge].Merge != "") {
			return false
		}
	}
	return true
}
func (c UsageConfig) project(path string) string {
	if dest := c.Projects[path].Merge; dest != "" {
		return dest
	}
	return path
}
func (c UsageConfig) name(p string) string {
	if p == "" {
		return "未分类"
	}
	if name := c.Projects[p].Alias; name != "" {
		return name
	}
	return filepath.Base(p)
}

type tokenTotals struct {
	In, Cached, Write, Out, Reason, Other, Total, Missing, Requests int64
	USD                                                             float64
}

func (t *tokenTotals) add(s tokenTotals) {
	t.In += s.In
	t.Cached += s.Cached
	t.Write += s.Write
	t.Out += s.Out
	t.Reason += s.Reason
	t.Other += s.Other
	t.Total += s.Total
	t.Missing += s.Missing
	t.Requests += s.Requests
	t.USD += s.USD
}
func (r usageRecord) totals(p Price, known bool) tokenTotals {
	t := tokenTotals{In: r.In, Cached: r.Cached, Write: r.Write, Out: r.Out, Reason: r.Reason, Other: r.Other, Total: r.total(), Requests: 1, Missing: r.Other}
	if !known {
		t.Missing = t.Total
		return t
	}
	t.USD = (float64(r.In-r.Cached-r.Write)*p[0] + float64(r.Cached)*p[1] + float64(r.Out)*p[2] + float64(r.Write-r.HourWrite)*p[3] + float64(r.HourWrite)*p[4]) / 1e6
	return t
}

type bucketKey struct {
	Day, Tool, Session, Model, Project string
	Hour                               int
}
type usageBucket struct {
	bucketKey
	tokenTotals
	Last int64
}
type usageSnapshot struct {
	Models          []sessionEvidence
	Orca            *orcaView
	Config          UsageConfig
	Pricing         priceView
	Rows            []*usageBucket
	Files, Problems int
	At              int64
	Prices          map[string]Price
	Projects        []string
}

func (u *usageIndex) snapshot(now time.Time) *usageSnapshot {
	s := &usageSnapshot{Models: u.modelSessions(), Orca: u.orca.view, Config: u.config, Files: u.files, Problems: u.problems, At: now.Unix(), Prices: builtinPrices, Rows: []*usageBucket{}, Projects: []string{}}
	groups := map[bucketKey]*usageBucket{}
	seen := map[string]bool{}
	s.Pricing = u.priceView()
	refs := map[string]map[string]bool{}
	for _, r := range u.events {
		at := time.UnixMilli(r.At).In(now.Location())
		k := bucketKey{at.Format(time.DateOnly), r.Tool, r.Session, r.Model, u.config.project(r.Project), at.Hour()}
		seen[r.Project] = true
		seen[k.Project] = true
		b := groups[k]
		if b == nil {
			b = &usageBucket{bucketKey: k}
			groups[k] = b
			s.Rows = append(s.Rows, b)
		}
		b.Last = max(b.Last, r.At/1000)
		q := s.quote(r.Model, r.At)
		if q.Source == "" && r.Billed != "" && u.config.PriceAliases[r.Model] == "" {
			q = s.quote(r.Billed, r.At)
			if refs[r.Model] == nil {
				refs[r.Model] = map[string]bool{}
			}
			refs[r.Model][r.Billed] = true
		}
		if temporaryReviewer(r.Model) && r.Billed == "" && q.Source == "" {
			s.Pricing.Unresolved[r.Model] = true
		}
		b.add(q.estimate(r))
	}
	for name, targets := range refs {
		s.Pricing.References[name] = sortedPriceKeys(targets)
	}
	for path := range seen {
		if path != "" {
			s.Projects = append(s.Projects, path)
		}
	}
	sort.Strings(s.Projects)
	sort.Slice(s.Rows, func(i, j int) bool { return s.Rows[i].Last > s.Rows[j].Last })
	return s
}

var palette = []string{"#149d87", "#5c7fdf", "#956bcd", "#e69b42", "#499cc3", "#d46884"}

type usageRank struct {
	Name, Color string
	Tokens      int64
}
type usageWindow struct {
	tokenTotals
	Previous int64
	Start    string // Local date of the first chart column.
	Months   int    `json:",omitempty"` // Full span before grouping long histories.
	Chart    []int64
	Top      []usageRank
}
type usagePanel struct {
	ModelIssues int
	ModelLatest int64 `json:"-"`
	ModelNotify bool  `json:"-"`
	ByBot       bool  `json:",omitempty"`
	At          int64
	Paused      bool
	Currency    string
	Rate        float64
	Windows     map[string]*usageWindow
	Error       string
}

func mondayIndex(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

// All dates use the Mac's calendar. Avoid assuming 24h days across DST.
func (s *usageSnapshot) panel(now time.Time) *usagePanel {
	d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	monday := d.AddDate(0, 0, -mondayIndex(d))
	month := d.AddDate(0, 0, 1-d.Day())
	first := d
	if n := len(s.Rows); n > 0 {
		first = time.Unix(s.Rows[n-1].Last, 0).In(d.Location())
	}
	p := &usagePanel{ByBot: s.byBot(), At: s.At, Paused: s.Config.Paused, Currency: s.Config.Currency, Rate: s.rate(), Windows: map[string]*usageWindow{}}
	p.ModelIssues, p.ModelLatest = s.modelAlerts(now)
	p.ModelNotify = s.Config.ModelNotify
	day := d.Format(time.DateOnly)
	months := max(1, 12*(d.Year()-first.Year())+int(d.Month()-first.Month())+1)
	for key, span := range map[string]struct {
		begin, prev time.Time
		size        int
	}{
		"today": {d, d.AddDate(0, 0, -1), 24},
		"week":  {monday, monday.AddDate(0, 0, -7), 7},
		"month": {month, month.AddDate(0, -1, 0), d.Day()},
		"all":   {first, time.Time{}, min(60, months)},
	} {
		start, prev := span.begin.Format(time.DateOnly), span.prev.Format(time.DateOnly)
		w := &usageWindow{Start: start, Chart: make([]int64, span.size)}
		if key == "all" {
			w.Months = months
		}
		amounts := map[string]int64{}
		for _, r := range s.Rows {
			if r.Day < start {
				if r.Day >= prev {
					w.Previous += r.Total
				}
				continue
			}
			if r.Day > day {
				continue
			}
			w.add(r.tokenTotals)
			amounts[s.groupKey(r)] += r.Total
			idx := r.Hour
			if key != "today" {
				t := time.Unix(r.Last, 0).In(now.Location())
				switch key {
				case "week":
					idx = mondayIndex(t)
				case "month":
					idx = t.Day() - 1
				case "all":
					idx = (12*(t.Year()-first.Year()) + int(t.Month()-first.Month())) * span.size / months
				}
			}
			if idx >= 0 && idx < len(w.Chart) {
				w.Chart[idx] += r.Total
			}
		}
		for path, v := range amounts {
			rule := s.Config.Projects[path]
			if !rule.Hidden {
				if rule.Color == "" {
					index := sort.SearchStrings(s.Projects, path)
					if id, ok := strings.CutPrefix(path, botPrefix); ok && len(id) >= 6 {
						// Keep the same Bot color as the main dashboard.
						prefix, _ := strconv.ParseUint(id[:6], 16, 24)
						index = int(prefix)
					}
					rule.Color = palette[index%len(palette)]
				}
				w.Top = append(w.Top, usageRank{s.groupName(path), rule.Color, v})
			}
		}
		sort.Slice(w.Top, func(i, j int) bool {
			a, b := w.Top[i], w.Top[j]
			if a.Tokens == b.Tokens {
				return a.Name < b.Name
			}
			return a.Tokens > b.Tokens
		})
		if len(w.Top) > 5 {
			w.Top = w.Top[:5]
		}
		p.Windows[key] = w
	}
	return p
}
func shortTokens(n int64) string {
	for i, scale := range []int64{1e9, 1e6, 1e3} {
		if n >= scale {
			return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/float64(scale)), ".0") + []string{"B", "M", "K"}[i]
		}
	}
	return fmt.Sprint(n)
}
func (p *usagePanel) label(mode string) string {
	if p == nil || p.Error != "" || p.Windows["all"] == nil || p.Windows["all"].Total == 0 {
		return ""
	}
	today := p.Windows["today"]
	cost := fmt.Sprintf("$%.2f", today.USD)
	if p.Currency == "CNY" {
		cost = fmt.Sprintf("¥%.2f", today.USD*p.Rate)
	}
	if today.Missing > 0 {
		if today.Missing == today.Total {
			cost = "—"
		} else {
			cost += "*"
		}
	}
	switch mode {
	case "tokens", "fiveTokens":
		return shortTokens(today.Total)
	case "monthTokens":
		return shortTokens(p.Windows["month"].Total)
	case "cost", "fiveCost":
		return cost
	case "tokensCost":
		return shortTokens(today.Total) + " · " + cost
	}
	return ""
}
