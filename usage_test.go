package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func fixtureFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
}
func indexFixture(t *testing.T, home string) *usageIndex {
	t.Helper()
	u, e := initIndex(filepath.Join(home, "support"), home)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(u.db.close)
	return u
}
func scanFixture(t *testing.T, u *usageIndex, force bool) bool {
	t.Helper()
	changed, err := u.scan(force, nil)
	if err != nil || u.problems != 0 {
		t.Fatal(err, u.problems)
	}
	return changed
}

const day1 = `{"timestamp":"2026-03-07T15:58:00Z","type":"session_meta","payload":{"id":"codex-a","cwd":"/dev/alpha","instructions":"PRIVATE PROMPT"}}
{"type":"turn_context","payload":{"model":"gpt-5.4"}}
{"timestamp":"2026-03-07T15:59:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":30,"reasoning_output_tokens":20,"total_tokens":130}}}}
{"timestamp":"2026-03-07T15:59:02Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":30,"reasoning_output_tokens":20,"total_tokens":130}}}}
`
const day2 = `{"timestamp":"2026-03-07T16:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":200,"cached_input_tokens":120,"output_tokens":65,"reasoning_output_tokens":29,"total_tokens":265}}}}
`
const claudeFixture = `{"type":"assistant","timestamp":"2026-03-08T02:06:00Z","sessionId":"c","requestId":"r","cwd":"/dev/beta","message":{"id":"m","model":"claude-sonnet-4-5-20250929","content":"SECRET RESPONSE","usage":{"input_tokens":18,"output_tokens":1,"cache_creation_input_tokens":10,"cache_read_input_tokens":100}}}
{"type":"assistant","timestamp":"2026-03-08T02:06:02Z","sessionId":"c","requestId":"r","cwd":"/dev/beta","message":{"id":"m","model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":18,"output_tokens":20,"cache_creation_input_tokens":10,"cache_read_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":4}}}}
`

