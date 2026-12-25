package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The group selector and strict admission use identical pagination rules. A
// changed page count (even with a stable total) is not a complete snapshot.
func (w windowConn) adminPages(ctx context.Context, kind, path string, visit func(int64, json.RawMessage) error) error {
	seen := map[int64]bool{}
	var total, pages, size int
	for page := 1; page <= 100; page++ {
		var d struct {
			Page, Pages int
			Size        int `json:"page_size"`
			Total       *int
			Items       []json.RawMessage
		}
		err := w.request(ctx, "GET", fmt.Sprintf("/api/v1/admin/%spage=%d&page_size=100", path, page), nil, &d)
		if err != nil {
			if err == windowHTTPError(401) || err == windowHTTPError(403) {
				pathOnly, _, _ := strings.Cut(path, "?")
				return fmt.Errorf("管理端 %s第 %d 页 GET /api/v1/admin/%s · %w；核对管理 X-API-Key、管理端权限、站点前缀、代理转发及来源 IP 限制。与普通用户密码、推理额度、指纹库无关", kind, page, pathOnly, err)
			}
			if errors.Is(err, errPool) {
				return fmt.Errorf("%s第 %d 页响应格式异常或接口拒绝，请核对管理权限和版本", kind, page)
			}
			return fmt.Errorf("%s第 %d 页：%w", kind, page, err)
		}
		invalid := fmt.Errorf("%s第 %d 页分页信息不全或已变化，请等待同步后刷新", kind, page)
		if d.Page != page || d.Total == nil || d.Items == nil || len(d.Items) > 100 || d.Size < 0 || d.Size > 100 {
			return invalid
		}
		if page == 1 {
			total, pages, size = *d.Total, d.Pages, d.Size
			if total == 0 && len(d.Items) == 0 && (pages == 0 || pages == 1) {
				return nil
			}
		}
		if total < 1 || total > 10000 || pages < page || pages > 100 || d.Pages != pages || *d.Total != total || size != d.Size || len(d.Items) == 0 || len(seen)+len(d.Items) > total {
			return invalid
		}
		if size > 0 && (pages != (total+size-1)/size || len(d.Items) != min(size, total-len(seen))) {
			return invalid
		}
		for _, raw := range d.Items {
			var row struct{ ID int64 }
			if json.Unmarshal(raw, &row) != nil || row.ID < 1 || row.ID >= 1<<53 || seen[row.ID] {
				return fmt.Errorf("%s第 %d 页标识缺失或重复，请核对分页后刷新", kind, page)
			}
			seen[row.ID] = true
			if err := visit(row.ID, raw); err != nil {
				return err
			}
		}
		if page == pages {
			if len(seen) != total {
				return invalid
			}
			return nil
		}
	}
	return fmt.Errorf("%s超出 100 页，请检查管理接口分页", kind)
}

type windowMembership struct {
	Account int64 `json:"account_id"`
	Group   int64 `json:"group_id"`
}

var errMembership = errors.New("成员归属缺失或冲突，请核对 group_ids、account_groups 与分组筛选")

// Accept explicit account/group pairs on versions that omit group_ids. A
// server-side query filter alone is never membership evidence. If both sets
// are present they must agree, including other groups affected by a pause.
func memberGroups(id, group int64, ids []int64, links []windowMembership) ([]int64, error) {
	if links != nil {
		linked := make([]int64, 0, len(links))
		for _, link := range links {
			if link.Account != id {
				return nil, errMembership
			}
			linked = append(linked, link.Group)
		}
		slices.Sort(linked)
		slices.Sort(ids)
		if ids != nil && !slices.Equal(ids, linked) {
			return nil, errMembership
		}
		ids = linked
	}
	slices.Sort(ids)
	for i, n := range ids {
		if n < 1 || n >= 1<<53 || i > 0 && ids[i-1] == n {
			return nil, errMembership
		}
	}
	if !slices.Contains(ids, group) {
		return nil, errMembership
	}
	return ids, nil
}

func (w windowConn) subPool(ctx context.Context, checkGroup bool) (windowPool, error) {
	var group *windowAdminGroup
	if checkGroup {
		groups, e := w.adminGroups(ctx)
		if e != nil {
			return nil, e
		}
		for i := range groups {
			if groups[i].ID == w.Group {
				group = &groups[i].evidence
				break
			}
		}
		if group == nil {
			return nil, errors.New("分组不可用，请核对活动状态、成员总数、模型路由关闭及两项回退均为空")
		}
	}
	return w.subMembers(ctx, group, false)
}

