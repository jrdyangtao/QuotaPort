package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Session activity is transient. It never updates ledger counters or writes
// questions, tool results, titles, or raw session identifiers to the database.
const sessionTTL = 10 * time.Minute
const maxSessionLine = 2 << 20

type sessionItem struct {
	Bot       string `json:",omitempty"`
	ChatTitle string `json:",omitempty"`
	turnActivity
	ID, Tool, Name, Title, Model, Effort, State string
	Started, Last, Used, Window                 int64
	Tokens                                      int64
	Models                                      int
}
type sessionFeed struct {
	Running, Waiting int
	Active, Recent   []sessionItem
}
type sessionState struct {
	sessionItem
	counter       turnCounter
	project, turn string
	pending       map[string]bool
	boundary      int64
	skipCommand   bool
	autoReview    bool
}
type activityLine struct {
	Type, Timestamp, SessionID, Cwd, Subtype, Effort, PerTurnEffort string
	IsMeta, IsSidechain, IsCompactSummary, IsApiErrorMessage        bool
	CustomTitle                                                     string `json:"customTitle"`
	AITitle                                                         string `json:"aiTitle"`
	Payload                                                         struct {
		ID, Type, Cwd, Name, Model, Effort, Originator string
		AgentRole                                      string          `json:"agent_role"`
		Source                                         json.RawMessage `json:"source"`
		Arguments, Input                               json.RawMessage
		ReasoningEffort                                string `json:"reasoning_effort"`
		Turn                                           string `json:"turn_id"`
		Call                                           string `json:"call_id"`
		Info                                           *struct {
			Last   *tokenCounts `json:"last_token_usage"`
			Window int64        `json:"model_context_window"`
			Model  string
		}
	}
	Message struct {
		Model   string
		Stop    string `json:"stop_reason"`
		Content json.RawMessage
		Usage   *struct {
			In     int64 `json:"input_tokens"`
			Read   int64 `json:"cache_read_input_tokens"`
			Write  int64 `json:"cache_creation_input_tokens"`
			Window int64 `json:"context_window"`
		}
	}
}

// These transient Codex reviewers have their own token records. Suppress
// only their activity, never their usage or an ordinary parent conversation.
func temporaryReviewer(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.ReplaceAll(name, "_", "-")
	for _, prefix := range []string{"codex-auto-view", "codex-auto-review"} {
		if name == prefix || strings.HasPrefix(name, prefix+"-") || strings.HasPrefix(name, prefix+":") {
			return true
		}
	}
	return false
}
func reviewerSource(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var source string
	if json.Unmarshal(raw, &source) == nil {
		return temporaryReviewer(source)
	}
	var data struct {
		Subagent json.RawMessage `json:"subagent"`
	}
	if json.Unmarshal(raw, &data) != nil || len(data.Subagent) == 0 {
		return false
	}
	if json.Unmarshal(data.Subagent, &source) == nil {
		return source == "review" || temporaryReviewer(source)
	}
	var sub struct {
		Review json.RawMessage `json:"review"`
		Other  string          `json:"other"`
	}
	return json.Unmarshal(data.Subagent, &sub) == nil && (len(sub.Review) > 0 && string(sub.Review) != "null" || temporaryReviewer(sub.Other))
}

