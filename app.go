package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Request struct {
	PlainHTTP     bool   `json:"plainHTTP,omitempty"`
	AuthorizeOnce bool   `json:"authorizeOnce,omitempty"`
	ManageRoute   bool   `json:"manageRoute"`
	OperationMark string `json:"operationMark"`
	AllowCards    bool   `json:"allowCards"`
	CardMark      string `json:"cardMark"`
	Ticket        string `json:"ticket"`
	Choice        int    `json:"choice"`
	Panel         bool   `json:"-"`
	Platform      string `json:"platform"`
	Manage        bool   `json:"manage"`
	RoutingOnly   bool   `json:"routingOnly,omitempty"`
	EnabledOnly   bool   `json:"enabledOnly"`
	Target        *bool  `json:"target"`
	Action        string `json:"action"`
	Site          string `json:"site"`
	Name          string `json:"name"`
	Root          string `json:"root"`
	Key           string `json:"key"`
	Color         string `json:"color"`
	Mirror        string `json:"mirror"`
	Remember      bool   `json:"remember"`
	Disabled      bool   `json:"disabled"`
	NoDedup       bool   `json:"noDedup"`
	Minutes       int    `json:"minutes"`
	ID            int64  `json:"id"`
	Date          int64  `json:"date"`
	Link          string `json:"link"`
}
type Vault interface {
	Read(string) (string, error)
	Store(string, string) error
	Delete(string) error
}
type Controller struct {
	cardOps    cardOperations
	LegacyRead func(string) (string, error)
	Path       string
	Vault      Vault
	Notify     func(Fields)
	prefs      Preferences
	live       map[string]*connection
}

func (c *Controller) save() error {
	dir := filepath.Dir(c.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, e := json.Marshal(c.prefs)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, "prefs-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	err := f.Close()
	if e != nil {
		return e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), c.Path)
}

func (c *Controller) boot() {
	c.live = make(map[string]*connection)
	c.prefs = Preferences{Minutes: 5, Sites: []Site{}}
	warning := ""
	if b, err := os.ReadFile(c.Path); err == nil {
		var saved struct {
			Preferences
			Root     string
			Remember bool
			Renewals map[string]int64
		}
		if json.Unmarshal(b, &saved) != nil {
			warning = "本机设置无法解析，请检查设置文件"
		} else {
			c.prefs = saved.Preferences
			if len(c.prefs.Sites) == 0 && saved.Root != "" {
				if root, e := cleanRoot(saved.Root); e == nil && root == saved.Root {
					c.prefs.Sites = []Site{{ID: "first", Name: "主站", Root: root, Color: "blue", Remember: saved.Remember, Renewals: saved.Renewals}}
					if c.save() != nil {
						warning = "旧版站点已载入，但未能保存新版设置"
					}
				} else {
					warning = "旧版地址无效，请重新添加站点"
				}
			}
		}
	}
	for i, s := range c.prefs.Sites {
		c.prefs.Sites[i].Platform = platform(s.Platform)
		x := &connection{}
		if root, e := cleanSiteRoot(s.Root, s.Platform); e == nil && root == s.Root && s.approved() && s.Remember && s.LocalKey && !s.Disabled {
			x.key, _ = c.Vault.Read(root)
		}
		c.live[s.ID] = x
	}
	if c.loadCardHistory() != nil {
		warning = "操作记录不可读，已暂停远程操作，请检查本机记录文件"
	}
	c.snapshot("ready", "boot", warning)
}

func (c *Controller) commit(p Preferences) bool {
	old := c.prefs
	c.prefs = p
	if c.save() != nil {
		c.prefs = old
		c.fail("本机设置保存失败")
		return false
	}
	return true
}
func (c *Controller) fail(msg string) { c.Notify(Fields{"event": "failure", "message": msg}) }

