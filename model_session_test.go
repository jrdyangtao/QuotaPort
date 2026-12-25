package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestModelTrackIncremental(t *testing.T) {
	home := t.TempDir()
	a := filepath.Join(home, "work/sessions/rollout.jsonl")
	b := filepath.Join(home, "other/archived_sessions/copy.jsonl")
	const start = `{"timestamp":"2026-06-01T00:00:01Z","type":"session_meta","payload":{"id":"same","model_provider":"bridge","instructions":"PRIVATE PROMPT"}}
{"timestamp":"2026-06-01T00:00:02Z","type":"turn_context","payload":{"model":"alpha","collaboration_mode":{"settings":{"reasoning_effort":"high"}}}}
{"timestamp":"2026-06-01T00:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":200000}}}
{"timestamp":"2026-06-01T00:00:04Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"beta","reasoning_effort":"low"}}}
`
	const tail = `{"timestamp":"2026-06-01T00:00:05Z","type":"turn_context","payload":{"model":"beta","effort":"low"}}
{"timestamp":"2026-06-01T00:00:06Z","type":"turn_context","payload":{"model":"alpha","reasoning_effort":"high"}}
{"timestamp":"2026-06-01T00:00:07Z","type":"turn_context","payload":{"model":"beta","effort":"low"}}
{"timestamp":"2026-06-01T00:00:08Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":64000}}}
{"timestamp":"2026-06-01T00:00:09Z","type":"event_msg","payload":{"type":"user_message","message":"PRIVATE TEXT sk-injected"}}
`
	fixtureFile(t, a, start+tail[:30])
	fixtureFile(t, b, start)
	fixtureFile(t, filepath.Join(home, "other/sessions/new.jsonl"), "")
	u := indexFixture(t, home)
	cfg := u.config
	cfg.CodexHomes = []string{"~/work", "~/other"}
	if err := u.save(cfg, false); err != nil {
		t.Fatal(err)
	}
	if !scanFixture(t, u, false) || scanFixture(t, u, false) || len(u.modelSessions()) != 2 || len(u.events) != 0 {
		t.Fatal("wrong initial scan")
	}
	u.db.close()
	u = indexFixture(t, home)
	fixtureFile(t, a, start+tail)
	if !scanFixture(t, u, false) || scanFixture(t, u, false) {
		t.Fatal("missed metadata-only update")
	}
	rows := u.modelSessions()
	r := rows[0]
	if r.Session != identity("Codex", "same") || r.Provider != "bridge" || r.Model != "beta" || r.Window != 64000 || r.Effort != "low" || r.Home == rows[1].Home || len(r.Changes) != 7 {
		t.Fatalf("bad evidence: %+v", rows)
	}
	for i, c := range r.Changes {
		if c.Applied != (i < 2) {
			t.Fatalf("stale attribution %d: %+v", i, c)
		}
	}
	now := time.UnixMilli(r.At)
	s := u.snapshot(now)
	if n, latest := s.modelAlerts(now); n != 5 || latest != r.At {
		t.Fatal(n, latest)
	}
	if n, _ := s.modelAlerts(now.Add(25 * time.Hour)); n != 0 {
		t.Fatal("expired alert")
	}
	scanFixture(t, u, true)
	if len(u.modelSessions()[0].Changes) != 7 {
		t.Fatal("replayed changes")
	}
	raw, _ := json.Marshal(u.cursors)
	if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "sk-injected") {
		t.Fatal("body persisted")
	}
	if err := u.save(u.config, true); err != nil || len(u.modelSessions()) != 0 {
		t.Fatal("clear", err)
	}
}

func TestModelStaleSettingsAndSecretMetadata(t *testing.T) {
	c := usageCursor{}
	for _, line := range []string{
		`{"timestamp":"2026-03-01T00:00:01Z","type":"session_meta","payload":{"id":"hidden","model_provider":"sk-do-not-save"}}`,
		`{"timestamp":"2026-03-01T00:00:02Z","type":"turn_context","payload":{"model":"alpha","effort":"medium"}}`,
		`{"timestamp":"2026-03-01T00:00:03Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"beta"}}}`,
		`{"timestamp":"2026-03-01T01:00:00Z","type":"turn_context","payload":{"model":"beta"}}`,
		`{"timestamp":"2026-03-01T01:00:02Z","type":"turn_context","payload":{"model":"sk-do-not-save"}}`,
	} {
		c.parse([]byte(line), rootCache{})
	}
	raw, _ := json.Marshal(c)
	if len(c.Track.Changes) != 1 || c.Track.Changes[0].Applied || strings.Contains(string(raw), "do-not-save") {
		t.Fatal("stale or sensitive evidence")
	}
}