// Only display reads may return a pool with a readiness error. Never return
// partial pages, unidentified members or contradictory group evidence.
func (w windowConn) subMembers(ctx context.Context, group *windowAdminGroup, preview bool) (windowPool, error) {
	pool := windowPool{}
	var blocked error
	var expected map[int64]bool
	if group != nil && group.Members != nil {
		expected = map[int64]bool{}
		for _, link := range group.Members {
			if link.Group != w.Group || link.Account < 1 || expected[link.Account] {
				return nil, errMembership
			}
			expected[link.Account] = true
		}
		if len(expected) != group.Count {
			return nil, errMembership
		}
	}
	path := fmt.Sprintf("accounts?group=%d&lite=1&sort_by=id&sort_order=asc&", w.Group)
	e := w.adminPages(ctx, "账号", path, func(id int64, raw json.RawMessage) error {
		var a Fields
		var v struct {
			Groups []int64            `json:"group_ids"`
			Links  []windowMembership `json:"account_groups"`
			Active *int               `json:"current_concurrency"`
		}
		if json.Unmarshal(raw, &v) != nil || json.Unmarshal(raw, &a) != nil {
			return errors.New("成员字段格式不兼容，请核对分组 ID 和 current_concurrency 类型")
		}
		groups, e := memberGroups(id, w.Group, v.Groups, v.Links)
		if e != nil || expected != nil && !expected[id] {
			return errMembership
		}
		if a.str("platform") != "openai" {
			return errors.New("包含非 OpenAI 或平台未知的成员，请核对普通分组")
		}
		r := Row{ID: id}
		now := time.Now()
		applySubState(&r, a, now.Unix())
		// Missing evidence must not be interpreted as active, quiet, or permanently off.
		var issue error
		switch {
		case a.str("updated_at") == "" || a.str("created_at") == "":
			issue = errors.New("缺少 created_at 或 updated_at，无法核对账号版本，请检查管理列表权限")
		case r.Schedulable == nil || r.BaseStatus == "":
			issue = errors.New("缺少 schedulable 或 status，请检查调度读取权限和版本")
		case v.Active == nil || *v.Active < 0:
			issue = errors.New("缺少有效 current_concurrency，无法确认排空，请核对管理接口后刷新")
		}
		for _, k := range []string{"expires_at", "rate_limit_reset_at", "overload_until", "temp_unschedulable_until"} {
			if a[k] != nil && a.str(k) != "0" && stamp(a.str(k)) <= 0 {
				issue = fmt.Errorf("成员 %s 时间无效，请核对调度状态后刷新", k)
				break
			}
		}
		if issue != nil {
			if !preview {
				return issue
			}
			blocked = issue
			// Count the unreadable row as skipped; it cannot become a target.
			mark := identity("unverified-member", w.Site.ID, w.Site.Root, id)
			pool[mark] = poolMember{ID: id, Mark: mark}
			return nil
		}
		m := poolMember{ID: id, Name: a.str("name"), Revision: a.str("updated_at"), State: r.Status, Off: !*r.Schedulable, Active: *v.Active, Relevant: true}
		m.Version = identity(id, a.str("created_at"), a.str("type"), m.Name, groups, r.BaseStatus, r.ValidUntil, r.Retry, r.Disabled, r.extraRef, r.credentialRef)
		m.Mark = probeMark(w.Site, r)
		if m.Mark == "" {
			m.Mark = identity("sub-excluded", w.Site.ID, w.Site.Root, id, m.Version)
		}
		m.Eligible = !m.Off && r.Status == "active" && !r.Disabled && r.accountRef != "" && r.creationRef != ""
		// Never pause a member that could rejoin before the approved lease ends.
		if !w.restoring && !m.Off && !m.Eligible && r.BaseStatus == "active" && !r.Disabled && r.Status != "expired" && r.Retry < now.Add(max(10*time.Minute, w.isolation)).Unix() {
			if r.Retry > now.Unix() {
				issue = fmt.Errorf("存在限流或临时冷却成员，可能在检测中恢复调度；请约 %d 秒后刷新", r.Retry-now.Unix())
			} else {
				issue = errors.New("含无法确认身份的可调度成员，请核对 OAuth 类型、名称及影子账号")
			}
			if !preview {
				return issue
			}
			blocked = issue
		}
		if _, exists := pool[m.Mark]; exists {
			return errMembership
		}
		pool[m.Mark] = m
		return nil
	})
	if e != nil {
		return nil, e
	}
	if group != nil && len(pool) != group.Count {
		return nil, fmt.Errorf("分组声明 %d 个成员，账号列表读到 %d 个；请等待同步或核对读取权限和分组筛选后刷新", group.Count, len(pool))
	}
	if len(pool) == 0 {
		return nil, errors.New("分组成员列表为空，请核对分组和账号读取权限")
	}
	return pool, blocked
}
