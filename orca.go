package main

import (
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
)

// Options and user edits are the only Orca data persisted in QuotaPort.
// All detected names are in memory and can be rebuilt with Orca closed.
type orcaOptions struct {
	Disabled, DirectoryMode, HideTitles, ManualSync bool
	Path                                            string
	Aliases                                         map[string]string
	Rules                                           map[string]orcaRule
}
type orcaRule struct {
	Bot, Chat, Title string
	Ignore           bool
}
type orcaChat struct {
	Bot, Title   string
	Home, Manual bool
}
type orcaView struct {
	Bots      map[string]string
	Chats     map[string]orcaChat
	Links     map[string]string
	Conflicts map[string]bool
	Status    string
	Sources   int
}
type orcaCache struct {
	stamp string
	view  *orcaView
}

var orcaKey = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (o orcaOptions) valid() bool {
	if len(o.Aliases) > 5000 || len(o.Rules) > 20000 {
		return false
	}
	if p := o.Path; p != "" {
		if (!filepath.IsAbs(p) && !strings.HasPrefix(p, "~/")) || len(p) > 2048 || strings.ContainsAny(p, "\x00\r\n") || strings.Contains(p, "..") || filepath.Clean(p) == "/" || filepath.Clean(p) == "~" {
			return false
		}
	}
	for key, v := range o.Aliases {
		if !orcaKey.MatchString(key) || len([]rune(v)) > 70 {
			return false
		}
	}
	for key, r := range o.Rules {
		if !orcaKey.MatchString(key) || len([]rune(r.Title)) > 70 || (!r.Ignore && !orcaKey.MatchString(r.Bot)) || (r.Chat != "" && !orcaKey.MatchString(r.Chat)) {
			return false
		}
	}
	return true
}

func newOrcaView() *orcaView {
	return &orcaView{Bots: map[string]string{}, Chats: map[string]orcaChat{}, Links: map[string]string{}, Conflicts: map[string]bool{}}
}

func (v *orcaView) link(session, chat string) {
	if v.Conflicts[session] {
		return
	}
	if old := v.Links[session]; old != "" && old != chat {
		delete(v.Links, session)
		v.Conflicts[session] = true
		return
	}
	v.Links[session] = chat
}

type orcaOwners struct {
	workspaces, homes map[string]string
}

func owners() orcaOwners { return orcaOwners{map[string]string{}, map[string]string{}} }
func (o orcaOwners) add(bot orcaBot, key string) {
	put := func(m map[string]string, id string) {
		if id == "" {
			return
		}
		if old, ok := m[id]; ok && old != key {
			m[id] = ""
			return
		}
		m[id] = key
	}
	if bot.FolderWorkspaceID != "" {
		put(o.workspaces, "folder:"+bot.FolderWorkspaceID)
	}
	put(o.homes, bot.ChatSessionID)
}

func (v *orcaView) attach(rows map[string]*orcaRecord, o orcaOwners) {
	// Only committed /clear edges share a chat. A fork remains a distinct chat.
	prev := map[string]string{}
	for id, r := range rows {
		if next := rows[r.next]; next != nil && r.workspace == next.workspace {
			if _, dup := prev[r.next]; dup {
				prev[r.next] = ""
			} else {
				prev[r.next] = id
			}
		}
	}
	for _, r := range rows {
		if prev[r.id] != "" {
			continue
		}
		bot := o.workspaces[r.workspace]
		home := false
		var title string
		var ids []string
		for x := r; x != nil; {
			if owner, ok := o.homes[x.id]; ok {
				if owner == "" || bot != "" && owner != bot {
					bot = ""
					break
				}
				bot = owner
				home = true
			}
			if x.title != "" {
				title = x.title
			}
			ids = append(ids, x.sessions...)
			if x.next == "" || prev[x.next] != x.id {
				break
			}
			x = rows[x.next]
		}
		if bot == "" {
			continue
		}
		key := identity("orca-chat", bot, r.id)
		if home {
			title = "主聊天"
		}
		if title == "" {
			title = "支线聊天 " + key[:6]
		}
		v.Chats[key] = orcaChat{Bot: bot, Title: title, Home: home}
		for _, id := range ids {
			v.link(id, key)
		}
	}
}

