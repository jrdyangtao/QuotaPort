package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func liveEvent(now time.Time, typ, payload string) string {
	return fmt.Sprintf("{\"timestamp\":%q,\"type\":%q,\"payload\":%s}\n", now.UTC().Format(time.RFC3339Nano), typ, payload)
}
func TestSessionTurnLifecycle(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	u := indexFixture(t, home)
	path := filepath.Join(home, ".codex/sessions", now.Format("2006/01/02"), "turn.jsonl")
	initial := liveEvent(now, "session_meta", `{"id":"secret-id","cwd":"/tmp/private/example"}`) +
		liveEvent(now, "event_msg", `{"type":"task_started","turn_id":"1"}`) +
		liveEvent(now, "turn_context", `{"turn_id":"1","model":"gpt-5.4","effort":"high"}`)
	fixtureFile(t, path, initial)
	fixtureFile(t, filepath.Join(home, ".codex", "session_index.jsonl"), `{"id":"secret-id","thread_name":"Private name"}`)
	fixtureFile(t, filepath.Join(home, ".codex", "archived_sessions", "old.jsonl"), strings.ReplaceAll(initial, "secret-id", "archived"))
	var tr sessionTracker
	feed := tr.poll(u, now)
	if feed.Running != 1 || feed.Active[0].Tokens != 0 || feed.Active[0].Name != "example" || feed.Active[0].Effort != "high" || feed.Active[0].Title != "" {
		t.Fatalf("new turn: %+v", feed)
	}
	appendMsg := func(line string) sessionFeed {
		f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		_, e = f.WriteString(line)
		f.Close()
		if e != nil {
			t.Fatal(e)
		}
		return tr.poll(u, now)
	}
	record := liveEvent(now, "event_msg", `{"type":"token_count","info":{"model_context_window":10000,"total_token_usage":{"input_tokens":25000,"output_tokens":1000},"last_token_usage":{"input_tokens":4400,"output_tokens":100,"total_tokens":4500}}}`)
	feed = appendMsg(record)
	if feed.Active[0].Used != 4500 || feed.Active[0].Window != 10000 {
		t.Fatal("context from cumulative usage", feed)
	}
	appendMsg(liveEvent(now, "response_item", `{"type":"function_call","name":"request_user_input","call_id":"call-A","arguments":"private prompt"}`))
	feed = appendMsg(liveEvent(now, "response_item", `{"type":"function_call_output","call_id":"other","output":"private output"}`))
	if feed.Waiting != 1 || feed.Running != 0 {
		t.Fatal("wrong response dismissed waiting", feed)
	}
	feed = appendMsg(liveEvent(now, "response_item", `{"type":"function_call_output","call_id":"call-A"}`))
	if feed.Running != 1 || feed.Waiting != 0 {
		t.Fatal("result not recognized", feed)
	}
	scanFixture(t, u, false)
	tr.index(u.snapshot(now))
	feed = tr.poll(u, now)
	if feed.Running != 1 || len(feed.Recent) != 0 || feed.Active[0].Tokens != 4500 {
		t.Fatalf("overlay %+v", feed)
	}
	raw, _ := json.Marshal(feed)
	for _, s := range []string{"/tmp/private", "secret-id", "Private name", "call-A", "private prompt", "private output"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("sensitive data exported", s)
		}
	}
	u.config.SessionTitles = true
	if tr.poll(u, now).Active[0].Title != "Private name" {
		t.Fatal("opt-in title missing")
	}
	done := liveEvent(now, "event_msg", `{"type":"task_complete","turn_id":"1"}`)
	if appendMsg(done[:18]).Running != 1 {
		t.Fatal("partial line")
	}
	feed = appendMsg(done[18:])
	if feed.Running != 0 || len(feed.Recent) != 1 || feed.Recent[0].State != "recent" {
		t.Fatal("end", feed)
	}
	if appendMsg(record).Running != 0 {
		t.Fatal("usage after completion reopened turn")
	}
	appendMsg(liveEvent(now, "event_msg", `{"type":"task_started","turn_id":"2"}`))
	if appendMsg(done).Running != 1 {
		t.Fatal("old turn ended new run")
	}
	if tr.poll(u, now.Add(11*time.Minute)).Running != 0 {
		t.Fatal("stale task")
	}
	scanFixture(t, u, false)
	if tr.poll(u, now).Running != 1 {
		t.Fatal("recovery")
	}
	if appendMsg(liveEvent(now, "event_msg", `{"type":"turn_aborted","turn_id":"2"}`)).Running != 0 {
		t.Fatal("abort")
	}
	fixtureFile(t, path, initial)
	if tr.poll(u, now).Running != 1 {
		t.Fatal("truncation")
	}
	u.config.Paused = true
	if s := tr.poll(u, now); len(s.Active)+len(s.Recent) != 0 {
		t.Fatal("paused", s)
	}
}
func TestSessionClaude(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var s sessionState
	parse := func(line string) {
		s.consume([]byte(`{"timestamp":"`+now+`","cwd":"/dev/proj","sessionId":"c",`+line+`}`), rootCache{}, true)
	}
	parse(`"type":"custom-title","customTitle":"Demo"`)
	parse(`"type":"user","message":{"content":"private prompt"}`)
	if s.State != "running" || s.Title != "Demo" {
		t.Fatal("prompt", s)
	}
	parse(`"type":"assistant","perTurnEffort":"high","message":{"model":"claude-sonnet-4-6","stop_reason":"tool_use","content":[{"type":"tool_use","name":"AskUserQuestion","id":"q"}],"usage":{"input_tokens":300,"cache_read_input_tokens":700,"context_window":10000}}`)
	if s.State != "waiting" || s.Used != 1000 || s.Effort != "high" {
		t.Fatal("ask", s)
	}
	parse(`"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q","content":"secret"}]}`)
	if s.State != "running" {
		t.Fatal("answer", s)
	}
	parse(`"type":"assistant","message":{"stop_reason":"end_turn","model":"claude-sonnet-4-6"}`)
	parse(`"type":"user","isMeta":true,"message":{"content":"meta"}`)
	parse(`"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q"}]}`)
	parse(`"type":"assistant","isSidechain":true,"message":{"stop_reason":"tool_use"}`)
	if s.State != "recent" {
		t.Fatal("completed", s)
	}
	parse(`"type":"user","message":{"content":"again"}`)
	parse(`"type":"user","message":{"content":"[Request interrupted by user]"}`)
	if s.State != "recent" {
		t.Fatal("interrupt", s)
	}
}
func TestSessionWorker(t *testing.T) {
	home := t.TempDir()
	commands := make(chan usageCommand, 5)
	updates := make(chan usageUpdate, 16)
	defer close(commands)
	go monitorPricedUsage(filepath.Join(home, "support"), home, commands, updates, nil)
	wait := func(n int) {
		t.Helper()
		timeout := time.After(7 * time.Second)
		for {
			select {
			case v := <-updates:
				if v.sessions != nil && v.sessions.Running == n {
					return
				}
			case <-timeout:
				t.Fatalf("worker running count never reached %d", n)
			}
		}
	}
	wait(0)
	now := time.Now()
	fixtureFile(t, filepath.Join(home, ".codex", "sessions", now.Format("2006/01/02"), "run.jsonl"),
		liveEvent(now, "session_meta", `{"id":"background"}`)+liveEvent(now, "event_msg", `{"type":"task_started"}`))
	wait(1)
	cfg := defaultUsage()
	cfg.DisableSessions = true
	commands <- usageCommand{Action: "usageSave", Config: cfg}
	wait(0)
}