func usageDate() time.Time {
	return time.Date(2026, 3, 8, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
}
func TestUsageSQLite(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, ".codex/sessions/2026/rollout.jsonl")
	fixtureFile(t, p, day1+day2[:90])
	u := indexFixture(t, home)
	if !scanFixture(t, u, false) || scanFixture(t, u, false) || len(u.events) != 1 {
		t.Fatal("initial scan")
	}
	u.db.close()
	u = indexFixture(t, home)
	fixtureFile(t, p, day1+day2)
	fixtureFile(t, filepath.Join(home, ".claude/projects/p/session.jsonl"), claudeFixture)
	if !scanFixture(t, u, false) || scanFixture(t, u, false) || len(u.events) != 3 {
		t.Fatal("append", u.events)
	}
	enc, _ := zstd.NewWriter(nil)
	compressed := enc.EncodeAll([]byte(day1+day2), nil)
	enc.Close()
	archive := filepath.Join(home, ".codex/archived_sessions/archive.jsonl.zst")
	fixtureFile(t, archive, string(compressed))
	scanFixture(t, u, true)
	if len(u.events) != 3 {
		t.Fatal("replay")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	scanFixture(t, u, false)
	now := usageDate()
	s := u.snapshot(now)
	panel := s.panel(now)
	a := panel.Windows["all"]
	d := panel.Windows["today"]
	if a.Total != 413 || d.Total != 283 || a.In != 328 || a.Cached != 220 || a.Out != 85 || a.Reason != 29 || d.Previous != 130 || d.Requests != 2 || d.Chart[0] != 135 || d.Chart[10] != 148 || a.Missing != 0 {
		t.Fatal(a, d)
	}
	if d.USD < 0.001047 || d.USD > 0.001048 {
		t.Fatal("cache pricing", d.USD)
	}
	raw, _ := json.Marshal(panel)
	if strings.Contains(string(raw), "/dev/") {
		t.Fatal("full path in panel")
	}
	dbPath := filepath.Join(u.db.dir, "usage.sqlite")
	b, err := os.ReadFile(dbPath)
	st, _ := os.Stat(dbPath)
	if err != nil || st.Mode().Perm() != 0600 || !strings.HasPrefix(string(b), "SQLite format 3") || strings.Contains(string(b), "PRIVATE PROMPT") || strings.Contains(string(b), "SECRET RESPONSE") {
		t.Fatal("storage")
	}
	cfg := u.config
	cfg.Projects["/dev/alpha"] = ProjectRule{Merge: "/dev/beta"}
	cfg.Projects["/dev/beta"] = ProjectRule{Alias: "=X", Color: "#ee0000"}
	cfg.Currency = "CNY"
	if err := u.save(cfg, false); err != nil {
		t.Fatal(err)
	}
	s = u.snapshot(now)
	if top := s.panel(now).Windows["all"].Top; len(top) != 1 || top[0].Tokens != 413 {
		t.Fatal(top)
	}
	file, err := s.export(u.db.dir, usageFilter{Start: "2026-03-08", ByProject: true, Project: "/dev/beta"})
	if err != nil {
		t.Fatal(err)
	}
	csv, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(csv), "'=X") || !strings.Contains(string(csv), "2026-03-08,283,") || strings.Contains(string(csv), "2026-03-07") {
		t.Fatal("csv", string(csv))
	}
	if u.save(cfg, true) != nil {
		t.Fatal("clear")
	}
	u.db.close()
	u = indexFixture(t, home)
	if !u.config.Paused || scanFixture(t, u, true) || len(u.events) > 0 || len(u.cursors) > 0 || len(u.config.Projects) > 0 {
		t.Fatal("pause")
	}
	cfg.Paused = false
	if u.save(cfg, false) != nil || !scanFixture(t, u, false) || len(u.events) != 3 {
		t.Fatal("restore archives")
	}
}
func TestUsageRoot(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(home, "main")
	sub := filepath.Join(main, "sub")
	wt := filepath.Join(home, "work")
	fixtureFile(t, filepath.Join(main, ".git/HEAD"), "ref: refs/heads/main")
	fixtureFile(t, filepath.Join(main, ".git/worktrees/work/commondir"), "../..")
	fixtureFile(t, filepath.Join(wt, ".git"), "gitdir: ../main/.git/worktrees/work")
	fixtureFile(t, filepath.Join(sub, ".git"), "gitdir: ../.git/modules/sub")
	for path, want := range map[string]string{wt: main, main + "/a/b": main, sub + "/file": sub, "": "", home + "/other": home + "/other"} {
		if got := projectRoot(path); got != want {
			t.Fatal(path, got, want)
		}
	}
}
func TestUsageResetAndMenu(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "custom", "log.jsonl")
	u := indexFixture(t, home)
	u.config.Paths = []string{"~/custom"}
	fixtureFile(t, path, day1+day2)
	scanFixture(t, u, false)
	fixtureFile(t, path, strings.ReplaceAll(strings.ReplaceAll(day1, "codex-a", "codex-b"), "gpt-5.4", "x-small"))
	scanFixture(t, u, false)
	if len(u.events) != 3 {
		t.Fatal("truncation")
	}
	now := usageDate()
	panel := u.snapshot(now).panel(now)
	if panel.Windows["all"].Missing != 130 {
		t.Fatal("unknown price")
	}
	u.config.Prices["x-small"] = Price{10, 2, 10}
	panel = u.snapshot(now).panel(now)
	if panel.Windows["all"].Missing != 0 {
		t.Fatal("override")
	}
	tr := trayState{Usage: panel, Options: MenuOptions{Mode: "fiveTokens", Sort: "five"}}
	if !tr.Options.valid() || tr.label(now.Unix()) != "135" {
		t.Fatal(tr.label(now.Unix()))
	}
	tr.accept(incoming{Event: "forgotten"}, now.Unix())
	if tr.Usage == nil {
		t.Fatal("site action wiped statistics")
	}
	c := usageCursor{}
	var total int64
	for _, line := range strings.Split(day1+day2+`{"type":"event_msg","timestamp":"2026-03-07T16:05:00Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":43,"output_tokens":4},"last_token_usage":{"input_tokens":12,"output_tokens":4}}}}
{"type":"event_msg","timestamp":"2026-03-07T16:06:00Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":5,"output_tokens":2}}}}
`, "\n") {
		_, r := c.parse([]byte(line), rootCache{})
		total += r.total()
	}
	if total != 288 {
		t.Fatal(total)
	}
}

