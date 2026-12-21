package main

import (
	"context"
	"crypto/rand"
	"slices"
	"time"
)

type cardReply struct {
	Panel                                         bool
	Status, Note, Ticket, Site, Account, Platform string
	Until                                         int64
	Choice                                        int
	Before, After                                 *cardReading
}
type cardOffer struct {
	preview    cardReply
	site, mark string
	id         int64
}

func cardInventory(r Row) string {
	if r.Cards == nil {
		return ""
	}
	return identity("inventory", r.Cards.Count, r.Cards.Dates)
}
func cardMarker(s Site, r Row) string {
	var ids []string
	for _, v := range r.creditIDs {
		ids = append(ids, v.id)
	}
	return identity("offer", s.ID, s.Root, s.Platform, r.ID, r.identity, r.Name, cardInventory(r), ids)
}
func verifyCards(r Row, cpa bool) string {
	now := time.Now().Unix()
	if r.Offline || r.Problem != "" || r.Duplicate || r.Sample <= 0 || r.Sample > now+120 || r.Cards == nil || r.Cards.Cached {
		return "仅可使用在线账号的实时重置卡，请先刷新"
	}
	if r.Cards.Count < 1 {
		return "当前没有可用重置卡"
	}
	if len(r.Cards.Dates) != r.Cards.Count || r.Cards.Dates[0] <= now {
		return "卡片已过期或到期时间不完整，请刷新后核对"
	}
	if cpa {
		if len(r.creditIDs) != r.Cards.Count {
			return "CPA 没有提供完整的可用卡片标识，请在管理面板核对"
		}
		for i, cr := range r.creditIDs {
			if cr.expires != r.Cards.Dates[i] {
				return "卡片信息不一致，请刷新"
			}
		}
	}
	if r.Five == nil && r.Week == nil {
		return "无法核对当前额度"
	}
	for _, w := range []*Window{r.Five, r.Week} {
		if w != nil && w.Reset > 0 && w.Reset <= now {
			return "已到额度重置时间，请先刷新"
		}
	}
	return ""
}
func sameWindows(a *cardReading, b Row) bool {
	for i, w := range []*Window{b.Five, b.Week} {
		prev := []*Window{a.Five, a.Week}[i]
		if (prev == nil) != (w == nil) {
			return false
		}
		if w != nil && (prev.Left != w.Left || prev.Reset-w.Reset > 60 || w.Reset-prev.Reset > 60) {
			return false
		}
	}
	return true
}