func activityEffort(s string) string {
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return s
	}
	return ""
}
func shortTitle(v string) string {
	v = strings.Join(strings.Fields(v), " ")
	if len([]rune(v)) > 70 {
		return string([]rune(v)[:69]) + "…"
	}
	return v
}
func (s *sessionState) begin(ts int64, turn string) {
	s.turnActivity = turnActivity{Activity: "处理请求"}
	s.counter = turnCounter{cursor: s.counter.cursor}
	s.State = "running"
	s.Started = ts
	s.turn = turn
	s.boundary = ts
	s.pending = nil
	s.Effort = ""
}
func (s *sessionState) end(ts int64) {
	s.State = "recent"
	s.Activity, s.File, s.WaitingSince = "", "", 0
	s.pending = nil
	s.boundary = ts
}
func (s *sessionState) question(id string, open bool, ts int64) {
	if id == "" || len(id) > 256 {
		return
	}
	if open {
		if s.pending == nil {
			s.pending = map[string]bool{}
		}
		if len(s.pending) < 32 {
			s.pending[identity(id)] = true
		}
		if s.State != "waiting" {
			s.WaitingSince = ts
		}
		s.State = "waiting"
	} else {
		delete(s.pending, identity(id))
		if len(s.pending) == 0 && s.State == "waiting" {
			s.State = "running"
			s.WaitingSince = 0
		}
	}
}
func (s *sessionState) context(used, limit int64) {
	if used > 0 && limit > 0 && used < 1e12 && limit < 1e12 {
		s.Used = used
		s.Window = limit

	}
}
func (s *sessionState) consume(raw []byte, roots rootCache, titles bool) {
	if len(raw) > maxSessionLine {
		return
	}
	var l activityLine
	if json.Unmarshal(raw, &l) != nil || l.IsSidechain {
		return
	}
	p := l.Payload
	ts := eventTime(l.Timestamp)
	if l.Type == "session_meta" {
		if p.ID != "" {
			id := identity("Codex", p.ID)
			if s.ID != id {
				*s = sessionState{sessionItem: sessionItem{ID: id, Tool: "Codex"}}
			}
		}
		s.autoReview = temporaryReviewer(p.Originator) || temporaryReviewer(p.AgentRole) || temporaryReviewer(p.Name) || temporaryReviewer(p.Model) || reviewerSource(p.Source)
		s.countLine(raw, roots)
		if p.Cwd != "" {
			s.project = roots.root(p.Cwd)
		}
		if p.Model != "" {
			s.Model = modelName(p.Model)
		}
		return
	}
	if l.SessionID != "" {
		id := identity("Claude", l.SessionID)
		if s.ID != id {
			*s = sessionState{sessionItem: sessionItem{ID: id, Tool: "Claude Code"}}
		}
		if l.Cwd != "" {
			s.project = roots.root(l.Cwd)
		}
		if titles {
			if l.Type == "custom-title" {
				s.Title = shortTitle(l.CustomTitle)
			}
			if l.Type == "ai-title" && s.Title == "" {
				s.Title = shortTitle(l.AITitle)
			}
		}
	}
	if l.Type == "turn_context" && ts == 0 && s.State == "running" {
		ts = s.Last
	}
	if ts == 0 || ts < s.boundary {
		return
	}
	switch l.Type {
	case "event_msg", "turn_context", "response_item", "compacted":
		s.Tool = "Codex"
		if p.Turn != "" && s.turn != "" && p.Turn != s.turn && p.Type != "task_started" && p.Type != "turn_started" && l.Type != "turn_context" {
			return
		}
		if l.Type == "turn_context" {
			if p.Cwd != "" {
				s.project = roots.root(p.Cwd)
			}
			if s.State == "" || p.Turn != "" && s.turn != p.Turn {
				s.begin(ts, p.Turn)
			}
			if p.Model != "" {
				s.Model = modelName(p.Model)
			}
			s.Effort = activityEffort(p.Effort)
			if s.Effort == "" {
				s.Effort = activityEffort(p.ReasoningEffort)
			}
		}
		if l.Type == "compacted" || p.Type == "context_compacted" {
			s.Used = 0
			s.Window = 0
		}
		switch p.Type {
		case "task_started", "turn_started":
			if s.State != "running" || s.turn == "" || p.Turn != s.turn {
				s.begin(ts, p.Turn)
			}
		case "task_complete", "task_completed", "turn_complete", "turn_completed":
			if s.Finished == 0 {
				s.Finished = ts
			}
			s.end(ts)
		case "turn_aborted", "turn_failed", "task_aborted", "shutdown_complete":
			s.end(ts)
		case "user_message":
			if s.State == "" || s.State == "recent" {
				s.begin(ts, p.Turn)
			}
		case "function_call", "custom_tool_call":
			args := p.Arguments
			if len(args) == 0 {
				args = p.Input
			}
			s.openCall(p.Call, p.Name, args, ts)
		case "function_call_output", "custom_tool_call_output", "exec_command_end", "patch_apply_end", "mcp_tool_call_end":
			s.closeCall(p.Call, ts)
		case "exec_command_begin":
			s.openCall(p.Call, "exec_command", nil, ts)
		case "patch_apply_begin":
			s.openCall(p.Call, "apply_patch", nil, ts)
		case "agent_reasoning", "reasoning", "agent_reasoning_delta":
			s.stage("分析中")
		case "message", "agent_message", "agent_message_delta":
			s.stage("生成回复")
		case "web_search_call", "web_search_begin":
			s.stage("查询网页")
		case "context_compacted":
			s.stage("整理上下文")
		case "token_count":
			s.countLine(raw, roots)
			if info := p.Info; info != nil {
				if info.Model != "" {
					s.Model = modelName(info.Model)
				}
				if last := info.Last; last != nil && last.valid() {
					s.context(last.sum(), info.Window)
				}
			}
		}
		s.Last = max(s.Last, ts)
	case "user", "assistant", "system", "progress":
		if l.SessionID == "" || l.IsCompactSummary || l.IsMeta || l.IsApiErrorMessage {
			return
		}
		if l.Type == "system" {
			if l.Subtype == "compact_boundary" {
				s.Used = 0
				s.Window = 0
			}
			if l.Subtype != "turn_duration" && l.Subtype != "stop_hook_summary" {
				return
			}
			s.end(ts)
		}
		if l.Type == "progress" && (s.State == "" || s.State == "recent") {
			return
		}
		if l.Type == "assistant" || l.Type == "user" {
			rawContent := bytes.TrimSpace(l.Message.Content)
			var parts []struct {
				Type, Name, ID string
				Input          json.RawMessage
				ToolID         string `json:"tool_use_id"`
			}
			if bytes.HasPrefix(rawContent, []byte("[")) {
				_ = json.Unmarshal(rawContent, &parts)
			}
			if l.Type == "user" {
				if bytes.HasPrefix(rawContent, []byte(`"<local-command-caveat>`)) {
					s.skipCommand = true
					return
				}
				if s.skipCommand {
					s.skipCommand = false
					return
				}
				if bytes.HasPrefix(rawContent, []byte(`"<local-command-`)) {
					return
				}
				if bytes.HasPrefix(rawContent, []byte(`"[Request interrupted by user`)) {
					s.end(ts)
					s.Last = ts
					return
				}
				result := false
				for _, v := range parts {
					if v.Type == "tool_result" {
						result = true
						s.closeCall(v.ToolID, ts)
					}
				}
				if !result && len(rawContent) > 0 {
					s.begin(ts, "")
				}
			} else {
				if l.Message.Model == "<synthetic>" {
					return
				}
				if l.Message.Model != "" {
					s.Model = modelName(l.Message.Model)
				}
				if s.State == "" || s.State == "recent" {
					s.begin(ts, "")
				}
				if l.PerTurnEffort != "" {
					s.Effort = activityEffort(l.PerTurnEffort)
				} else if l.Effort != "" {
					s.Effort = activityEffort(l.Effort)
				}
				s.countLine(raw, roots)
				if u := l.Message.Usage; u != nil && u.In >= 0 && u.Read >= 0 && u.Write >= 0 {
					s.context(u.In+u.Read+u.Write, u.Window)
				}
				for _, v := range parts {
					switch v.Type {
					case "tool_use", "server_tool_use":
						s.openCall(v.ID, v.Name, v.Input, ts)
					case "thinking":
						s.stage("分析中")
					case "text":
						s.stage("生成回复")
					}
				}
				switch l.Message.Stop {
				case "", "tool_use", "pause_turn": // Streaming or an open tool call.
				case "end_turn", "stop_sequence":
					s.Finished = ts
					s.end(ts)
				default:
					s.end(ts)
				}
			}
		}
		s.Last = max(s.Last, ts)
	}
}

