package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMenuOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings", "menu.json")
	opt := readOptions(path)
	if opt.Mode != "five" || opt.Sort != "five" || opt.ShowMain || opt.ShowDock {
		t.Fatal("defaults", opt)
	}
	opt = MenuOptions{Mode: "week", Sort: "server", ShowMain: true, ShowDock: true}
	if opt.save(path) != nil || !reflect.DeepEqual(readOptions(path), opt) {
		t.Fatal("could not restore preferences")
	}
	bad := opt
	bad.Mode = "unsupported"
	if bad.save(path) == nil || !reflect.DeepEqual(readOptions(path), opt) {
		t.Fatal("bad setting accepted")
	}
}

func TestTrayState(t *testing.T) {
	now := int64(1700000000)
	s := trayState{Options: defaults()}
	prefs := Preferences{Sites: []Site{{Root: "https://private.example", Remember: true}}, Minutes: 5}
	s.accept(incoming{Event: "ready", Prefs: prefs, HasKey: true}, now)
	if !s.Connected || s.due(now+299) || !s.due(now+300) {
		t.Fatal("refresh timing")
	}
	s.Busy = true
	if s.due(now + 301) {
		t.Fatal("scheduled twice")
	}
	s.accept(incoming{Event: "progress", Done: 2, Total: 5}, now)
	if s.Progress != "2 / 5" || !s.Busy {
		t.Fatal("progress")
	}
	rows := []Row{
		{ID: 1, Five: &Window{52.25, now + 5}, Week: &Window{12, now + 12}},
		{ID: 2, Five: &Window{98, now + 10}, Week: &Window{0, now + 12}},
		{ID: 3, Five: &Window{98, now + 10}, Duplicate: true},
		{ID: 4, Five: &Window{98, now + 10}, Week: &Window{33, now + 12}, Problem: "failed"},
		{ID: 5, Five: &Window{42, now - 10}},
	}
	s.accept(incoming{Event: "snapshot", HasKey: true, Notes: map[string]int64{"1": 12345}, Reason: "refresh", Rows: rows, Prefs: prefs, Time: now}, now)
	for mode, want := range map[string]string{"icon": "", "five": "150.25%", "week": "12%", "both": "150.25% / 12%"} {
		s.Options.Mode = mode
		if s.label(now) != want {
			t.Error(mode, s.label(now))
		}
	}
	s.Options.Mode = "both"
	if s.label(now+5) != "98% / 12%" || s.label(now+12) != "— / —" {
		t.Fatal("expired totals")
	}
	if s.Progress != "" || s.Busy || s.Notes["1"] != 12345 {
		t.Fatal("snapshot")
	}
	s.accept(incoming{Event: "failure", Message: "offline"}, now+1)
	if s.At != now || !strings.Contains(s.label(now+1), "!") || len(s.Rows) != 5 {
		t.Fatal("snapshot lost")
	}
	data, _ := json.Marshal(s)
	if strings.Contains(string(data), "private.example") || strings.Contains(string(data), "remember") {
		t.Fatal("private settings exposed to popover")
	}
	prefs.Minutes = 0
	s.accept(incoming{Event: "snapshot", HasKey: true, Notes: map[string]int64{"1": 12345}, Reason: "refresh", Rows: rows, Prefs: prefs, Time: now}, now)
	if s.due(now + 99999) {
		t.Fatal("manual refresh ignored")
	}
	s.accept(incoming{Event: "forgotten"}, now)
	if s.At != 0 || s.Rows != nil || s.label(now) != "" || s.Options.Mode != "both" {
		t.Fatal("forget")
	}
}
func TestViewIsolation(t *testing.T) {
	for _, doc := range []string{document(), panelDocument()} {
		if strings.Contains(doc, "%%APP%%") || strings.Contains(doc, "%%HASH%%") || !strings.Contains(doc, "window.receive") {
			t.Fatal("embedding")
		}
	}
	if strings.Contains(panelDocument(), "messageHandlers.quota") || strings.Contains(panelDocument(), "type=\"password\"") {
		t.Fatal("credential entry inside quick panel")
	}
}

func TestMenuOptionsCollapsedSites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "menu.json")
	sites := []SiteStatus{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	m := defaults().foldSites(sites, []string{"a", "a", "c", "other"}, true)
	if m.save(path) != nil || !reflect.DeepEqual(readOptions(path).Collapsed, []string{"a", "c"}) {
		t.Fatal("fold persistence or invalid site", m)
	}
	n := readOptions(path).foldSites(sites, []string{"a", "b"}, false)
	if !reflect.DeepEqual(n.Collapsed, []string{"c"}) {
		t.Fatal("scope", n)
	}
	n.retainSites([]Site{{ID: "a"}})
	if len(n.Collapsed) != 0 {
		t.Fatal("site removal")
	}
}
