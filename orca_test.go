package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func orcaFixtureDB(t *testing.T, file string, sql ...string) *usageDB {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil || loadSQL() != nil {
		t.Fatal("fixture directory")
	}
	db := &usageDB{}
	if sqlNative.open(file, &db.handle) != 0 {
		t.Fatal("open fixture")
	}
	t.Cleanup(db.close)
	for _, q := range sql {
		if db.exec(q) != nil {
			t.Fatal("create fixture", q)
		}
	}
	return db
}

const orcaTestTable = `CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY,record_json TEXT)`
const orcaTestRows = `INSERT INTO agent_session_records VALUES
 ('home', '{"sessionId":"home","location":{"workspaceId":"folder:w"},"conversationName":"Home","providerHandleChain":[{"handle":{"provider":"codex","threadId":"codex-a"}}],"conversationCommand":{"command":"clear","phase":"committed","replacementSessionId":"new"}}'),
 ('new', '{"location":{"workspaceId":"folder:w"},"providerHandleChain":[{"handle":{"provider":"codex","threadId":"codex-b"}}]}'),
 ('side', '{"location":{"workspaceId":"folder:w"},"conversationName":"整理接口文档","providerHandleChain":[{"handle":{"provider":"claude","sessionId":"agent-secret","leafUuid":"private-cursor"}},{"handle":{"agent":"codex","nativeId":"codex-c"}}],"forkedFrom":{"sessionId":"home"},"unrelated":"private message"}'),
 ('orphan','{"location":{"workspaceId":"folder:other"},"providerHandleChain":[{"handle":{"provider":"claude","sessionId":"other-id"}}]}'),
 ('empty','{"location":{"workspaceId":"folder:w"},"conversationName":"待开始","providerHandleChain":[]}')`