type sessionFile struct {
	sessionState
	inode                  uint64
	size, modified, offset int64
	mark                   string
}

func sessionCandidate(path string) bool {
	return strings.HasSuffix(path, ".jsonl") && !strings.Contains(path, "/archived_sessions/") && !strings.Contains(path, "/subagents/") && filepath.Base(path) != "session_index.jsonl"
}

// Large existing transcripts only need the header for identity and a bounded
// tail for the latest turn. Never interpret a truncated final JSON line.
func readSession(path string, old *sessionFile, now time.Time, roots rootCache, titles bool) *sessionFile {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || now.Sub(st.ModTime()) > sessionTTL {
		return nil
	}
	size, modified, ino := st.Size(), st.ModTime().UnixNano(), uint64(st.Sys().(*syscall.Stat_t).Ino)
	if old != nil && old.inode == ino && old.size == size && old.modified == modified {
		return old
	}
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	if actual, e := f.Stat(); e != nil || !os.SameFile(st, actual) {
		return nil
	}
	s := &sessionFile{}
	s.ID = identity("file", filepath.Base(path))
	const tail = 8 << 20
	if old != nil && old.inode == ino && size > old.size && old.offset > 0 && size-old.offset <= tail && old.mark != "" && old.mark == tailMark(f, old.offset) {
		s = old
	} else if size > tail {
		header := bufio.NewReader(io.LimitReader(f, maxSessionLine))
		if line, err := header.ReadBytes('\n'); err == nil {
			s.consume(line, roots, titles)
		}
		s.offset = size - tail
	}
	if _, e = f.Seek(s.offset, io.SeekStart); e != nil {
		return nil
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, size-s.offset), 64<<10)
	if s != old && s.offset > 0 {
		skip, _ := reader.ReadBytes('\n')
		s.offset += int64(len(skip))
	}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil
		}
		if len(line) == 0 || err == io.EOF && !json.Valid(line) {
			break
		}
		s.consume(line, roots, titles)
		s.offset += int64(len(line))
		if err == io.EOF {
			break
		}
	}
	s.size = size
	s.modified = modified
	s.inode = ino
	s.mark = tailMark(f, s.offset)
	return s
}

