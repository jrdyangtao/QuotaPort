package main

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Keep the evidence in the same transaction as the byte offset. Only explicit
// setting applications immediately preceding a turn can explain its changes.
type modelChange struct {
	At                   int64
	Field, Before, After string
	Applied              bool
}
type modelTrack struct {
	Model, Effort, Provider, Home string
	Reported                      string
	Window, At, PendingAt         int64
	PendingModel, PendingEffort   string
	Changes                       []modelChange
}
type sessionEvidence struct {
	Session, Model, Effort, Provider, Home, Reported string
	At, Window                                       int64
	Changes                                          []modelChange
}

var modelSlug = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,95}$`)

func safeSlug(v string) string {
	low := strings.ToLower(v)
	if !modelSlug.MatchString(v) || strings.Contains(low, "sk-") || strings.Contains(low, "bearer") || strings.Contains(v, "://") || strings.Contains(low, "apikey") {
		return ""
	}
	return v
}
func knownEffort(v string) string {
	switch v {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return v
	}
	return ""
}
func codexRoot(path string) string {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		switch filepath.Base(dir) {
		case "sessions", "archived_sessions":
			return identity(filepath.Dir(dir))[:10]
		}
	}
	return identity(filepath.Dir(path))[:10]
}
func (c *usageCursor) observe(l usageLine, at int64) {
	if at == 0 || at < c.Fork {
		return
	}
	p := l.Payload
	if l.Type == "session_meta" {
		c.Track.Provider = safeSlug(p.Provider)
		return
	}
	if l.Type != "turn_context" && l.Type != "event_msg" {
		return
	}
	t := &c.Track
	change := func(field, old, next string, applied bool) {
		if old == "" || old == next {
			return
		}
		t.Changes = append(t.Changes, modelChange{at, field, old, next, applied})
		if len(t.Changes) > 24 {
			t.Changes = t.Changes[1:]
		}
	}
	if l.Type == "turn_context" {
		// Suppress only tightly adjacent matching settings. The actor is unknown.
		if at < t.PendingAt || at-t.PendingAt > int64(10*time.Minute/time.Millisecond) {
			t.PendingModel, t.PendingEffort = "", ""
		}
		m := safeSlug(p.Model)
		e := knownEffort(p.Collaboration.Settings.Effort)
		if e == "" {
			e = knownEffort(p.Reasoning)
		}
		if e == "" {
			e = knownEffort(p.Effort)
		}
		if m != "" {
			change("模型", t.Model, m, m == t.PendingModel)
			t.Model = m
		}
		if e != "" {
			change("推理", t.Effort, e, e == t.PendingEffort)
			t.Effort = e
		}
		t.PendingModel, t.PendingEffort = "", ""
		t.At = at
	} else if p.Type == "thread_settings_applied" {
		t.PendingAt = at
		t.PendingModel = safeSlug(p.Settings.Model)
		t.PendingEffort = knownEffort(p.Settings.Effort)
	} else if p.Type == "token_count" && p.Info != nil {
		m := safeSlug(p.Model)
		if m == "" {
			m = safeSlug(p.Info.Model)
		}
		if m != "" {
			if t.Model == "" {
				change("计量模型", t.Reported, m, false)
			}
			t.Reported = m
			t.At = at
		}
		if n := p.Info.Window; n > 0 && n <= 1e10 {
			if t.Window > 0 {
				change("上下文", strconv.FormatInt(t.Window, 10), strconv.FormatInt(n, 10), false)
			}
			t.Window = n
			t.At = at
		}
	}
}
func (u *usageIndex) modelSessions() []sessionEvidence {
	byID := map[string]sessionEvidence{}
	for id := range u.modelFiles {
		c := u.cursors[id]
		t := c.Track
		if t.At == 0 {
			continue
		}
		key := t.Home + c.Session
		if old, ok := byID[key]; ok && (old.At > t.At || old.At == t.At && len(old.Changes) >= len(t.Changes)) {
			continue
		}
		byID[key] = sessionEvidence{Session: c.Session, Model: t.Model, Effort: t.Effort, Provider: t.Provider, Home: t.Home, Reported: t.Reported, At: t.At, Window: t.Window, Changes: t.Changes}
	}
	rows := make([]sessionEvidence, 0, len(byID))
	for _, row := range byID {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].At == rows[j].At {
			return rows[i].Home+rows[i].Session < rows[j].Home+rows[j].Session
		}
		return rows[i].At > rows[j].At
	})
	return rows[:min(len(rows), 500)]
}
func (s *usageSnapshot) modelAlerts(now time.Time) (int, int64) {
	if s.Config.Paused {
		return 0, 0
	}
	count := 0
	var latest int64
	for _, r := range s.Models {
		for _, e := range r.Changes {
			if !e.Applied && e.At >= now.Add(-24*time.Hour).UnixMilli() && e.At <= now.UnixMilli() {
				count++
				latest = max(latest, e.At)
			}
		}
	}
	return count, latest
}
