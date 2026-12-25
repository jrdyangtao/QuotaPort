package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Independent of the connection. Existing 1.0.2 settings are left intact.
type MenuOptions struct {
	Collapsed     []string `json:"collapsed"`
	CardNotify    bool     `json:"cardNotify,omitempty"`
	NoWeekly      bool     `json:"noWeekly,omitempty"`
	WeekNotify    bool     `json:"weekNotify,omitempty"`
	SessionNotify bool     `json:"sessionNotify,omitempty"`
	WeekRate      float64  `json:"weekRate,omitempty"`
	TokenTab      bool     `json:"tokenTab,omitempty"`
	Scope         string   `json:"scope"`
	Mode          string   `json:"mode"`
	Sort          string   `json:"sort"`
	ShowDock      bool     `json:"showDock"`
	ShowMain      bool     `json:"showMain"`
}

// Apply a change to just the visible sites. Hidden platforms and temporarily
// disabled sites keep their choices. The web views never supply new site IDs.
func (m MenuOptions) foldSites(sites []SiteStatus, ids []string, collapse bool) MenuOptions {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	closed := make(map[string]bool)
	for _, id := range m.Collapsed {
		closed[id] = true
	}
	for _, site := range sites {
		if wanted[site.ID] {
			closed[site.ID] = collapse
		}
	}
	m.Collapsed = nil
	for id, folded := range closed {
		if folded {
			m.Collapsed = append(m.Collapsed, id)
		}
	}
	slices.Sort(m.Collapsed)
	return m
}

func (m *MenuOptions) retainSites(sites []Site) {
	keep := make(map[string]bool, len(sites))
	for _, site := range sites {
		keep[site.ID] = true
	}
	m.Collapsed = slices.DeleteFunc(m.Collapsed, func(id string) bool { return !keep[id] })
}