// Record a compact per-session projection only when the usage ledger changes.
// Live turn state overlays it by the same opaque identity as usageRecord.
type sessionTracker struct {
	names      map[string]string
	nextNames  time.Time
	files      map[string]*sessionFile
	dirs       map[string]int64
	history    map[string]sessionItem
	recent     []string
	titles     map[string]string
	titleStamp int64
}

func (t *sessionTracker) index(s *usageSnapshot) {
	t.history = map[string]sessionItem{}
	t.recent = nil
	models := map[[2]string]bool{}
	for _, row := range s.Rows {
		if s.Config.Projects[row.Project].Hidden {
			continue
		}
		v, ok := t.history[row.Session]
		if !ok {
			v = sessionItem{ID: row.Session, Tool: row.Tool, Model: row.Model, Name: s.Config.name(row.Project), Last: row.Last, State: "recent"}
			if len(t.recent) < 32 {
				t.recent = append(t.recent, v.ID)
			}
		}
		key := [2]string{v.ID, row.Model}
		if !models[key] {
			v.Models++
			models[key] = true
		}
		v.Tokens += row.Total
		t.history[v.ID] = v
	}
}

// New standard sessions are often created and completed between full quota
// scans. Check just the current date folders and recently changed project
// directories on the fast path. Resumed older paths are found by scan().
func (t *sessionTracker) discover(u *usageIndex, now time.Time) {
	if t.dirs == nil {
		t.dirs = map[string]int64{}
	}
	if u.watch == nil {
		u.watch = map[string]bool{}
	}
	inspect := func(path string) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || now.Sub(info.ModTime()) > sessionTTL || t.dirs[path] == info.ModTime().UnixNano() {
			return
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return
		}
		t.dirs[path] = info.ModTime().UnixNano()
		for _, entry := range entries {
			p := filepath.Join(path, entry.Name())
			if entry.Type().IsRegular() && sessionCandidate(p) {
				u.watch[p] = true
			}
		}
	}
	homes := u.config.CodexHomes
	if u.config.Codex {
		homes = append([]string{"~/.codex"}, homes...)
	}
	for _, home := range homes {
		if strings.HasPrefix(home, "~/") {
			home = filepath.Join(u.home, home[2:])
		}
		base := filepath.Join(home, "sessions")
		inspect(base)
		inspect(filepath.Join(base, now.Format("2006/01/02")))
		if now.UTC().Day() != now.Day() {
			inspect(filepath.Join(base, now.UTC().Format("2006/01/02")))
		}
	}
	if u.config.Claude {
		base := filepath.Join(u.home, ".claude", "projects")
		if st, e := os.Lstat(base); e == nil && st.IsDir() {
			dirs, _ := os.ReadDir(base)
			for _, d := range dirs {
				if d.IsDir() {
					inspect(filepath.Join(base, d.Name()))
				}
			}
		}
	}
	for _, p := range u.config.Paths {
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(u.home, p[2:])
		}
		inspect(filepath.Clean(p))
	}
}
func (t *sessionTracker) readTitles(u *usageIndex) {
	if !u.config.SessionTitles || !u.config.Codex {
		t.titles = nil
		t.titleStamp = 0
		return
	}
	path := filepath.Join(u.home, ".codex", "session_index.jsonl")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.titles = nil
		t.titleStamp = 0
		return
	}
	if t.titles != nil && t.titleStamp == info.ModTime().UnixNano() {
		return
	}
	f, e := os.Open(path)
	if e != nil {
		return
	}
	defer f.Close()
	size := info.Size()
	off := max(0, size-(2<<20))
	r := bufio.NewReader(io.NewSectionReader(f, off, size-off))
	if off > 0 {
		r.ReadBytes('\n')
	}
	titles := map[string]string{}
	for {
		b, e := r.ReadBytes('\n')
		var row struct {
			ID    string
			Title string `json:"thread_name"`
		}
		if len(b) < 16384 && json.Unmarshal(b, &row) == nil && row.ID != "" {
			titles[identity("Codex", row.ID)] = shortTitle(row.Title)
		}
		if e != nil {
			break
		}
	}
	t.titles = titles
	t.titleStamp = info.ModTime().UnixNano()
}
func (t *sessionTracker) poll(u *usageIndex, now time.Time) sessionFeed {
	feed := sessionFeed{Active: []sessionItem{}, Recent: []sessionItem{}}
	if u.config.Paused || u.config.DisableSessions {
		*t = sessionTracker{}
		return feed
	}
	t.discover(u, now)
	t.readTitles(u)
	if u.config.SessionTitles && u.config.Codex && now.After(t.nextNames) {
		t.names = codexAppNames(filepath.Join(u.home, ".codex"))
		t.nextNames = now.Add(8 * time.Second)
	}
	if !u.config.SessionTitles || !u.config.Codex {
		t.names = nil
		t.nextNames = time.Time{}
	}
	roots := rootCache{}
	current := map[string]*sessionFile{}
	observations := map[string]*sessionFile{}
	for path := range u.watch {
		file := readSession(path, t.files[path], now, roots, u.config.SessionTitles)
		if file == nil {
			delete(u.watch, path)
			continue
		}
		current[path] = file
		if file.Last <= 0 || file.Last > now.Add(30*time.Second).UnixMilli() {
			continue
		}
		if old := observations[file.ID]; old == nil || old.Last < file.Last || old.Last == file.Last && file.State == "recent" {
			observations[file.ID] = file
		}
	}
	t.files = current
	// Keep enough historical rows to fill the recent list even when many of
	// the newest sessions are running.
	for _, id := range t.recent {
		if observations[id] == nil {
			v := t.history[id]
			v.Title = t.title(id)
			feed.Recent = append(feed.Recent, v)
		}
	}
	for id, file := range observations {
		v := file.sessionItem
		file.projectActivity(now, &v)
		p := u.config.project(file.project)
		if u.config.Projects[p].Hidden {
			continue
		}
		v.Started /= 1000
		v.Last /= 1000
		v.Name = u.config.name(p)
		if hist, ok := t.history[id]; ok {
			v.Tokens = hist.Tokens
			v.Models = hist.Models
			if file.project == "" {
				v.Name = hist.Name
			}
			if v.Model == "" {
				v.Model = hist.Model
			}
		}
		if v.Model == "" {
			v.Model = "等待模型信息"
		}
		if v.Tool == "Codex" {
			v.Title = t.title(id)
		}
		if v.Tool == "Codex" && (file.autoReview || temporaryReviewer(v.Model) || temporaryReviewer(v.Title)) {
			continue
		}
		if !u.config.SessionTitles {
			v.Title = ""
		}
		if now.UnixMilli()-file.Last >= sessionTTL.Milliseconds() {
			v.State = "recent"
		}
		switch v.State {
		case "running":
			feed.Running++
		case "waiting":
			feed.Waiting++
		default:
			v.State = "recent"
			if v.Tokens > 0 || file.boundary != 0 {
				feed.Recent = append(feed.Recent, v)
			}
			continue
		}
		feed.Active = append(feed.Active, v)
	}
	for _, list := range [][]sessionItem{feed.Active, feed.Recent} {
		sort.Slice(list, func(i, j int) bool {
			if list[i].State != list[j].State {
				return list[i].State == "waiting"
			}
			if list[i].Last == list[j].Last {
				return list[i].ID < list[j].ID
			}
			return list[i].Last > list[j].Last
		})
	}
	if len(feed.Recent) > 5 {
		feed.Recent = feed.Recent[:5]
	}
	u.orca.view.decorate(&feed)
	return feed
}

