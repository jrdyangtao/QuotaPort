package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// This overlay is disposable. Reuse the ledger's delta and deduplication
// rules without inserting events into SQLite a second time.
type turnActivity struct {
	Activity, File                                   string
	Calls, Agents                                    int
	TurnTokens, MinuteTokens, WaitingSince, Finished int64
	Quiet                                            bool
}
type activityCall struct {
	label, file string
	seq         int
}
type turnCounter struct {
	cursor usageCursor
	seen   map[string]bool
	open   map[string]activityCall
	values map[string]usagePoint
}
type usagePoint struct{ at, n int64 }

func (s *sessionState) countLine(raw []byte, roots rootCache) {
	id, r := s.counter.cursor.parse(raw, roots)
	if id == "" || s.Started == 0 || r.At < s.Started || s.State == "recent" {
		return
	}
	if s.counter.values == nil {
		s.counter.values = map[string]usagePoint{}
	}
	prev := s.counter.values[id]
	s.TurnTokens += r.total() - prev.n
	s.counter.values[id] = usagePoint{r.At, r.total()}
}
func (s *sessionState) projectActivity(now time.Time, v *sessionItem) {
	t := now.UnixMilli()
	for _, p := range s.counter.values {
		if t-p.at < 60000 && p.at <= t {
			v.MinuteTokens += p.n
		}
	}
	v.Quiet = v.State == "running" && t-s.Last >= 120000
	v.WaitingSince /= 1000
	v.Finished /= 1000
}
func baseName(path string) string {
	if path == "" || strings.Contains(path, "://") || strings.ContainsAny(path, "\r\n\x00") {
		return ""
	}
	name := filepath.Base(strings.ReplaceAll(path, "\\", "/"))
	if name == "." || name == ".." || name == "/" || len([]rune(name)) > 100 {
		return ""
	}
	for _, ch := range name {
		if unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) {
			return ""
		}
	}
	return name
}
func patchFile(input string) string {
	for _, line := range strings.SplitN(input, "\n", 6) {
		for _, op := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: "} {
			if strings.HasPrefix(line, op) {
				return baseName(strings.TrimPrefix(line, op))
			}
		}
	}
	return ""
}
func toolInfo(name string, args json.RawMessage) (string, string) {
	name = strings.TrimPrefix(strings.ToLower(name), "functions.")
	var a struct {
		Path, Cmd, Command, Patch string
		File                      string `json:"file_path"`
		Notebook                  string `json:"notebook_path"`
	}
	// Decode only the few fields needed to classify a tool. Raw arguments,
	// patches, prompt text and command output never enter a view or database.
	if len(args) > 0 && args[0] == '"' {
		var text string
		if json.Unmarshal(args, &text) == nil {
			if name == "apply_patch" && !strings.HasPrefix(text, "{") {
				return "修改代码", patchFile(text)
			}
			args = []byte(text)
		}
	}
	if bytes.HasPrefix(args, []byte("{")) {
		_ = json.Unmarshal(args, &a)
	}
	file := baseName(first(a.File, a.Path, a.Notebook))
	switch name {
	case "read", "read_file", "view_image", "open_file":
		return "读取文件", file
	case "edit", "multiedit", "notebookedit", "edit_file", "replace":
		return "编辑文件", file
	case "write", "write_file", "create_file":
		return "写入文件", file
	case "apply_patch":
		return "修改代码", first(file, patchFile(a.Patch))
	case "glob", "grep", "list_dir", "grep_files", "search":
		return "搜索代码", ""
	case "websearch", "webfetch", "web_search", "web_search_call":
		return "查询网页", ""
	case "spawn_agent", "agent", "task", "collab_agent_spawn":
		return "派发子任务", ""
	case "wait_agent", "wait":
		return "等待子代理", ""
	case "askuserquestion", "request_user_input", "request_user_input_async":
		return "等待输入", ""
	case "exec_command", "shell", "bash", "powershell", "shell_command", "write_stdin":
		cmd := strings.TrimSpace(first(a.Cmd, a.Command))
		for _, prefix := range []string{"go test", "npm test", "npm run test", "pytest", "python -m pytest", "python3 -m pytest", "cargo test", "swift test", "pnpm test", "bun test", "yarn test"} {
			if cmd == prefix || strings.HasPrefix(cmd, prefix+" ") {
				return "运行测试", ""
			}
		}
		if strings.HasPrefix(cmd, "rg ") || strings.HasPrefix(cmd, "grep ") {
			return "搜索代码", ""
		}
		if strings.HasPrefix(cmd, "cat ") && len(strings.Fields(cmd)) == 2 && !strings.ContainsAny(cmd, "|&;<>\n$`") {
			return "读取文件", baseName(strings.Trim(strings.Fields(cmd)[1], "'\""))
		}
		return "执行命令", ""
	}
	return "调用工具", ""
}
func (s *sessionState) openCall(id, name string, args json.RawMessage, ts int64) {
	if s.State != "running" && s.State != "waiting" {
		return
	}
	if id == "" {
		id = identity(name, ts)
	}
	k := identity(id)
	if s.counter.seen == nil {
		s.counter.seen = map[string]bool{}
		s.counter.open = map[string]activityCall{}
	}
	if _, ok := s.counter.seen[k]; ok {
		return
	}
	label, file := toolInfo(name, args)
	s.Calls++
	if label == "派发子任务" {
		s.Agents++
	}
	a := activityCall{label, file, s.Calls}
	s.counter.seen[k] = true
	s.counter.open[k] = a
	s.Activity, s.File = label, file
	if label == "等待输入" {
		s.question(id, true, ts)
	}
}
func (s *sessionState) closeCall(id string, ts int64) {
	s.question(id, false, ts)
	k := identity(id)
	if _, ok := s.counter.open[k]; !ok {
		return
	}
	delete(s.counter.open, k)
	next := activityCall{label: "处理结果"}
	for _, other := range s.counter.open {
		if other.seq > next.seq {
			next = other
		}
	}
	s.Activity, s.File = next.label, next.file
}
func (s *sessionState) stage(label string) {
	if s.State == "running" && len(s.counter.open) == 0 {
		s.Activity, s.File = label, ""
	}
}

// Only notify on explicit completion, never on expiry, abort or a stale
// session discovered during startup. Keep notification text anonymous.
type sessionAlerts struct {
	started int64
	seen    map[string]int64
}

func (a *sessionAlerts) update(feed *sessionFeed, now int64) (waiting, done int) {
	if a.seen == nil {
		a.seen = map[string]int64{}
	}
	for k, t := range a.seen {
		if now-t > 3600 {
			delete(a.seen, k)
		}
	}
	for _, v := range feed.Active {
		if v.State != "waiting" || v.WaitingSince < a.started || now-v.WaitingSince > 60 {
			continue
		}
		k := identity(v.ID, "waiting", v.WaitingSince)
		if a.seen[k] == 0 {
			a.seen[k] = now
			waiting++
		}
	}
	for _, v := range feed.Recent {
		if v.Finished == 0 || v.Finished < a.started || now-v.Finished > 60 {
			continue
		}
		k := identity(v.ID, "done", v.Started, v.Finished)
		if a.seen[k] == 0 {
			a.seen[k] = now
			done++
		}
	}
	return
}
