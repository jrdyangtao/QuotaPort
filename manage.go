package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Sub2API keeps administrative status and the scheduling switch independent.
// Never infer either write target from a temporary limit or the quota itself.
func applySubState(r *Row, a Fields, now int64) {
	r.BaseStatus = a.str("status")
	r.Status = r.BaseStatus
	r.Disabled = r.Status == "disabled" || r.Status == "inactive" || a.flag("disabled")
	r.ValidUntil = stamp(a.str("expires_at"))
	r.Excluded = r.Disabled || r.Status == "expired"
	r.Schedulable = nil
	if sched, ok := a["schedulable"].(bool); ok {
		r.Schedulable = &sched
	}
	r.accountRef = ""
	if strings.EqualFold(a.str("platform"), "openai") && strings.EqualFold(a.str("type"), "oauth") &&
		a.str("name") != "" && r.ID > 0 && r.ID < 1<<53 && !a.flag("is_shadow") && !a.flag("is_spark_shadow") &&
		!a.obj("extra").flag("is_spark_shadow") && (a.str("parent_account_id") == "" || a.str("parent_account_id") == "0") {
		r.accountRef = identity("sub-record", a.str("id"), a.str("name"), a.str("created_at"),
			a.obj("credentials").str("email"), a.obj("extra").str("email"))
	}
	limit := stamp(a.str("rate_limit_reset_at"))
	cooldown := max(stamp(a.str("overload_until")), stamp(a.str("temp_unschedulable_until")))
	r.Retry = max(limit, cooldown)
	if r.Status == "active" {
		switch {
		case r.Disabled:
			r.Status = "disabled"
		case r.ValidUntil > 0 && r.ValidUntil <= now:
			r.Status = "expired"
		case r.Schedulable != nil && !*r.Schedulable:
			r.Status = "paused"
		case limit > now:
			r.Status = "rate_limited"
		case cooldown > now:
			r.Status = "unavailable"
		}
	}
}

func (s *trayState) includes(r Row, now int64) bool {
	if !s.EnabledOnly && !s.RoutingOnly {
		return true
	}
	if r.Disabled || r.Excluded || r.Status == "inactive" || r.Status == "disabled" || r.Status == "expired" || r.ValidUntil > 0 && r.ValidUntil <= now {
		return false
	}
	if !s.RoutingOnly {
		return true
	}
	if r.Limited || r.Status != "active" || r.Retry > now || r.Platform != cpaPlatform && (r.Schedulable == nil || !*r.Schedulable) {
		return false
	}
	for _, w := range []*Window{r.Five, r.Week} {
		if w != nil && (w.Left <= 0 || w.Reset > 0 && w.Reset <= now) {
			return false
		}
	}
	return r.Five != nil || r.Week != nil
}

func allowedControls(s Site, r Row) (bool, bool) {
	if s.Disabled {
		return false, false
	}
	if s.Platform == cpaPlatform {
		return s.Manage && r.remote.writable, false
	}
	if platform(s.Platform) != subPlatform || r.accountRef == "" ||
		(r.BaseStatus != "active" && r.BaseStatus != "inactive") || (r.Disabled != (r.BaseStatus == "inactive")) {
		return false, false
	}
	return s.Manage, s.ManageRoute && r.Schedulable != nil
}

func operationMark(s Site, r Row) string {
	return identity("controls", s.ID, s.Name, s.Root, platform(s.Platform), s.Manage, s.ManageRoute, r.ID, r.Name,
		r.accountRef, r.BaseStatus, r.Disabled, r.Schedulable, r.ValidUntil, r.remote.index, r.remote.name, r.remote.workspace)
}

func controlState(r Row, route bool) bool {
	if route {
		return r.Schedulable != nil && !*r.Schedulable
	}
	return r.Disabled
}
func stateText(route, off bool) string {
	if route {
		if off {
			return "已暂停调度"
		}
		return "已开启调度"
	}
	if off {
		return "已停用"
	}
	return "已启用"
}

// Read the chosen record again, independent of any display group or mirror.
// The only account identifiers sent by the view are a site-local ID and digest.
func (api *API) inspectAccount(ctx context.Context, prev Row, cpa bool) (Row, Fields, error) {
	changed := errors.New("账号身份或授权范围已变化，请刷新后再操作")
	r := prev
	if cpa {
		files, err := api.cpaFiles(ctx)
		if err != nil {
			return Row{}, nil, err
		}
		for _, a := range files {
			if fileRef(a) != prev.remote {
				continue
			}
			if a.str("email") != "" && a.str("email") != prev.Name {
				return Row{}, nil, changed
			}
			r.Disabled = a.flag("disabled")
			r.Status, r.Reason, r.Retry = cpaStatus(a), cpaReason(a), stamp(a.str("next_retry_after"))
			if r.Disabled != (r.Status == "disabled") {
				return Row{}, nil, changed
			}
			r.Excluded = r.Disabled || r.Status == "inactive" || r.Status == "expired"
			return r, a, nil
		}
		return Row{}, nil, changed
	}
	id := strconv.FormatInt(prev.ID, 10)
	a, err := api.get(ctx, "accounts/"+id)
	if err != nil {
		return Row{}, nil, err
	}
	applySubState(&r, a, time.Now().Unix())
	if a.str("id") != id || r.accountRef == "" || prev.accountRef != r.accountRef ||
		(r.BaseStatus != "active" && r.BaseStatus != "inactive") || r.Disabled != (r.BaseStatus == "inactive") {
		return Row{}, nil, changed
	}
	return r, a, nil
}