func (t *sessionTracker) title(id string) string {
	if t.titles[id] != "" {
		return t.titles[id]
	}
	return t.names[id]
}

// Codex desktop stores generated names separately from its first-message
// fallback. Never query the title or first_user_message columns.
func codexAppNames(base string) map[string]string {
	entries, e := os.ReadDir(base)
	if e != nil {
		return nil
	}
	var path string
	highest := -1
	for _, d := range entries {
		n := d.Name()
		if !strings.HasPrefix(n, "state_") || !strings.HasSuffix(n, ".sqlite") || !d.Type().IsRegular() {
			continue
		}
		v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(n, "state_"), ".sqlite"))
		if err == nil && v > highest {
			highest = v
			path = filepath.Join(base, n)
		}
	}
	if path == "" || loadSQL() != nil {
		return nil
	}
	db := &usageDB{}
	defer db.close()
	if openReadOnlySource(path, db) != nil {
		return nil
	}
	st, err := db.prepare("SELECT id,substr(name,1,128) FROM threads WHERE name IS NOT NULL AND name<>'' ORDER BY updated_at DESC LIMIT 512")
	if err != nil {
		return nil
	}
	defer sqlNative.finalize(st)
	result := map[string]string{}
	for sqlNative.step(st) == 100 {
		id := sqlNative.column(st, 0)
		if id != "" {
			result[identity("Codex", id)] = shortTitle(sqlNative.column(st, 1))
		}
	}
	return result
}
