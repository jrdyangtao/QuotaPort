package main

import (
	"strconv"
	"strings"
)

type Site struct {
	HTTPConsent string            `json:"httpConsent,omitempty"`
	ManageRoute bool              `json:"manageRoute,omitempty"`
	AllowCards  bool              `json:"allowCards,omitempty"`
	LocalKey    bool              `json:"localKey,omitempty"`
	Platform    string            `json:"platform"`
	Manage      bool              `json:"manage"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Root        string            `json:"root"`
	Color       string            `json:"color"`
	Remember    bool              `json:"remember"`
	Disabled    bool              `json:"disabled"`
	Mirror      string            `json:"mirror,omitempty"`
	Renewals    map[string]int64  `json:"renewals,omitempty"`
	Links       map[string]string `json:"links,omitempty"`
}
type Preferences struct {
	RoutingOnly bool   `json:"routingOnly,omitempty"`
	EnabledOnly bool   `json:"enabledOnly"`
	Sites       []Site `json:"sites"`
	Minutes     int    `json:"minutes"`
	NoDedup     bool   `json:"noDedup"`
}

func (p Preferences) index(id string) int {
	for i, s := range p.Sites {
		if s.ID == id {
			return i
		}
	}
	return -1
}

// Never include origins, credentials, or upstream identifiers in popover data.
type SiteStatus struct {
	Manage      bool   `json:"manage,omitempty"`
	ManageRoute bool   `json:"manageRoute,omitempty"`
	AllowCards  bool   `json:"allowCards,omitempty"`
	Platform    string `json:"platform"`
	Version     string `json:"version,omitempty"`
	RetryAt     int64  `json:"retryAt,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	At          int64  `json:"at"`
	MS          int64  `json:"ms"`
	Error       string `json:"error"`
	Missing     bool   `json:"missing"`
	Count       int    `json:"count"`
}
type connection struct {
	version        string
	retryAt, delay int64
	key            string
	rows           []Row
	at, ms         int64
	problem        string
}

// Per-snapshot equivalence classes. Only the resulting opaque row numbers
// leave Go. Explicit links and mirror relationships can overlap.
type classes struct {
	parent []int
	seen   map[[2]string]int
}

func (g *classes) find(i int) int {
	for i != g.parent[i] {
		g.parent[i] = g.parent[g.parent[i]]
		i = g.parent[i]
	}
	return i
}
func (g *classes) join(i int, namespace, value string) {
	if value == "" {
		return
	}
	k := [2]string{namespace, value}
	if j, ok := g.seen[k]; ok {
		g.parent[g.find(i)] = g.find(j)
	} else {
		g.seen[k] = i
	}
}
func (g *classes) add() { g.parent = append(g.parent, len(g.parent)) }

func (c *Controller) snapshot(event, reason, warning string) {
	sites := []SiteStatus{}
	rows := []Row{}
	notes := map[string]int64{}
	var at int64
	connected := false
	local := classes{seen: make(map[[2]string]int)}
	global := classes{seen: make(map[[2]string]int)}
	mirrors := map[string]int{}
	for _, s := range c.prefs.Sites {
		if !s.Disabled {
			mirrors[first(s.Mirror, s.ID)]++
		}
	}
	for _, s := range c.prefs.Sites {
		if s.Disabled {
			continue
		}
		x := c.live[s.ID]
		status := SiteStatus{Manage: s.Manage, ManageRoute: s.ManageRoute, AllowCards: s.AllowCards, Platform: platform(s.Platform), Version: x.version, RetryAt: x.retryAt, ID: s.ID, Name: s.Name, Color: s.Color, At: x.at, MS: x.ms, Error: x.problem, Missing: x.key == "", Count: len(x.rows)}
		if status.Missing {
			switch {
			case s.Remember && !s.LocalKey:
				status.Error = "请重新填写密钥或导入旧密钥"
			case s.LocalKey:
				status.Error = "本地密钥读取失败，请编辑站点重新填写"
			default:
				status.Error = "请在站点管理中填写密钥"
			}
		} else {
			connected = true
		}
		sites = append(sites, status)
		at = max(at, x.at)
		for k, t := range s.Renewals {
			notes[s.ID+":"+k] = t
		}
		for _, r := range x.rows {
			i := len(rows)
			id := strconv.FormatInt(r.ID, 10)
			r.Site = s.ID
			if s.AllowCards {
				r.CardMark = cardMarker(s, r)
				r.CardBlock = c.cardBlock(s, r)
			}
			r.Platform = platform(s.Platform)
			if status.Error == "" {
				r.CanManage, r.CanRoute = allowedControls(s, r)
				r.StatusOnce = oneTimeStatus(s, r)
				r.ProbeMark = probeMark(s, r)
				if r.CanManage || r.CanRoute {
					r.OperationMark = operationMark(s, r)
				}
			}
			r.Offline = status.Error != ""
			r.Duplicate = false // Re-evaluate each window independently, including after a site goes offline.
			link := strings.TrimSpace(s.Links[id])
			family := first(s.Mirror, s.ID)
			local.add()
			global.add()
			local.join(i, s.ID, r.identity)
			global.join(i, s.ID, r.identity)
			if !c.prefs.NoDedup {
				global.join(i, "@identity", r.identity)
			}
			global.join(i, "@manual", link)
			if mirrors[family] > 1 {
				global.join(i, "@mirror:"+family, id)
			}
			r.Unknown = r.identity == "" && link == ""
			rows = append(rows, r)
		}
	}
	sizes := map[int]int{}
	for i := range rows {
		rows[i].Group = 1 + global.find(i)
		rows[i].Local = 1 + local.find(i)
		sizes[rows[i].Group]++
	}
	for i := range rows {
		rows[i].Unknown = rows[i].Unknown && len(sites) > 1 && sizes[rows[i].Group] == 1
	}
	data := Fields{"event": event, "reason": reason, "prefs": c.prefs, "hasKey": connected, "sites": sites, "rows": rows, "notes": notes, "warning": warning, "time": at}
	if c.cardOps.reply != nil {
		data["cardReply"] = c.cardOps.reply
		c.cardOps.reply = nil
	}
	if event == "ready" || reason == "card" || reason == "accountStatus" {
		data["cardHistory"] = c.publicHistory()
	}
	c.Notify(data)
}