func defaults() MenuOptions { return MenuOptions{Mode: "five", Sort: "five"} }
func (m MenuOptions) valid() bool {
	return m.WeekRate >= 0 && m.WeekRate <= 100 && (m.Mode == "icon" || m.Mode == "five" || m.Mode == "week" || m.Mode == "both" || m.Mode == "tokens" || m.Mode == "monthTokens" || m.Mode == "cost" || m.Mode == "fiveTokens" || m.Mode == "fiveCost" || m.Mode == "tokensCost") &&
		(m.Sort == "five" || m.Sort == "week" || m.Sort == "name" || m.Sort == "server")
}
func readOptions(path string) MenuOptions {
	m := defaults()
	if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &m) != nil || !m.valid() {
		return defaults()
	}
	return m
}
func (m MenuOptions) save(path string) error {
	if !m.valid() {
		return fmt.Errorf("invalid menu preference")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "menu-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(m)
	e := f.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}

type incoming struct {
	CardReply        *cardReply
	CardHistory      []cardEntry
	Sites            []SiteStatus
	Notes            map[string]int64
	Reason           string
	Event            string
	Prefs            Preferences
	Rows             []Row
	HasKey           bool
	Time             int64
	Warning, Message string
	Done, Total      int
}
type MenuRequest struct {
	Probe         probeInput     `json:"probe"`
	UpdateOptions *updateOptions `json:"updateOptions"`
	Link          string         `json:"link"`
	SiteIDs       []string       `json:"siteIDs"`
	Collapse      bool           `json:"collapse"`
	Height        int            `json:"height"`
	Session       string         `json:"session"`
	Period        string         `json:"period"`
	Usage         UsageConfig    `json:"usage"`
	Filter        usageFilter    `json:"filter"`
	Sites         []SiteStatus   `json:"sites"`
	Request
	Options MenuOptions      `json:"options"`
	Login   bool             `json:"login"`
	Rows    []Row            `json:"rows"`
	Notes   map[string]int64 `json:"notes"`
}

// Only the redacted rows cross into the popover. AppKit owns this state.
type trayState struct {
	ProbeIssues    int                `json:"probeIssues,omitempty"`
	Update         string             `json:"update,omitempty"`
	FoldSaveFailed bool               `json:"foldSaveFailed,omitempty"`
	Expiring       map[string][]int64 `json:"expiring,omitempty"`
	cardFlag       bool
	Outlook        map[string]weekAdvice `json:"outlook,omitempty"`
	Sessions       *sessionFeed          `json:"sessions,omitempty"`
	Usage          *usagePanel           `json:"usage,omitempty"`
	RoutingOnly    bool                  `json:"routingOnly"`
	EnabledOnly    bool                  `json:"enabledOnly"`
	Sites          []SiteStatus          `json:"sites"`
	Rows           []Row                 `json:"rows"`
	At             int64                 `json:"at"`
	Notes          map[string]int64      `json:"notes"`
	Options        MenuOptions           `json:"options"`
	Connected      bool                  `json:"connected"`
	Demo           bool                  `json:"demo"`
	Busy           bool                  `json:"busy"`
	Message        string                `json:"message"`
	Progress       string                `json:"progress"`
	next           int64
	minutes        int
}

func (s *trayState) schedule(now int64) {
	s.next = 0
	if s.Connected && s.minutes > 0 {
		s.next = now + int64(s.minutes)*60
	}
}
func (s *trayState) due(now int64) bool {
	return !s.Busy && s.Connected && !s.Demo && s.next > 0 && now >= s.next
}
func (s *trayState) accept(e incoming, now int64) {
	switch e.Event {
	case "ready", "partial", "snapshot":
		s.Connected = e.HasKey
		s.Sites = e.Sites
		s.EnabledOnly, s.RoutingOnly = e.Prefs.EnabledOnly, e.Prefs.RoutingOnly
		s.Rows = e.Rows
		s.Notes = e.Notes
		s.At = e.Time
		s.Message = e.Warning
		s.minutes = e.Prefs.Minutes
		s.Demo = false
		if e.Event == "partial" {
			return
		}
	case "tested":
	case "forgotten":
		*s = trayState{ProbeIssues: s.ProbeIssues, Update: s.Update, Options: s.Options, Usage: s.Usage, Sessions: s.Sessions}
	case "failure":
		s.Message = e.Message
	case "progress":
		s.Progress = fmt.Sprintf("%d / %d", e.Done, e.Total)
		return
	default:
		return
	}
	s.Busy = false
	s.Progress = ""
	if !s.Connected || s.next == 0 || e.Event == "ready" || e.Reason == "refresh" || e.Reason == "general" {
		s.schedule(now)
	}
}

type total struct {
	Sum float64
	N   int
}

func (a *total) add(w *Window, now int64) {
	if w != nil && (w.Reset == 0 || w.Reset > now) && w.Left >= 0 && w.Left <= 100 {
		a.Sum += w.Left
		a.N++
	}
}
func (a total) text() string {
	if a.N == 0 {
		return "—"
	}
	t := fmt.Sprintf("%.2f", math.Round(a.Sum*100)/100)
	return strings.TrimRight(strings.TrimRight(t, "0"), ".") + "%"
}

func platformScope(scope string) bool { return scope == "@sub" || scope == "@cpa" }
func inScope(scope, site, kind string) bool {
	return scope == "" || scope == site || (platformScope(scope) && scope == "@"+platform(kind))
}
func (s *trayState) totals(now int64, scope string) (total, total) {
	// Select the newest usable reading independently for each window.
	type reading struct {
		sample int64
		w      *Window
	}
	groups := map[int][2]reading{}
	for i, r := range s.Rows {
		if r.Offline || r.Problem != "" || r.Duplicate || !s.includes(r, now) || !inScope(scope, r.Site, r.Platform) {
			continue
		}
		id := r.Group
		if scope != "" && !platformScope(scope) {
			id = r.Local
		}
		if id == 0 {
			id = -1 - i
		}
		pair := groups[id]
		for k, w := range []*Window{r.Five, r.Week} {
			if w != nil && (w.Reset == 0 || w.Reset > now) && (pair[k].w == nil || r.Sample > pair[k].sample) {
				pair[k] = reading{r.Sample, w}
			}
		}
		groups[id] = pair
	}
	var five, week total
	for _, p := range groups {
		five.add(p[0].w, now)
		week.add(p[1].w, now)
	}
	return five, week
}
func (s *trayState) label(now int64) string {
	local := s.Usage.label(s.Options.Mode)
	switch s.Options.Mode {
	case "tokens", "monthTokens", "cost", "tokensCost":
		if local == "" {
			return "—"
		}
		return local
	case "fiveTokens", "fiveCost":
		if local != "" {
			if s.Demo || !s.Connected && len(s.Sites) == 0 {
				return local
			}
		}
	}
	if s.Options.Mode == "icon" {
		return ""
	}
	if s.Demo {
		return "演示"
	}
	if !s.Connected && len(s.Sites) == 0 {
		return ""
	}
	display := func(scope string) string {
		a, b := s.totals(now, scope)
		switch s.Options.Mode {
		case "both":
			return a.text() + " / " + b.text()
		case "week":
			return b.text()
		default:
			return a.text()
		}
	}
	parts := []string{}
	alert := s.Message != ""
	for _, site := range s.Sites {
		if site.Error != "" || site.RetryAt > now {
			alert = true
		}
		if s.Options.Scope == "split" || s.Options.Scope == site.ID {
			name := []rune(site.Name)
			if len(name) > 5 {
				name = name[:5]
			}
			parts = append(parts, string(name)+" "+display(site.ID))
		}
	}
	if s.Options.Scope == "platforms" || platformScope(s.Options.Scope) {
		for _, kind := range []string{subPlatform, cpaPlatform} {
			if s.Options.Scope != "platforms" && "@"+kind != s.Options.Scope {
				continue
			}
			for _, site := range s.Sites {
				if platform(site.Platform) == kind {
					parts = append(parts, strings.ToUpper(kind)+" "+display("@"+kind))
					break
				}
			}
		}
		if len(parts) == 0 && platformScope(s.Options.Scope) {
			parts = append(parts, strings.ToUpper(s.Options.Scope[1:])+" —")
		}
	}
	title := strings.Join(parts, " · ")
	if title == "" {
		title = display("")
	}
	if alert {
		title += " !"
	}
	if local != "" {
		title += " · " + local
	}
	return title
}
