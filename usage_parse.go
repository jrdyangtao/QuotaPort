package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Never decode conversation bodies, commands, responses or reasoning text.
type tokenCounts struct {
	Input  int64 `json:"input_tokens"`
	Cache  int64 `json:"cached_input_tokens"`
	Output int64 `json:"output_tokens"`
	Reason int64 `json:"reasoning_output_tokens"`
	Total  int64 `json:"total_tokens"`
}

func (t tokenCounts) valid() bool {
	for _, n := range []int64{t.Input, t.Output, t.Cache, t.Reason, t.Total} {
		if n < 0 || n > 1e15 {
			return false
		}
	}
	return true
}
func (t tokenCounts) sum() int64 { return max(t.Input+t.Output, t.Total) }
func (t tokenCounts) minus(p tokenCounts) tokenCounts {
	return tokenCounts{t.Input - p.Input, max(0, t.Cache-p.Cache), t.Output - p.Output, max(0, t.Reason-p.Reason), max(0, t.Total-p.Total)}
}

type usageRecord struct {
	At                                               int64
	Tool, Model, Project, Session                    string
	Billed                                           string `json:",omitempty"`
	Fast                                             bool   `json:",omitempty"`
	In, Cached, Out, Reason, Write, HourWrite, Other int64
}

func (r usageRecord) total() int64 { return r.In + r.Out + r.Other }