func (v *orcaView) readSource(src orcaSource) bool {
	global := owners()
	partial := false
	dirs := src.profiles
	if len(dirs) == 0 {
		dirs = []string{src.root}
	}
	for _, dir := range dirs {
		bots, err := orcaBots(dir)
		if err != nil {
			partial = true
			continue
		}
		local := owners()
		for _, b := range bots {
			if b.ID == "" || strings.TrimSpace(b.Name) == "" {
				continue
			}
			key := identity("orca-bot", dir, b.ID)
			v.Bots[key] = shortTitle(b.Name)
			global.add(b, key)
			local.add(b, key)
		}
		if dir != src.root && len(bots) > 0 {
			records, e := orcaRecords(dir)
			if e != nil {
				partial = true
			} else {
				v.attach(records, local)
			}
		}
	}
	if len(global.homes)+len(global.workspaces) > 0 {
		records, e := orcaRecords(src.root)
		if e != nil {
			partial = true
		} else {
			v.attach(records, global)
		}
	}
	return partial
}
func (v *orcaView) customize(o orcaOptions) {
	for key, name := range o.Aliases {
		if v.Bots[key] != "" && strings.TrimSpace(name) != "" {
			v.Bots[key] = shortTitle(name)
		}
	}
	for id, rule := range o.Rules {
		if rule.Ignore {
			delete(v.Links, id)
			delete(v.Conflicts, id)
			continue
		}
		if v.Bots[rule.Bot] == "" {
			continue
		}
		chat := rule.Chat
		if chat == "" {
			chat = identity("orca-manual", rule.Bot, id)
			name := shortTitle(rule.Title)
			if name == "" {
				name = "支线聊天 " + id[:6]
			}
			v.Chats[chat] = orcaChat{Bot: rule.Bot, Title: name, Manual: true}
		}
		if v.Chats[chat].Bot != rule.Bot || (rule.Chat != "" && v.Chats[chat].Manual) {
			continue
		}
		delete(v.Conflicts, id)
		v.Links[id] = chat
	}
	if o.HideTitles {
		for key, c := range v.Chats {
			if !c.Home {
				c.Title = "支线聊天 " + key[:6]
				v.Chats[key] = c
			}
		}
	}
}

func (u *usageIndex) syncOrca(force bool) bool {
	o := u.config.Orca
	if o.Disabled || u.config.Paused {
		changed := u.orca.view != nil
		u.orca = orcaCache{}
		return changed
	}
	if !force && u.orca.view != nil && o.ManualSync {
		return false
	}
	roots, stamp := orcaSources(u.home, o.Path)
	if !force && stamp == u.orca.stamp {
		return false
	}
	v := newOrcaView()
	v.Sources = len(roots)
	partial := false
	for _, src := range roots {
		if v.readSource(src) {
			partial = true
		}
	}
	v.customize(o)
	switch {
	case partial:
		v.Status = "部分数据未能读取，请检查 Orca 版本及目录权限"
	case len(roots) == 0:
		v.Status = "未检测到 Orca 数据，可手动指定目录"
	case len(v.Bots) == 0:
		v.Status = "已检测到 Orca，未找到 Bot"
	case len(v.Links) == 0:
		v.Status = "已读取 Bot，暂未匹配到本机会话 ID"
	default:
		v.Status = "已连接"
	}
	if partial {
		// Retry even without a file change. An automatic refresh while Orca
		// is writing must not move the user's history to a different group.
		stamp = ""
		if prev := u.orca.view; !force && prev != nil && len(prev.Links) > 0 {
			cached := *prev
			cached.Status = "暂时无法读取 Orca，沿用上次关联并自动重试"
			v = &cached
		}
	}
	changed := !reflect.DeepEqual(v, u.orca.view)
	u.orca = orcaCache{stamp: stamp, view: v}
	return changed
}

func (v *orcaView) decorate(feed *sessionFeed) {
	if v == nil {
		return
	}
	for _, list := range [][]sessionItem{feed.Active, feed.Recent} {
		for i := range list {
			row := &list[i]
			if c, ok := v.Chats[v.Links[row.ID]]; ok {
				row.Bot = v.Bots[c.Bot]
				row.ChatTitle = c.Title
			}
		}
	}
}

const botPrefix = "@bot/"

func (s *usageSnapshot) byBot() bool {
	return s.Orca != nil && !s.Config.Orca.DirectoryMode && len(s.Orca.Bots) > 0
}
func (s *usageSnapshot) groupKey(b *usageBucket) string {
	if s.byBot() && !s.Config.Projects[b.Project].Hidden {
		if c, ok := s.Orca.Chats[s.Orca.Links[b.Session]]; ok {
			return botPrefix + c.Bot
		}
	}
	return b.Project
}
func (s *usageSnapshot) groupName(k string) string {
	if s.Orca != nil && strings.HasPrefix(k, botPrefix) {
		return s.Orca.Bots[strings.TrimPrefix(k, botPrefix)]
	}
	return s.Config.name(k)
}