// Exercise the actual bridge payload with the browser tests, using only
// synthetic sessions. No paths in the real home directory are inspected.
func TestUsageDocumentFixture(t *testing.T) {
	path := os.Getenv("QUOTAPORT_UI_FIXTURE")
	if path == "" {
		t.Skip("run scripts/usage_test.py")
	}
	u := indexFixture(t, t.TempDir())
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	now := time.Date(2026, 10, 20, 22, 20, 0, 0, loc)
	projects := []string{"QuotaPort", "Studio", "Web Console", "Docs", "Server", "Playground"}
	models := []string{"gpt-5.4", "claude-sonnet-4-6", "gpt-5.3-codex", "claude-opus-4-6", "gpt-5.4-mini", "gpt-5.1-codex"}
	for i := 0; i < 289; i++ {
		if i%7 == 3 || i%11 == 5 {
			continue
		}
		for j := 0; j < len(projects); j++ {
			if i > 0 && i%3 == 0 && j > 1 {
				continue
			}
			for k := 0; k < 3; k++ {
				h := (j*3+k*4+i)%15 + 7
				n := int64((7 - j) * (1 + (i*11+k*7+j*37)%13) * (1 + i%4))
				at := now.AddDate(0, 0, -i).Add(time.Duration(h-22) * time.Hour)
				model := (j + k) % len(models)
				key := identity(i, j, k)
				u.events[key] = usageRecord{At: at.UnixMilli(), Project: "/Users/demo/Projects/" + projects[j], Tool: []string{"Codex", "Claude Code"}[model%2], Session: identity("demo", i, j), Model: models[model], In: 4700 * n, Cached: 3200 * n, Out: 410 * n, Reason: 170 * n}
			}
		}
	}
	u.files = 1033
	s := u.snapshot(now)
	var tr sessionTracker
	tr.index(s)
	feed := tr.poll(u, now)
	for i, title := range []string{"菜单栏会话监测", "整理接口文档"} {
		item := tr.history[identity("demo", 0, i)]
		item.Title = title
		item.Tool = []string{"Codex", "Claude Code"}[i]
		item.Model = []string{"gpt-5.4", "claude-sonnet-4-6"}[i]
		item.Effort = "high"
		item.State = []string{"running", "waiting"}[i]
		item.Last = now.Unix() - 15
		item.Started = now.Unix() - int64(340+i*400)
		if i == 0 {
			item.Activity = "编辑文件"
			item.File = "panel.js"
			item.Calls = 8
			item.Agents = 1
			item.TurnTokens = 52370
			item.MinuteTokens = 8932
			item.Used = 90000
			item.Window = 200000
		} else {
			item.WaitingSince = now.Unix() - 145
			item.Calls = 3
			item.TurnTokens = 37900
		}
		feed.Active = append(feed.Active, item)
	}
	feed.Running = 1
	feed.Waiting = 1
	feed.Recent = nil
	for i := 2; i < 7; i++ {
		item := tr.history[identity("demo", i/6, i%6)]
		feed.Recent = append(feed.Recent, item)
	}
	payload := Fields{"data": s, "panel": s.panel(now), "now": now.UnixMilli(), "sessions": feed}
	v := newOrcaView()
	v.Status = "已连接"
	for j, name := range []string{"软件开发", "科研助手", "日常办公"} {
		b := identity("demo-bot", j)
		v.Bots[b] = name
		for k, title := range [][]string{{"主聊天", "菜单栏会话监测", "多站点额度统计"}, {"主聊天", "整理接口文档", "数据分析"}, {"主聊天", "会议纪要", "周报整理"}}[j] {
			c := identity("demo-chat", j, k)
			v.Chats[c] = orcaChat{Bot: b, Title: title, Home: k == 0}
			for i := 0; i < 289; i++ {
				if (i+1)%3 != k {
					continue
				}
				for _, dir := range [][]int{{0, 3}, {1, 2}, {4}}[j] {
					v.link(identity("demo", i, dir), c)
				}
			}
		}
	}
	orcaFeed := feed
	orcaFeed.Active = append([]sessionItem{}, feed.Active...)
	orcaFeed.Recent = append([]sessionItem{}, feed.Recent...)
	v.decorate(&orcaFeed)
	u.orca.view = v
	orca := u.snapshot(now)
	payload["orca"] = Fields{"data": orca, "sessions": orcaFeed, "panel": orca.panel(now)}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(path, b, 0600) != nil {
		t.Fatal("fixture")
	}
}

