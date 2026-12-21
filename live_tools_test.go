package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTurnToolsAndTokens(t *testing.T) {
	var s sessionState
	roots := rootCache{}
	now := time.Unix(1700000000, 0)
	add := func(typ, msg string) {
		s.consume([]byte(liveEvent(now, typ, msg)), roots, false)
	}
	add("session_meta", `{"id":"sensitive-session"}`)
	add("event_msg", `{"type":"task_started","turn_id":"one"}`)
	patch := `{"type":"custom_tool_call","name":"apply_patch","call_id":"sensitive-call","input":"*** Begin Patch\n*** Update File: /sensitive/repo/panel.js\n@@\n+sensitive-text\n*** End Patch"}`
	add("response_item", patch)
	add("response_item", patch)
	if s.Calls != 1 || s.File != "panel.js" || s.Activity != "修改代码" {
		t.Fatal(s.sessionItem)
	}
	add("response_item", `{"type":"function_call","name":"exec_command","call_id":"run","arguments":"{\"cmd\":\"go test ./... -args sensitive-arg\"}"}`)
	if s.Calls != 2 || s.Activity != "运行测试" || s.File != "" {
		t.Fatal(s.sessionItem)
	}
	add("response_item", `{"type":"function_call_output","call_id":"run","output":"sensitive-output"}`)
	if s.File != "panel.js" || s.Activity != "修改代码" {
		t.Fatal("lost overlapping tool", s.sessionItem)
	}
	v, _ := json.Marshal(s.sessionItem)
	if strings.Contains(string(v), "sensitive") {
		t.Fatal("leaked private data")
	}
	add("response_item", `{"type":"custom_tool_call_output","call_id":"sensitive-call"}`)
	add("response_item", `{"type":"function_call","name":"spawn_agent","call_id":"agent"}`)
	if s.Agents != 1 || s.Calls != 3 || s.File != "" {
		t.Fatal(s.sessionItem)
	}
	msg := `{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"output_tokens":250},"last_token_usage":{"input_tokens":100,"output_tokens":10}}}`
	add("event_msg", msg)
	add("event_msg", msg)
	view := s.sessionItem
	s.projectActivity(now.Add(59*time.Second), &view)
	if view.TurnTokens != 110 || view.MinuteTokens != 110 || view.Quiet {
		t.Fatal(view)
	}
	view = s.sessionItem
	s.projectActivity(now.Add(2*time.Minute), &view)
	if view.MinuteTokens != 0 || !view.Quiet {
		t.Fatal(view)
	}
	add("event_msg", `{"type":"turn_aborted","turn_id":"one"}`)
	if s.Finished != 0 {
		t.Fatal("abort is not completion")
	}
	now = now.Add(time.Second)
	add("event_msg", `{"type":"task_started","turn_id":"two"}`)
	add("event_msg", `{"type":"token_count","info":{"total_token_usage":{"input_tokens":1150,"output_tokens":270}}}`)
	if s.Agents != 0 || s.Calls != 0 || s.TurnTokens != 170 {
		t.Fatal(s.sessionItem)
	}
	add("event_msg", `{"type":"task_complete","turn_id":"one"}`)
	if s.State != "running" {
		t.Fatal("stale end")
	}
	add("event_msg", `{"type":"task_complete","turn_id":"two"}`)
	if s.Finished != now.UnixMilli() || s.State != "recent" {
		t.Fatal(s.sessionItem)
	}
}

func TestTurnClaudeSignals(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var s sessionState
	add := func(typ, msg string) {
		s.consume([]byte(fmt.Sprintf(`{"type":%q,"timestamp":%q,"sessionId":"private","message":%s}`, typ, now.UTC().Format(time.RFC3339), msg)), rootCache{}, false)
	}
	add("user", `{"content":"question"}`)
	msg := `{"id":"m","model":"claude","content":[{"type":"tool_use","id":"read","name":"Read","input":{"file_path":"/a/private/README.md"}}],"usage":{"input_tokens":20,"cache_read_input_tokens":6,"output_tokens":8},"stop_reason":"tool_use"}`
	add("assistant", msg)
	add("assistant", msg)
	if s.TurnTokens != 34 || s.Activity != "读取文件" || s.File != "README.md" || s.Calls != 1 {
		t.Fatal(s.sessionItem)
	}
	add("user", `{"content":[{"type":"tool_result","tool_use_id":"read"}]}`)
	add("assistant", `{"id":"m2","content":[{"type":"tool_use","id":"ask","name":"AskUserQuestion","input":{"question":"private"}}]}`)
	if s.State != "waiting" || s.WaitingSince != now.UnixMilli() || s.File != "" {
		t.Fatal(s.sessionItem)
	}
	alerts := sessionAlerts{started: now.Unix() - 1}
	check := func(w, d int) {
		v := s.sessionItem
		s.projectActivity(now, &v)
		list := []sessionItem{v}
		feed := sessionFeed{Active: list}
		if v.State == "recent" {
			feed = sessionFeed{Recent: list}
		}
		ww, dd := alerts.update(&feed, now.Unix())
		if ww != w || dd != d {
			t.Fatalf("got wait %d done %d, expected %d %d", ww, dd, w, d)
		}
	}
	check(1, 0)
	check(0, 0)
	now = now.Add(time.Second)
	add("user", `{"content":[{"type":"tool_result","tool_use_id":"ask"}]}`)
	if s.State != "running" || s.WaitingSince != 0 {
		t.Fatal(s.sessionItem)
	}
	add("assistant", `{"id":"m3","stop_reason":"end_turn","content":[{"type":"text"}]}`)
	check(0, 1)
	check(0, 0)
	alerts = sessionAlerts{started: now.Unix() + 1}
	check(0, 0)
	alerts = sessionAlerts{}
	now = now.Add(70 * time.Second)
	check(0, 0)
	s.Finished = 0
	check(0, 0)
}