func TestOrcaProfileAndUsage(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "Library/Application Support/Orca")
	fixtureFile(t, filepath.Join(root, "orca-profile-index.json"), `{"profiles":[{"id":"user-a"},{"id":"../invalid"}]}`)
	profile := filepath.Join(root, "profiles/user-a/profile-state.db")
	orcaFixtureDB(t, profile, `CREATE TABLE profile_state_documents(domain TEXT PRIMARY KEY,payload TEXT)`,
		`INSERT INTO profile_state_documents VALUES ('bots','[{"id":"secret-bot","name":"软件开发","folderWorkspaceId":"w","chatSessionId":"home","key":"private key"}]'),('unrelated','{}')`).close()
	journal := filepath.Join(root, "agent-session-domain.db")
	db := orcaFixtureDB(t, journal, "PRAGMA journal_mode=WAL", orcaTestTable, orcaTestRows)
	before, _ := os.ReadFile(journal)
	u := indexFixture(t, home)
	if !u.syncOrca(false) || u.syncOrca(false) {
		t.Fatal("initial scan or no-change check")
	}
	v := u.orca.view
	if len(v.Bots) != 1 || len(v.Links) != 4 || len(v.Chats) != 3 || v.Status != "已连接" {
		t.Fatalf("metadata %+v", v)
	}
	a, b, c, d := identity("Codex", "codex-a"), identity("Codex", "codex-b"), identity("Claude", "agent-secret"), identity("Codex", "codex-c")
	if v.Links[a] != v.Links[b] || v.Chats[v.Links[a]].Title != "主聊天" || v.Links[c] != v.Links[d] || v.Links[c] == v.Links[a] {
		t.Fatal("clear or fork", v)
	}
	raw, _ := json.Marshal(v)
	for _, secret := range []string{"private", "agent-secret", "secret-bot", "codex-a", "folder:w", home} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("sensitive metadata", secret)
		}
	}
	after, _ := os.ReadFile(journal)
	if !bytes.Equal(before, after) {
		t.Fatal("journal changed")
	}
	now := time.Now().Truncate(time.Second)
	for i, id := range []string{a, b, c, d, "other"} {
		u.events[id] = usageRecord{At: now.UnixMilli(), Tool: "Codex", Session: id, Model: "gpt-5.4", Project: []string{"/one", "/two"}[i%2], In: 100, Out: 20}
	}
	s := u.snapshot(now)
	p := s.panel(now)
	if !p.ByBot || p.Windows["today"].Top[0].Name != "软件开发" || p.Windows["all"].Top[0].Tokens != 480 {
		t.Fatal("bot rank", p.Windows["all"])
	}
	u.config.Orca.DirectoryMode = true
	normal := u.snapshot(now).panel(now)
	for _, win := range []string{"today", "week", "month", "all"} {
		if normal.Windows[win].tokenTotals != p.Windows[win].tokenTotals {
			t.Fatal("double counted", win)
		}
	}
	file, err := s.export(u.db.dir, usageFilter{Chat: v.Links[c]})
	content, _ := os.ReadFile(file)
	if err != nil || !strings.Contains(string(content), ",240,") {
		t.Fatal("chat export", err, string(content))
	}
	u.config.Orca.DirectoryMode = false
	var tracker sessionTracker
	tracker.index(s)
	feed := tracker.poll(u, now)
	if len(feed.Recent) != 5 {
		t.Fatal("history", feed)
	}
	for _, r := range feed.Recent {
		if r.ID == c && (r.Bot != "软件开发" || r.ChatTitle != "整理接口文档") {
			t.Fatal(r)
		}
	}
	if db.exec(`UPDATE agent_session_records SET record_json=json_set(record_json,'$.conversationName','新支线名称') WHERE session_id='side'`) != nil || !u.syncOrca(false) {
		t.Fatal("rename not observed")
	}
	if u.orca.view.Chats[v.Links[c]].Title != "新支线名称" {
		t.Fatal("rename")
	}
	u.config.Orca.HideTitles = true
	u.syncOrca(true)
	raw, _ = json.Marshal(u.orca.view)
	if bytes.Contains(raw, []byte("新支线名称")) {
		t.Fatal("hidden title")
	}
	// Apple's SQLite may persist WAL sidecars even after the last writer closes.
	// Checkpoint the fixture and explicitly establish the no-sidecar precondition.
	if err := db.exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	db.close()
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(journal + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	u.config.Orca = orcaOptions{}
	u.syncOrca(true)
	if len(u.orca.view.Links) != 4 {
		t.Fatal("closed database")
	}
	if _, err := os.Stat(journal + "-shm"); !os.IsNotExist(err) {
		t.Fatal("read created sidecars")
	}
	u.config.Orca.Path = filepath.Dir(profile)
	u.syncOrca(true)
	if u.orca.view.Links[a] != v.Links[a] {
		t.Fatal("shared session store missing for custom profile")
	}
	// Simulate an incomplete SQLite WAL pair, then a successful retry.
	fixtureFile(t, journal+"-wal", "incomplete")
	if !u.syncOrca(false) || u.orca.view.Links[a] != v.Links[a] || !strings.Contains(u.orca.view.Status, "自动重试") {
		t.Fatal("lost last good view on failed auto-refresh")
	}
	if os.Remove(journal+"-wal") != nil || !u.syncOrca(false) || u.orca.view.Status != "已连接" {
		t.Fatal("retry failed")
	}
}
func TestOrcaLegacyConflictAndRules(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "自定义目录")
	fixtureFile(t, filepath.Join(root, "orca-data.json"), `{"bots":[{"name":"同名助手","id":"b","folderWorkspaceId":"w"},{"name":"同名助手","id":"z","folderWorkspaceId":"q"}]}`)
	orcaFixtureDB(t, filepath.Join(root, "agent-session-journal.db"), orcaTestTable, orcaTestRows,
		`INSERT INTO agent_session_records VALUES ('duplicate','{"location":{"workspaceId":"folder:q"},"providerHandleChain":[{"handle":{"provider":"codex","threadId":"codex-a"}}]}')`).close()
	u := indexFixture(t, home)
	u.config.Orca.Path = "~/自定义目录"
	u.syncOrca(true)
	v := u.orca.view
	id := identity("Codex", "codex-a")
	if len(v.Bots) != 2 || !v.Conflicts[id] || v.Links[id] != "" {
		t.Fatal(v)
	}
	target := v.Links[identity("Claude", "agent-secret")]
	bot := v.Chats[target].Bot
	u.config.Orca.Rules = map[string]orcaRule{id: {Bot: bot, Chat: target}, identity("Codex", "codex-b"): {Ignore: true}}
	u.config.Orca.Aliases = map[string]string{bot: "我的助手"}
	if err := u.save(u.config, false); err != nil {
		t.Fatal(err)
	}
	u.syncOrca(true)
	v = u.orca.view
	if v.Links[id] != target || v.Bots[bot] != "我的助手" || len(v.Conflicts) > 0 || v.Links[identity("Codex", "codex-b")] != "" {
		t.Fatal(v)
	}
	u.config.Orca.ManualSync = true
	fixtureFile(t, filepath.Join(root, "orca-data.json"), `{"bots":[]}`)
	if u.syncOrca(false) {
		t.Fatal("manual sync")
	}
	u.syncOrca(true)
	if len(u.orca.view.Bots) != 0 {
		t.Fatal("deleted bot")
	}
	if u.save(u.config, true) != nil {
		t.Fatal("clear")
	}
	u.syncOrca(true)
	if len(u.config.Orca.Rules) > 0 || len(u.config.Orca.Aliases) > 0 || u.orca.view != nil {
		t.Fatal("reset")
	}
}