func TestUsageWorker(t *testing.T) {
	home := t.TempDir()
	fixtureFile(t, filepath.Join(home, ".codex", "sessions", "sample.jsonl"), day1+day2)
	commands := make(chan usageCommand, 4)
	replies := make(chan usageUpdate, 16)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		monitorPricedUsage(filepath.Join(home, "support"), home, commands, replies, nil)
	}()
	defer func() {
		close(commands)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("monitor did not stop")
		}
	}()
	next := func() usageUpdate {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for {
			select {
			case result := <-replies:
				if strings.Contains(result.script, "PRIVATE PROMPT") || strings.Contains(result.script, "\"error\"") {
					t.Fatal("invalid payload")
				}
				if result.panel != nil || result.export != "" {
					return result
				}
			case <-timeout:
				t.Fatal("no response")
			}
		}
	}
	initial := next()
	if initial.panel.Windows["all"].Total != 265 || !strings.Contains(initial.script, "\"Model\":\"gpt-5.4\"") {
		t.Fatal("index load")
	}
	cfg := defaultUsage()
	cfg.Currency = "CNY"
	cfg.Projects["/dev/alpha"] = ProjectRule{Hidden: true}
	commands <- usageCommand{Action: "usageSave", Config: cfg}
	update := next()
	if update.panel.Currency != "CNY" || len(update.panel.Windows["all"].Top) != 0 || update.panel.Windows["all"].Total != 265 {
		t.Fatal("preferences")
	}
	commands <- usageCommand{Action: "usageExport"}
	if st, e := os.Stat(next().export); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("export")
	}
	commands <- usageCommand{Action: "usageClear"}
	if v := next(); !v.panel.Paused || v.panel.Windows["all"].Total != 0 {
		t.Fatal("clear")
	}
	commands <- usageCommand{Action: "usageRebuild", Config: cfg}
	if next().panel.Windows["all"].Total != 265 {
		t.Fatal("rebuild")
	}
}
func TestUsageBoundaryCases(t *testing.T) {
	c := usageCursor{}
	var total int64
	for _, line := range strings.Split(`{"type":"session_meta","timestamp":"2026-03-07T16:00:00Z","payload":{"id":"fork","forked_from_id":"prior"}}
{"timestamp":"2026-03-07T15:59:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1200,"output_tokens":300}}}}
{"timestamp":"2026-03-07T16:00:10Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1230,"output_tokens":320}}}}
{"timestamp":"2026-03-07T16:00:11Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":-3}}}}
`, "\n") {
		_, r := c.parse([]byte(line), rootCache{})
		total += r.total()
	}
	if total != 50 || c.Bad != 1 {
		t.Fatal("fork or negative usage", total, c.Bad)
	}
	cfg := defaultUsage()
	cfg.Projects["/a"] = ProjectRule{Merge: "/b"}
	cfg.Projects["/b"] = ProjectRule{Merge: "/a"}
	if cfg.valid() {
		t.Fatal("merge cycle")
	}
	if projectRoot("relative") != "" {
		t.Fatal("ambiguous path")
	}
}

// Exercise local calendar boundaries independently of the host time zone.
func TestUsageCalendarWeek(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	monday := time.Date(2025, 12, 29, 0, 0, 0, 0, loc)
	u := usageIndex{config: defaultUsage(), events: map[string]usageRecord{}}
	add := func(at time.Time, n int64) {
		u.events[at.String()] = usageRecord{At: at.UnixMilli(), Project: "/demo", In: n}
	}
	add(monday.AddDate(0, 0, -8), 999)
	add(monday.AddDate(0, 0, -7), 20)
	add(monday.Add(-time.Second), 40)
	for i := 0; i < 7; i++ {
		add(monday.AddDate(0, 0, i), int64(i+1))
	}
	for i := 0; i <= 7; i++ {
		d := monday.AddDate(0, 0, i)
		p := u.snapshot(d).panel(d)
		w := p.Windows["week"]
		if len(w.Chart) != 7 {
			t.Fatal(w.Chart)
		}
		if i == 7 {
			if w.Start != "2026-01-05" || w.Total != 0 || w.Previous != 28 || len(w.Top) != 0 {
				t.Fatal(w)
			}
			continue
		}
		want := int64((i + 1) * (i + 2) / 2)
		if w.Start != "2025-12-29" || w.Total != want || w.Previous != 60 || len(w.Top) != 1 || w.Top[0].Tokens != want {
			t.Fatal(d, w)
		}
		for k, v := range w.Chart {
			if k <= i && v != int64(k+1) || k > i && v != 0 {
				t.Fatalf("on %v, column %d has %d", d, k, v)
			}
		}
		today := p.Windows["today"]
		if len(today.Chart) != 24 || today.Chart[0] != int64(i+1) || today.Total != today.Chart[0] {
			t.Fatal(today)
		}
		if i == 3 && p.Windows["month"].Total != 4 {
			t.Fatal("January contains December tokens")
		}
	}
}

func TestUsageRepeatedHour(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	// The clocks go back an hour on Sunday. Both 01:30s share one chart slot.
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	now := first.Add(time.Hour).In(zone)
	u := usageIndex{config: defaultUsage(), events: map[string]usageRecord{
		"first":  {At: first.UnixMilli(), In: 30},
		"second": {At: now.UnixMilli(), In: 20},
		"last":   {At: time.Date(2026, 10, 26, 1, 0, 0, 0, zone).UnixMilli(), In: 8},
	}}
	w := u.snapshot(now).panel(now).Windows
	if w["week"].Start != "2026-10-26" || w["week"].Total != 58 || w["week"].Chart[6] != 50 || w["today"].Chart[1] != 50 || w["month"].Total != 50 {
		t.Fatal("calendar mismatch on a 25-hour Sunday")
	}
}