// Send a single, minimal update. No fallback to bulk edits or to another
// version, and no implicit change to the other switch.
func (api *API) setControl(ctx context.Context, r Row, cpa, route, off bool) error {
	if cpa {
		_, err := api.cpaRequest(ctx, http.MethodPatch, api.routes.list+"/status", Fields{
			"auth_index": r.remote.index, "name": r.remote.name, "disabled": off})
		return err
	}
	endpoint := "accounts/" + strconv.FormatInt(r.ID, 10)
	method := http.MethodPut
	payload := Fields{"status": "active"}
	if off {
		payload["status"] = "inactive"
	}
	if route {
		method = http.MethodPost
		endpoint += "/schedulable"
		payload = Fields{"schedulable": !off}
	}
	body, _ := json.Marshal(payload)
	_, err := api.subRequest(ctx, method, endpoint, bytes.NewReader(body))
	return err
}

func (c *Controller) changeAccount(ctx context.Context, s Site, req Request) {
	x := c.live[s.ID]
	if s.Disabled || x == nil || x.key == "" || x.problem != "" || x.retryAt > time.Now().Unix() ||
		req.Target == nil || req.ID <= 0 || req.Root != "" && req.Root != s.Root {
		c.fail("请检查站点连接、限流状态和远程权限")
		return
	}
	pos := slices.IndexFunc(x.rows, func(r Row) bool { return r.ID == req.ID })
	if pos < 0 {
		c.fail("账号已变化，请刷新")
		return
	}
	row := x.rows[pos]
	route, off := req.Action == "accountSchedule", *req.Target
	manage, schedule := allowedControls(s, row)
	if route && !schedule || !route && !manage || req.OperationMark != operationMark(s, row) || controlState(row, route) == off {
		c.fail("账号、状态或站点授权已变化，请重新确认")
		return
	}
	lock, err := c.lockHistory()
	if err != nil {
		c.fail("操作记录正被占用或无法写入，未提交")
		return
	}
	defer lock.Close()
	if c.loadCardHistory() != nil {
		c.fail("操作记录不可读，未提交")
		return
	}
	api := newAPI(s.Root, x.key)
	defer api.http.CloseIdleConnections()
	cpa := s.Platform == cpaPlatform
	before, _, err := api.inspectAccount(ctx, row, cpa)
	if err != nil || ctx.Err() != nil || operationMark(s, before) != req.OperationMark {
		if api.limited.Load() {
			x.backoff(c.prefs.Minutes)
			c.snapshot("snapshot", "accountStatus", errLimited.Error())
			return
		}
		if err != nil {
			c.fail(err.Error())
			return
		}
		c.fail("远程状态已变化或请求已取消，未提交，请刷新后核对")
		return
	}
	op := "启用账号"
	if off {
		op = "停用账号"
	}
	if route {
		op = "开启调度"
		if off {
			op = "暂停调度"
		}
	}
	record, err := c.persistEntry(storedCard{cardEntry: cardEntry{ID: rand.Text(), Site: s.Name, Account: row.Name,
		Platform: platform(s.Platform), Operation: op, At: time.Now().Unix(), From: stateText(route, !off), To: stateText(route, off),
		Status: "unverified", Note: "结果未确认，请刷新站点核对"}, Keys: []string{identity("control", s.ID, row.ID)}})
	if err != nil {
		c.fail("无法保存操作记录，未提交")
		return
	}
	writeErr := api.setControl(ctx, before, cpa, route, off)
	// A timeout can happen after the server commits. Only re-read, never repeat.
	verify, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	after, data, readErr := api.inspectAccount(verify, before, cpa)
	warning := ""
	if readErr != nil || route && after.Schedulable == nil {
		warning = "远程操作结果未确认，请刷新站点核对"
		if api.limited.Load() {
			warning = "站点限流，结果未确认，请稍后刷新核对"
		}
		record.Note = warning
		x.problem = warning
	} else {
		record.Actual = stateText(route, controlState(after, route))
		if controlState(after, route) != off {
			record.Status = "unchanged"
			warning = "站点未确认变更，已读取实际状态"
			if writeErr != nil {
				warning = writeErr.Error()
			}
			record.Note = warning
		} else {
			record.Status = "changed"
			record.Note = "已回读站点并确认"
			if writeErr != nil {
				record.Note = "写入响应异常，已回读确认目标状态"
			}
			if cpa && !off {
				after = api.cpaRow(verify, data)
			}
			if !cpa {
				if route && before.Disabled != after.Disabled || !route && !sameSwitch(before.Schedulable, after.Schedulable) {
					warning = "另一开关也发生了变化，请核对站点状态"
					record.Note += "。" + warning
				}
				if !off {
					q, err := api.get(verify, "openai/accounts/"+strconv.FormatInt(after.ID, 10)+"/quota")
					if err == nil {
						after = readRow(data, q, "", time.Now().Unix())
					} else {
						after.Problem = err.Error()
					}
				}
			}
			if !off && after.Problem != "" {
				record.Note += "。额度回读失败，请稍后刷新"
			}
		}
		after.OperationNote = op + " · " + record.Note
		x.rows[pos] = after
	}
	if api.limited.Load() {
		x.backoff(c.prefs.Minutes)
	}
	if c.saveCardHistory() != nil {
		_ = c.loadCardHistory()
		warning += " 结果未能保存，请刷新后核对"
	}
	c.snapshot("snapshot", "accountStatus", strings.TrimSpace(warning))
}

func sameSwitch(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