func TestOrcaProviderSwitchAndCustomChat(t *testing.T) {
	dir := t.TempDir()
	orcaFixtureDB(t, filepath.Join(dir, "agent-session-domain.db"), orcaTestTable,
		`INSERT INTO agent_session_records VALUES ('switch', '{"location":{"workspaceId":"folder:w"},"providerHandoff":{"previousHandleChain":[{"handle":{"provider":"codex","threadId":"before"}}]},"providerHandleChain":[{"handle":{"provider":"claude","sessionId":"after"}}]}')`).close()
	rows, err := orcaRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	o := owners()
	key := identity("bot")
	o.add(orcaBot{FolderWorkspaceID: "w"}, key)
	v := newOrcaView()
	v.Bots[key] = "助手"
	v.attach(rows, o)
	a, b := identity("Codex", "before"), identity("Claude", "after")
	if v.Links[a] == "" || v.Links[a] != v.Links[b] {
		t.Fatal("provider handoff")
	}
	v.customize(orcaOptions{Rules: map[string]orcaRule{a: {Bot: key, Title: "单独聊天"}}})
	c := v.Chats[v.Links[a]]
	if !c.Manual || c.Title != "单独聊天" || v.Links[a] == v.Links[b] {
		t.Fatal("custom session title")
	}
}

func TestOrcaMultipleProfiles(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".orca")
	fixtureFile(t, filepath.Join(root, "orca-profile-index.json"), `{"profiles":[{"id":"one"},{"id":"two"}]}`)
	for _, id := range []string{"one", "two"} {
		dir := filepath.Join(root, "profiles", id)
		fixtureFile(t, filepath.Join(dir, "orca-data.json"), `{"bots":[{"id":"bot","name":"同名","folderWorkspaceId":"w"}]}`)
		orcaFixtureDB(t, filepath.Join(dir, "agent-session-domain.db"), orcaTestTable,
			`INSERT INTO agent_session_records VALUES ('same', '{"location":{"workspaceId":"folder:w"},"providerHandleChain":[{"handle":{"provider":"codex","threadId":"`+id+`"}}]}')`).close()
	}
	u := indexFixture(t, home)
	u.syncOrca(true)
	v := u.orca.view
	a, b := identity("Codex", "one"), identity("Codex", "two")
	if len(v.Bots) != 2 || len(v.Links) != 2 || v.Chats[v.Links[a]].Bot == v.Chats[v.Links[b]].Bot {
		t.Fatal("profiles merged", v)
	}
	cfg := u.config
	cfg.Orca.Rules = map[string]orcaRule{b: {Bot: v.Chats[v.Links[a]].Bot, Chat: v.Links[a]}}
	if u.save(cfg, false) != nil {
		t.Fatal("save association")
	}
	u.db.close()
	again := indexFixture(t, home)
	again.syncOrca(true)
	if again.orca.view.Links[b] != v.Links[a] {
		t.Fatal("manual association lost on relaunch")
	}
}