// One controller worker owns the settings and runtime map. Site readers only
// receive their own URL/key pair and send immutable results to this worker.
func (c *Controller) handle(ctx context.Context, r Request) {
	if r.Action != "boot" {
		if !maintenanceGate.TryRLock() {
			c.fail("维护窗口运行中，站点操作已暂停")
			return
		}
		defer maintenanceGate.RUnlock()
	}
	p := c.prefs
	p.Sites = slices.Clone(p.Sites)
	i := p.index(r.Site)
	if r.Action == "cardPreview" || r.Action == "cardUse" || r.Action == "cardResolve" {
		c.handleCard(ctx, r, i)
		return
	}
	if r.Action != "refresh" {
		c.cardOps.offer = nil
	}
	if (r.Site != "" && i < 0 && !(r.Action == "refresh" && platformScope(r.Site))) || (i < 0 && (r.Action == "importKey" || r.Action == "accountStatus" || r.Action == "accountSchedule" || r.Action == "note" || r.Action == "toggle" || r.Action == "forget")) {
		c.fail("未找到站点，请重新选择")
		return
	}
	switch r.Action {
	case "boot":
		c.boot()
		return
	case "importKey":
		c.importKey(ctx, r, p, i)
		return
	case "connect", "test":
		c.connect(ctx, r, p, i)
		return
	case "refresh":
		c.refresh(ctx, r.Site)
		return
	case "accountStatus", "accountSchedule":
		c.changeAccount(ctx, p.Sites[i], r)
		return
	case "statistics":
		p.RoutingOnly, p.EnabledOnly = r.RoutingOnly, r.EnabledOnly || r.RoutingOnly
	case "general":
		if !slices.Contains([]int{0, 1, 5, 15, 30}, r.Minutes) {
			c.fail("刷新间隔无效")
			return
		}
		p.Minutes, p.NoDedup = r.Minutes, r.NoDedup
	case "forget":
		previous := c.prefs
		s := p.Sites[i]
		p.Sites = slices.Delete(p.Sites, i, i+1)
		for j := range p.Sites {
			if p.Sites[j].Mirror == s.ID {
				p.Sites[j].Mirror = ""
			}
		}
		if !c.commit(p) {
			return
		}
		if s.LocalKey && c.Vault.Delete(s.Root) != nil {
			c.prefs = previous
			_ = c.save()
			c.fail("无法删除本地密钥，请检查应用数据目录权限")
			return
		}
		delete(c.live, s.ID)
		c.snapshot("snapshot", r.Action, "")
		return
	case "toggle":
		s := &p.Sites[i]
		s.Disabled = r.Disabled
		if !c.commit(p) {
			return
		}
		x := c.live[s.ID]
		if s.Disabled {
			x.rows = nil
			x.at = 0
			x.ms = 0
			x.retryAt = 0
			x.delay = 0
			x.problem = ""
		} else {
			if root, e := cleanSiteRoot(s.Root, s.Platform); x.key == "" && s.approved() && s.Remember && s.LocalKey && e == nil && root == s.Root {
				x.key, _ = c.Vault.Read(s.Root)
			}
			if x.key != "" {
				c.refresh(ctx, s.ID)
				return
			}
		}
		c.snapshot("snapshot", r.Action, "")
		return
	case "note":
		s := &p.Sites[i]
		if r.ID <= 0 || r.Root != s.Root || len([]rune(r.Link)) > 64 {
			c.fail("请检查关联名称和站点")
			return
		}
		s.Renewals = maps.Clone(s.Renewals)
		s.Links = maps.Clone(s.Links)
		if s.Renewals == nil {
			s.Renewals = map[string]int64{}
		}
		if s.Links == nil {
			s.Links = map[string]string{}
		}
		k := strconv.FormatInt(r.ID, 10)
		if r.Date > 0 {
			s.Renewals[k] = r.Date
		} else {
			delete(s.Renewals, k)
		}
		if link := strings.TrimSpace(r.Link); link != "" {
			s.Links[k] = link
		} else {
			delete(s.Links, k)
		}
	default:
		c.fail("未知操作")
		return
	}
	if c.commit(p) {
		c.snapshot("snapshot", r.Action, "")
	}
}

// Never query a legacy item on launch, automatic refresh, editing or deletion.
// The root must be the exact one in the original saved site, not a form value.
func (c *Controller) importKey(ctx context.Context, r Request, p Preferences, i int) {
	site := &p.Sites[i]
	root, e := cleanSiteRoot(site.Root, site.Platform)
	if c.LegacyRead == nil || !site.Remember || site.LocalKey || root != site.Root || e != nil || r.Root != root {
		c.fail("此站点没有待导入的旧密钥")
		return
	}
	if httpScope(root, site.Platform) != "" && !r.PlainHTTP {
		c.fail("请确认本站 HTTP 明文传输风险")
		return
	}
	site.HTTPConsent = httpScope(root, site.Platform)
	key, e := c.LegacyRead(root)
	if e != nil || key == "" || strings.ContainsAny(key, "\r\n\t ") {
		c.fail("未能导入旧密钥。可点「编辑」手动填写并保存。")
		return
	}
	if c.Vault.Store(root, key) != nil {
		c.fail("无法保存本地密钥，旧钥匙串记录保持不变")
		return
	}
	site.LocalKey = true
	if !c.commit(p) {
		_ = c.Vault.Delete(root)
		return
	}
	if site.Disabled {
		c.snapshot("snapshot", r.Action, "")
		return
	}
	c.live[site.ID].key = key
	c.refresh(ctx, site.ID)
}