func (c *Controller) handleCard(ctx context.Context, req Request, index int) {
	// A single serial owner, also shared with site editing and auto refresh.
	offer := c.cardOps.offer
	c.cardOps.offer = nil
	reply := &cardReply{Status: "failed", Panel: req.Panel, Note: "未提交，请重新选择账号"}
	defer func() {
		c.cardOps.reply = reply
		c.snapshot("snapshot", "card", "")
	}()
	lock, e := c.lockHistory()
	if e != nil {
		reply.Note = "操作记录正被占用或无法写入，未提交"
		return
	}
	defer lock.Close()
	if c.loadCardHistory() != nil {
		reply.Note = "本机历史记录不可读，已暂停用卡"
		return
	}
	if req.Action == "cardResolve" {
		if req.Panel {
			return
		}
		for i := range c.cardOps.history {
			item := &c.cardOps.history[i]
			if item.ID != req.Ticket || item.Status != "pending" {
				continue
			}
			if time.Now().Unix()-item.At < 120 {
				reply.Note = "请等待两分钟后再核对，避免服务器仍在处理"
				return
			}
			item.Status = "checked"
			item.Note += " · 已由用户在站点核对"
			if c.saveCardHistory() != nil {
				_ = c.loadCardHistory()
				reply.Note = "保存核对结果失败"
				return
			}
			reply.Status = "checked"
			reply.Note = "已标记为人工核对。没有发送用卡请求。"
			return
		}
		return
	}
	if index < 0 || req.ID <= 0 {
		return
	}
	s := c.prefs.Sites[index]
	x := c.live[s.ID]
	cpa := s.Platform == cpaPlatform
	if !s.AllowCards || s.Disabled || x == nil || x.key == "" || x.problem != "" || x.retryAt > time.Now().Unix() {
		reply.Note = "站点未授权、离线或正在限流，未提交"
		return
	}
	pos := slices.IndexFunc(x.rows, func(r Row) bool { return r.ID == req.ID })
	if pos < 0 {
		return
	}
	previous := x.rows[pos]
	reply.Account, reply.Site, reply.Platform = previous.Name, s.Name, platform(s.Platform)
	mark := cardMarker(s, previous)
	confirm := req.Action == "cardUse"
	if confirm {
		if offer == nil || req.Ticket == "" || req.Ticket != offer.preview.Ticket || offer.preview.Panel != req.Panel ||
			offer.site != s.ID || offer.id != req.ID || offer.mark != mark || time.Now().Unix() >= offer.preview.Until {
			reply.Note = "确认已失效或已处理，请先核对操作记录"
			return
		}
	} else if req.CardMark != mark {
		reply.Note = "账号或卡片已更新，请重新打开详情"
		return
	}
	if problem := c.cardBlock(s, previous); problem != "" {
		reply.Note = problem
		return
	}
	if problem := verifyCards(previous, cpa); problem != "" {
		reply.Note = problem
		return
	}
	if req.Choice < 0 || req.Choice >= previous.Cards.Count || (!cpa && req.Choice != 0) {
		return
	}
	reply.Choice = req.Choice
	reply.Before = cardRead(previous)
	expiry := previous.Cards.Dates[req.Choice]
	fail := func(msg string) {
		reply.Note = msg
		if confirm {
			if _, err := c.addEntry(s, previous, expiry, "failed", msg); err != nil {
				reply.Note += "。本机记录保存失败"
			}
		}
	}
	api := newAPI(s.Root, x.key)
	defer api.http.CloseIdleConnections()
	defer func() {
		if api.limited.Load() {
			x.backoff(c.prefs.Minutes)
		}
	}()
	pre, cancel := context.WithTimeout(ctx, 45*time.Second)
	fresh, err := api.cardAccount(pre, previous, cpa)
	cancel()
	if err != nil || api.limited.Load() {
		if err != nil {
			fail("重新核对失败，未提交 · " + err.Error())
		} else {
			fail("站点限流，未提交")
		}
		return
	}
	x.rows[pos] = fresh
	if msg := c.cardBlock(s, fresh); msg != "" {
		fail(msg)
		return
	}
	if msg := verifyCards(fresh, cpa); msg != "" {
		fail(msg)
		return
	}
	if fresh.Sample < time.Now().Unix()-300 {
		fail("站点返回的额度读数已超过 5 分钟，未提交，请刷新后核对")
		return
	}
	if cardMarker(s, fresh) != mark || !slices.Equal(previous.creditIDs, fresh.creditIDs) {
		fail("卡片清单已变化，未消费，请重新选择")
		return
	}
	reply.Before = cardRead(fresh)
	if !confirm {
		reply.Status = "preview"
		reply.Note = ""
		reply.Ticket = rand.Text()
		reply.Until = time.Now().Unix() + 90
		c.cardOps.offer = &cardOffer{preview: *reply, site: s.ID, id: req.ID, mark: mark}
		return
	}
	if time.Now().Unix() >= offer.preview.Until || !sameWindows(offer.preview.Before, fresh) || ctx.Err() != nil {
		fail("额度已变化或确认已超时，未消费，请重新确认")
		return
	}
	item, err := c.addEntry(s, fresh, expiry, "pending", "提交结果尚未确认，可能已扣卡，请在站点核对")
	if err != nil {
		reply.Note = "无法保存操作记录，未提交用卡请求"
		return
	}
	result := api.spendCard(ctx, fresh, req.Choice, cpa)
	item.Status, item.Note = result.status, result.note
	if result.expiry > 0 {
		item.Expires = result.expiry
	}
	if result.status != "failed" {
		readback, done := context.WithTimeout(context.Background(), 45*time.Second)
		defer done()
		if result.status == "done" && cpa && !api.recoverCPA(readback, fresh) {
			item.Note += "。CPA 调度恢复未确认，请在站点检查冷却状态"
		}
		after, readErr := api.cardAccount(readback, fresh, cpa)
		if readErr == nil && after.Cards != nil && (after.Cards.Cached || result.status == "done" && cardInventory(after) == item.Inventory) {
			after.Cards = nil
		}
		// Never leave old copies contributing stale cards or quotas.
		for _, site := range c.prefs.Sites {
			peer := c.live[site.ID]
			if peer == nil {
				continue
			}
			for j, row := range peer.rows {
				if !intersects(item.Keys, cardKeys(site, row)) {
					continue
				}
				peer.rows[j].Problem = "用卡后等待读取最新数据"
				peer.rows[j].Cards = nil
				if readErr == nil && row.identity != "" && row.identity == after.identity {
					peer.rows[j].Five, peer.rows[j].Week = after.Five, after.Week
					peer.rows[j].Sample = after.Sample
					peer.rows[j].Limited = after.Limited
					peer.rows[j].Problem = row.Problem
					peer.rows[j].Cards = after.Cards
					peer.rows[j].creditIDs = nil
				}
			}
		}
		if readErr == nil {
			x.rows[pos] = after
			item.After = cardRead(after)
			if after.Cards == nil {
				item.Note += "。卡数仍待同步，请稍后只刷新额度"
			}
		} else {
			item.Note += "。额度回读失败，请稍后只刷新额度"
		}
	}
	reply.Status, reply.Note, reply.After = item.Status, item.Note, item.After
	if c.saveCardHistory() != nil {
		_ = c.loadCardHistory()
		reply.Note += "。结果未能保存，请在操作记录中核对，勿重复提交"
	}
}