type usageCursor struct {
	IndexedRates, Fast            bool
	IndexedModels                 bool
	Track                         modelTrack
	Size, Modified, Offset        int64
	Inode                         uint64
	Tail, Session, Project, Model string
	Last                          tokenCounts
	Epoch                         int
	Fork                          int64
	Bad                           int
}
type turnSettings struct {
	Model  string
	Effort string `json:"reasoning_effort"`
}
type usageLine struct {
	Type, Timestamp, Cwd, SessionID, RequestID, UUID string
	Payload                                          struct {
		ID, Cwd, Model, Type, Timestamp string
		Provider                        string `json:"model_provider"`
		Tier                            string `json:"service_tier"`
		Actual                          string `json:"actual_model"`
		Effort                          string
		Reasoning                       string                          `json:"reasoning_effort"`
		Settings                        turnSettings                    `json:"thread_settings"`
		Collaboration                   struct{ Settings turnSettings } `json:"collaboration_mode"`
		Fork                            string                          `json:"forked_from_id"`
		Info                            *struct {
			Model  string
			Actual string       `json:"actual_model"`
			Tier   string       `json:"service_tier"`
			Window int64        `json:"model_context_window"`
			Total  *tokenCounts `json:"total_token_usage"`
			Last   *tokenCounts `json:"last_token_usage"`
		}
	}
	Message struct {
		ID, Role, Model string
		Usage           *struct {
			Input    int64 `json:"input_tokens"`
			Read     int64 `json:"cache_read_input_tokens"`
			Write    int64 `json:"cache_creation_input_tokens"`
			Output   int64 `json:"output_tokens"`
			Creation struct {
				Short int64 `json:"ephemeral_5m_input_tokens"`
				Hour  int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		}
	}
}

func identity(values ...any) string {
	b, _ := json.Marshal(values)
	h := sha256.Sum256(b)
	return fmt.Sprintf("%x", h[:16])
}
func modelName(s string) string {
	low := strings.ToLower(s)
	if s == "" || len(s) > 160 || strings.ContainsAny(s, "\x00\r\n") || strings.HasPrefix(low, "sk-") || strings.HasPrefix(low, "bearer ") || strings.Contains(low, "://") {
		return "未知模型"
	}
	return s
}
func eventTime(s string) int64 {
	d, e := time.Parse(time.RFC3339Nano, s)
	if e != nil || d.Year() < 2000 || d.Year() > 2100 {
		return 0
	}
	return d.UnixMilli()
}
func readGitLine(path string) string {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return ""
	}
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4096))
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
func fromDir(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// Worktrees point to a shared .git via commondir. A submodule is its own
// project, even if its gitdir points into the parent's .git/modules.
func projectRoot(cwd string) string {
	if !filepath.IsAbs(cwd) || len(cwd) > 4096 || strings.ContainsAny(cwd, "\x00\r\n") {
		return ""
	}
	cwd = filepath.Clean(cwd)
	if path, e := filepath.EvalSymlinks(cwd); e == nil {
		cwd = path
	}
	for p := cwd; p != filepath.Dir(p); p = filepath.Dir(p) {
		dot := filepath.Join(p, ".git")
		info, e := os.Lstat(dot)
		if e != nil {
			continue
		}
		if info.IsDir() {
			if _, e := os.Lstat(filepath.Join(dot, "HEAD")); e != nil {
				continue
			}
			return p
		}
		if line := readGitLine(dot); strings.HasPrefix(line, "gitdir:") {
			gd := fromDir(p, strings.TrimSpace(strings.TrimPrefix(line, "gitdir:")))
			if cd := readGitLine(filepath.Join(gd, "commondir")); cd != "" {
				shared := fromDir(gd, cd)
				if filepath.Base(shared) == ".git" {
					return filepath.Dir(shared)
				}
			}
			return p
		}
	}
	if cwd == "/" {
		return ""
	}
	return cwd
}

type rootCache map[string]string

func (c rootCache) root(path string) string {
	if p, ok := c[path]; ok {
		return p
	}
	p := projectRoot(path)
	c[path] = p
	return p
}
func (c *usageCursor) parse(raw []byte, roots rootCache) (string, usageRecord) {
	var r usageRecord
	if !bytes.Contains(raw, []byte("thread_settings_applied")) && !bytes.Contains(raw, []byte("token_count")) && !bytes.Contains(raw, []byte("turn_context")) && !bytes.Contains(raw, []byte("session_meta")) && !bytes.Contains(raw, []byte("\"usage\"")) {
		return "", r
	}
	var l usageLine
	if json.Unmarshal(raw, &l) != nil {
		c.Bad++
		return "", r
	}
	p := l.Payload
	ts := eventTime(l.Timestamp)
	switch l.Type {
	case "session_meta", "turn_context":
		if l.Type == "session_meta" && p.ID != "" {
			id := identity("Codex", p.ID)
			if c.Session != id {
				*c = usageCursor{Session: id, Offset: c.Offset, Bad: c.Bad}
			}
			if p.Fork != "" {
				c.Fork = max(ts, eventTime(p.Timestamp))
			}
		}
		if p.Cwd != "" {
			c.Project = roots.root(p.Cwd)
		}
		if p.Model != "" {
			c.Model = modelName(p.Model)
		}
		if l.Type == "turn_context" {
			c.Fast = p.Tier == "priority" || p.Tier == "fast"
		}
		c.observe(l, ts)
	case "event_msg":
		c.observe(l, ts)
		if p.Type != "token_count" || p.Info == nil {
			return "", r
		}
		t, last := p.Info.Total, p.Info.Last
		if t != nil && !t.valid() || last != nil && !last.valid() {
			c.Bad++
			return "", r
		}
		var d tokenCounts
		var key string
		if t != nil && t.sum() > 0 {
			if c.Last.sum() == t.sum() && c.Last.Input == t.Input && c.Last.Output == t.Output {
				return "", r
			}
			if t.Input < c.Last.Input || t.Output < c.Last.Output || t.sum() < c.Last.sum() {
				// Context reset or compacted rollout, do not replay the new baseline.
				c.Epoch++
				if last != nil {
					d = *last
				} else {
					d = *t
				}
			} else {
				d = t.minus(c.Last)
				if (c.Last.sum() == 0 || d.Input+d.Output == 0) && last != nil && last.sum() > 0 {
					d = *last
				}
			}
			c.Last = *t
			key = identity("Codex", c.Session, c.Epoch, t.Input, t.Output, t.sum())
		} else if last != nil {
			d = *last
			key = identity("last", c.Session, l.Timestamp, d)
			c.Last = tokenCounts{c.Last.Input + d.Input, c.Last.Cache + d.Cache, c.Last.Output + d.Output, c.Last.Reason + d.Reason, c.Last.sum() + d.sum()}
		}
		if ts == 0 || ts < c.Fork || d.sum() == 0 {
			return "", r
		}
		m := c.Model
		if p.Info.Model != "" {
			m = p.Info.Model
		}
		if p.Model != "" {
			m = p.Model
		}
		r = usageRecord{At: ts, Tool: "Codex", Session: c.Session, Project: c.Project, Model: modelName(m), In: d.Input, Cached: min(d.Cache, d.Input), Out: d.Output, Reason: min(d.Reason, d.Output)}
		if temporaryReviewer(r.Model) {
			underlying := first(p.Info.Actual, p.Actual, p.Info.Model)
			if !temporaryReviewer(underlying) {
				r.Billed = safeSlug(underlying)
			}
		}
		tier := first(p.Info.Tier, p.Tier)
		r.Fast = tier == "priority" || tier == "fast" || tier == "" && c.Fast
		if r.In+r.Out == 0 {
			r.Other = d.Total
		}
		return key, r
	case "assistant":
		u := l.Message.Usage
		if u == nil || ts == 0 || l.Message.Model == "<synthetic>" || l.Message.Role != "" && l.Message.Role != "assistant" {
			return "", r
		}
		for _, n := range []int64{u.Input, u.Output, u.Read, u.Write, u.Creation.Short, u.Creation.Hour} {
			if n < 0 || n > 1e15 {
				c.Bad++
				return "", r
			}
		}
		session := c.Session
		if l.SessionID != "" {
			session = identity("Claude", l.SessionID)
		}
		if l.Cwd != "" {
			c.Project = roots.root(l.Cwd)
		}
		write := max(u.Write, u.Creation.Short+u.Creation.Hour)
		r = usageRecord{At: ts, Tool: "Claude Code", Session: session, Model: modelName(l.Message.Model), Project: c.Project, In: u.Input + write + u.Read, Cached: u.Read, Out: u.Output, Write: write, HourWrite: u.Creation.Hour}
		if r.total() == 0 {
			return "", r
		}
		// Several assistant blocks can carry the same cumulative message usage.
		if l.Message.ID != "" {
			return identity("Claude message", l.Message.ID), r
		}
		if l.RequestID != "" {
			return identity("Claude request", l.RequestID), r
		}
		if l.UUID != "" {
			return identity("Claude uuid", l.UUID), r
		}
		return identity("Claude", session, l.Timestamp, r.In, r.Out), r
	}
	return "", r
}