func (c *Controller) connect(ctx context.Context, r Request, p Preferences, i int) {
	r.Platform = platform(r.Platform)
	if r.Platform != cpaPlatform && r.Platform != subPlatform {
		c.fail("不支持的站点类型")
		return
	}
	if i >= 0 && platform(p.Sites[i].Platform) != r.Platform {
		c.fail("请为新平台单独添加站点")
		return
	}
	root, e := cleanSiteRoot(r.Root, r.Platform)
	if e != nil {
		c.fail(e.Error())
		return
	}
	if httpScope(root, r.Platform) != "" && !r.PlainHTTP {
		c.fail("请确认本站 HTTP 明文传输风险")
		return
	}
	key := strings.TrimSpace(r.Key)
	var old Site
	if i >= 0 {
		old = p.Sites[i]
		if root == old.Root && key == "" {
			key = c.live[old.ID].key
			if key == "" && old.Remember && old.LocalKey {
				key, _ = c.Vault.Read(root)
			}
		}
	}
	if key == "" || strings.ContainsAny(key, "\r\n\t ") {
		c.fail("请填写此站点的管理员访问密钥")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	api := newAPI(root, key)
	if r.Action == "test" {
		defer api.http.CloseIdleConnections()
		if r.Platform == cpaPlatform {
			msg, e := api.testCPA(ctx)
			if e != nil {
				c.fail(e.Error())
				return
			}
			c.Notify(Fields{"event": "tested", "message": msg})
			return
		}
		list, e := api.accounts(ctx)
		if e != nil {
			c.fail(e.Error())
			return
		}
		ms := api.latencyMS
		if len(list) > 0 {
			if _, e = api.get(ctx, "openai/accounts/"+list[0].str("id")+"/quota"); e != nil {
				c.fail("列表可读，首个账号额度查询失败 · " + e.Error())
				return
			}
		}
		c.Notify(Fields{"event": "tested", "message": fmt.Sprintf("连接成功 · %d 个账号 · 首屏延迟 %d ms", len(list), ms)})
		return
	}
	name := strings.TrimSpace(r.Name)
	if name == "" || len([]rune(name)) > 24 || strings.ContainsAny(name, "\r\n\t") {
		c.fail("站点名称应为 1–24 个字符")
		return
	}
	if !slices.Contains([]string{"blue", "teal", "purple", "amber", "rose", "slate"}, r.Color) {
		r.Color = "blue"
	}
	for j, s := range p.Sites {
		if i != j && (s.Root == root || strings.EqualFold(name, s.Name)) {
			c.fail("站点名称或地址已存在")
			return
		}
		if r.Mirror != "" && old.ID != "" && s.Mirror == old.ID {
			c.fail("请先解除其他站点对本站的镜像关联")
			return
		}
	}
	if j := p.index(r.Mirror); r.Mirror != "" && (j < 0 || j == i || p.Sites[j].Mirror != "" || r.Platform == cpaPlatform || platform(p.Sites[j].Platform) != r.Platform) {
		c.fail("请选择有效的镜像主站")
		return
	}
	site := Site{HTTPConsent: httpScope(root, r.Platform), AllowCards: r.AllowCards, Platform: r.Platform, Manage: r.Manage, ManageRoute: r.ManageRoute && r.Platform != cpaPlatform, ID: old.ID, Name: name, Root: root, Color: r.Color, Remember: r.Remember, LocalKey: r.Remember, Mirror: r.Mirror, Disabled: r.Disabled}
	if i < 0 {
		site.ID = rand.Text()
		p.Sites = append(p.Sites, site)
	} else {
		if root == old.Root {
			site.Renewals, site.Links = old.Renewals, old.Links
		}
		p.Sites[i] = site
	}
	rows, e := api.readSite(ctx, r.Platform, func(done, total int) { c.Notify(Fields{"event": "progress", "done": done, "total": total}) })
	if e != nil {
		c.fail(e.Error())
		return
	}
	ms := api.latencyMS
	previous := c.prefs
	if !c.commit(p) {
		return
	}
	if site.Remember && (!old.LocalKey || old.Root != root || r.Key != "" || c.live[old.ID].key != key) {
		if c.Vault.Store(root, key) != nil {
			c.prefs = previous
			_ = c.save()
			c.fail("本地密钥保存失败，请检查应用数据目录权限，或取消勾选「在本机记住密钥」后重试")
			return
		}
	}
	if old.LocalKey && (!site.Remember || old.Root != root) && c.Vault.Delete(old.Root) != nil {
		if site.Remember && old.Root != root {
			_ = c.Vault.Delete(root)
		}
		c.prefs = previous
		_ = c.save()
		c.fail("无法删除旧的本地密钥，请检查应用数据目录权限")
		return
	}
	x := &connection{key: key}
	if old.Root == root && c.live[site.ID].key == key {
		x = c.live[site.ID]
	}
	x.apply(rows, ms, nil, api, p.Minutes)
	c.live[site.ID] = x
	c.snapshot("snapshot", r.Action, "")
}

func (x *connection) backoff(minutes int) {
	x.delay = min(7200, 2*max(x.delay, int64(max(1, minutes)*60)))
	x.retryAt = time.Now().Unix() + x.delay
}

func (x *connection) apply(rows []Row, ms int64, err error, api *API, minutes int) {
	if api.routes.version != "" {
		x.version = api.routes.version
	}
	if api.limited.Load() {
		x.backoff(minutes)
	} else {
		x.delay = 0
		x.retryAt = 0
	}
	x.ms = ms
	if err != nil {
		x.problem = err.Error()
		return
	}
	if api.routes.version == "" && len(rows) > 0 && !slices.ContainsFunc(rows, func(r Row) bool { return r.Problem == "" }) {
		x.problem = "所有账号额度查询失败 · " + rows[0].Problem
		if x.at == 0 {
			x.rows = rows
		}
		return
	}
	// A successful CPA auth listing can coexist with per-account failures.
	// Preserve the previous readout, never its eligibility for totals or writes.
	if api.routes.version != "" {
		old := make(map[int64]Row, len(x.rows))
		for _, r := range x.rows {
			old[r.ID] = r
		}
		for i := range rows {
			r := &rows[i]
			prev, ok := old[r.ID]
			if r.Problem == "" || !ok || prev.Sample == 0 || prev.Name != r.Name {
				continue
			}
			r.Five, r.Week, r.Sample = prev.Five, prev.Week, prev.Sample
			if prev.Cards != nil {
				cached := *prev.Cards
				cached.Cached = true
				r.Cards = &cached
			}
		}
	}
	x.rows = rows
	x.at = time.Now().Unix()
	x.problem = ""
}

func (c *Controller) refresh(ctx context.Context, scope string) {
	type result struct {
		api         *API
		id          string
		rows        []Row
		ms          int64
		err         error
		progress    bool
		done, total int
	}
	results := make(chan result, 16)
	slots := make(chan struct{}, 4)
	active := 0
	for _, s := range c.prefs.Sites {
		key := c.live[s.ID].key
		if s.Disabled || key == "" || !inScope(scope, s.ID, platform(s.Platform)) || c.live[s.ID].retryAt > time.Now().Unix() {
			continue
		}
		active++
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			child, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			api := newAPI(s.Root, key)
			rows, e := api.readSite(child, s.Platform, func(done, total int) { results <- result{id: s.ID, progress: true, done: done, total: total} })
			results <- result{api: api, id: s.ID, rows: rows, ms: api.latencyMS, err: e}
		}()
	}
	progress := map[string]result{}
	done, total := 0, 0
	for active > 0 {
		x := <-results
		if x.progress {
			prev := progress[x.id]
			done += x.done - prev.done
			total += x.total - prev.total
			progress[x.id] = x
			c.Notify(Fields{"event": "progress", "done": done, "total": total})
			continue
		}
		active--
		if ctx.Err() == nil {
			c.live[x.id].apply(x.rows, x.ms, x.err, x.api, c.prefs.Minutes)
			if active > 0 {
				c.snapshot("partial", "refresh", "")
			}
		}
	}
	warning := ""
	if ctx.Err() != nil {
		warning = "已取消刷新"
	}
	reason := "refresh"
	if scope != "" {
		reason = "single"
	}
	c.snapshot("snapshot", reason, warning)
}

// Fresh installs use the product name. Reuse an existing profile in place
// so a self-update cannot lose credentials, settings or the usage index.
func supportDirectory(home string) string {
	dir := filepath.Join(home, "Library", "Application Support")
	primary := filepath.Join(dir, "QuotaPort")
	if _, err := os.Lstat(primary); !os.IsNotExist(err) {
		return primary
	}
	prior := filepath.Join(dir, "QuotaLens")
	if st, err := os.Lstat(prior); err == nil && st.IsDir() {
		return prior
	}
	return primary
}