func TestSessionAppNames(t *testing.T) {
	home := t.TempDir()
	u := indexFixture(t, home)
	path := filepath.Join(home, ".codex", "state_5.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db := &usageDB{}
	if sqlNative.open(path, &db.handle) != 0 {
		t.Fatal("fixture open")
	}
	if db.exec("CREATE TABLE threads(id TEXT,name TEXT,title TEXT,updated_at INTEGER)") != nil ||
		db.exec("INSERT INTO threads VALUES ('a','Demo','sensitive',1),('b',NULL,'secret',2)") != nil {
		t.Fatal("fixture initialization")
	}
	db.close()
	before, _ := os.ReadFile(path)
	t0 := time.Now()
	var tr sessionTracker
	tr.poll(u, t0)
	if tr.title(identity("Codex", "a")) != "" {
		t.Fatal("default should not read names")
	}
	u.config.SessionTitles = true
	tr.poll(u, t0)
	if tr.title(identity("Codex", "a")) != "Demo" || tr.title(identity("Codex", "b")) != "" {
		t.Fatal("name column fallback", tr.names)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("source changed")
	}
	u.config.SessionTitles = false
	tr.poll(u, t0)
	if len(tr.names)+len(tr.titles) != 0 {
		t.Fatal("disabled titles still cached")
	}
}

func TestSessionResumeAndDuplicate(t *testing.T) {
	home := t.TempDir()
	u := indexFixture(t, home)
	now := time.Now()
	data := liveEvent(now, "session_meta", `{"id":"same","cwd":"/dev/demo"}`) + liveEvent(now, "event_msg", `{"type":"task_started"}`)
	for _, dir := range []string{"sessions/a", "sessions/b", "archived_sessions"} {
		fixtureFile(t, filepath.Join(home, ".codex", dir, "turn.jsonl"), data)
	}
	scanFixture(t, u, false)
	var tr sessionTracker
	if tr.poll(u, now).Running != 1 {
		t.Fatal("duplicate session")
	}
	u.config.Projects["/dev/demo"] = ProjectRule{Hidden: true}
	if tr.poll(u, now).Running != 0 {
		t.Fatal("hidden project")
	}
	u.config.Projects["/dev/demo"] = ProjectRule{Alias: "Test"}
	if feed := tr.poll(u, now); feed.Running != 1 || feed.Active[0].Name != "Test" {
		t.Fatal("project alias", feed)
	}
	u.config.Codex = false
	scanFixture(t, u, false)
	if tr.poll(u, now).Running != 0 {
		t.Fatal("disabled source")
	}
}

func TestTemporaryReviewerDoesNotCountAsCurrent(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	u := indexFixture(t, home)
	for i, x := range []struct{ meta, model string }{
		{"", "codex-auto-view"},
		{"", "codex-auto-review"},
		{"", "openai/CODEX_AUTO_REVIEW-2026-01"},
		{`,"source":{"subagent":"review"}`, "gpt-5.4"},
		{`,"originator":"codex-auto-view"`, "gpt-5.4"},
		{"", "gpt-5.4"},
	} {
		path := filepath.Join(home, ".codex/sessions", now.Format("2006/01/02"), fmt.Sprintf("session-%d.jsonl", i))
		data := liveEvent(now, "session_meta", fmt.Sprintf(`{"id":"s%d","cwd":"/tmp/test"%s}`, i, x.meta)) +
			liveEvent(now, "event_msg", `{"type":"task_started","turn_id":"1"}`) +
			liveEvent(now, "turn_context", fmt.Sprintf(`{"turn_id":"1","model":"%s"}`, x.model)) +
			liveEvent(now, "event_msg", `{"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"output_tokens":5},"last_token_usage":{"input_tokens":10,"output_tokens":5}}}`)
		if i == 0 {
			data += liveEvent(now, "response_item", `{"type":"function_call","name":"request_user_input","call_id":"x"}`)
		}
		fixtureFile(t, path, data)
	}
	var tracker sessionTracker
	scanFixture(t, u, false)
	tracker.index(u.snapshot(now))
	for _, titles := range []bool{false, true} {
		u.config.SessionTitles = titles
		got := tracker.poll(u, now)
		if got.Running != 1 || got.Waiting != 0 || len(got.Active) != 1 || got.Active[0].ID != identity("Codex", "s5") {
			t.Fatalf("temporary reviewer in live feed %+v", got)
		}
	}
	if len(u.events) != 6 {
		t.Fatal("usage records changed", len(u.events))
	}
}
