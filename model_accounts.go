package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A controller-owned snapshot published atomically. Never pass this structure
// to the web view, the inference client, or history. Row marks are selectors,
// not evidence that any inference request was routed to that account.
type probeSite struct {
	site         Site
	key, version string
	rows         map[string]Row
}
type probeDirectory map[string]probeSite

func probeMark(s Site, r Row) string {
	if r.Disabled || r.Excluded || r.ID <= 0 {
		return ""
	}
	if s.Platform == cpaPlatform {
		if !r.remote.writable || r.remote.workspace == "" {
			return ""
		}
	} else if r.accountRef == "" {
		return ""
	}
	return identity("probe-record", s.ID, s.Root, platform(s.Platform), r.ID, r.accountRef, r.creationRef, r.credentialRef, r.extraRef, r.remote.index, r.remote.name, r.remote.workspace)
}
func (c *Controller) probeDirectory() probeDirectory {
	d := probeDirectory{}
	for _, s := range c.prefs.Sites {
		x := c.live[s.ID]
		if x == nil {
			continue
		}
		t := probeSite{site: s, key: x.key, version: x.version, rows: map[string]Row{}}
		if x.problem == "" && !s.Disabled && s.approved() && x.key != "" {
			for _, row := range x.rows {
				if mark := probeMark(s, row); mark != "" {
					t.rows[mark] = row
				}
			}
		}
		d[s.ID] = t
	}
	return d
}

// Each self-test addresses one management record. Sub2API constructs its own
// prompt. CPA v8 can run a built-in verify; its separate read-only quota call
// uses server-side token substitution. None is a model fingerprint sample.
func (t probeSite) selfCheck(ctx context.Context, mark, model string, verify bool) modelReport {
	row := t.rows[mark]
	r := modelReport{Account: mark, Channel: identity("self-test", mark), Protocol: "management", Model: model, At: time.Now().UnixMilli(), SelfTest: platform(t.site.Platform)}
	if verify {
		r.SelfTest = "cpa-verify"
		r.Channel = identity("cpa-verify", mark)
	}
	api := newAPI(t.site.Root, t.key)
	defer api.http.CloseIdleConnections()
	var err error
	if t.site.Platform == cpaPlatform {
		for _, rt := range routes {
			if rt.version == t.version {
				api.routes = rt
			}
		}
		if api.routes.version == "" || verify && api.routes.version != "v8" {
			err = errors.New("CPA 接口版本未知，请先刷新站点")
		} else {
			var fresh Row
			fresh, _, err = api.inspectAccount(ctx, row, true)
			if err == nil && probeMark(t.site, fresh) != mark {
				err = errAccountChanged
			}
			if err == nil && ctx.Err() == nil {
				r.Requests++
				if verify {
					err = api.verifyCPA(ctx, row.remote, model)
				} else {
					var q Fields
					q, err = api.query(ctx, row.remote, usageQuery)
					if err == nil && (q.str("account_id") != row.remote.workspace || (row.identity != "" && row.identity != row.remote.workspace+"\x00"+q.str("user_id"))) {
						err = errors.New("CPA 返回的账号归属缺失或不符，请刷新核对工作区")
					}
				}
			}
		}
	} else {
		// The lite list avoids requesting a credential-bearing account export.
		var records []Fields
		records, err = api.accounts(ctx)
		if err == nil {
			err = errAccountChanged
			for _, a := range records {
				if a.str("id") != strconv.FormatInt(row.ID, 10) {
					continue
				}
				fresh := Row{ID: row.ID}
				applySubState(&fresh, a, time.Now().Unix())
				if probeMark(t.site, fresh) == mark && ctx.Err() == nil {
					r.Requests++
					err = api.subTest(ctx, row.ID, model)
				}
				break
			}
		}
	}
	if err != nil {
		r.Fault = err.Error()
	}
	if ctx.Err() == context.Canceled {
		r.Fault = "已取消"
	} else if ctx.Err() != nil {
		r.Fault = "账号自检超时，请核对管理接口与站点日志"
	}
	return r
}

var errAccountChanged = errors.New("账号或站点已变化，不可定向；请刷新列表并重新选择")

func (api *API) subTest(ctx context.Context, id int64, model string) error {
	data, _ := json.Marshal(Fields{"model_id": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.root+"/api/v1/admin/accounts/"+strconv.FormatInt(id, 10)+"/test", bytes.NewReader(data))
	if err != nil {
		return errAddress
	}
	req.Header.Set("X-API-Key", api.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	client := probeClient()
	defer client.CloseIdleConnections()
	res, err := sendProbe(client, req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("管理自检 HTTP %d · 请核对管理测试权限、网关前缀与服务端版本", res.StatusCode)
	}
	body, err := readProbeBody(res)
	if err != nil {
		return err
	}
	invalid := errors.New("未收到有效自检完成事件，请检查 Sub2API 版本和反代 SSE 配置")
	if !strings.EqualFold(strings.TrimSpace(strings.Split(res.Header.Get("Content-Type"), ";")[0]), "text/event-stream") {
		return invalid
	}
	started, done := false, false
	for line := range bytes.Lines(body) {
		data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		if !ok {
			continue
		}
		var ev struct {
			Type    string
			Success bool
			Error   string
		}
		if done || json.Unmarshal(data, &ev) != nil {
			return invalid
		}
		if ev.Type == "error" || ev.Error != "" {
			// Sub2API may report an upstream non-2xx status inside a 200 SSE.
			// Never forward its message, even if it includes additional diagnostics.
			if strings.Contains(ev.Error, "401") {
				return errors.New("Sub2API 自检报告上游 401 · 请在站点检查该账号的上游授权")
			}
			if strings.Contains(ev.Error, "429") {
				return errors.New("Sub2API 自检报告上游 429 · 请先检查限流与额度")
			}
			return errors.New("Sub2API 报告账号自检失败，请核对上游授权、额度和服务端测试记录")
		}
		switch ev.Type {
		case "test_start":
			if started {
				return invalid
			}
			started = true
		case "test_complete":
			if !ev.Success || !started {
				return invalid
			}
			done = true
		}
	}
	if !done {
		return invalid
	}
	return nil
}

// VerifyAuthFileV8 pins a single, server-defined verification prompt. It can
// update recovery state and is never substituted for quota or inference calls.
const verifyCPAPath = "/v8/management/credentials/verify"

func (api *API) verifyCPA(ctx context.Context, ref cpaRef, model string) error {
	if api.routes.version != "v8" || ref.index == "" {
		return errAccountChanged
	}
	result, err := api.cpaRequest(ctx, http.MethodPost, verifyCPAPath, Fields{"auth_index": ref.index, "model": model})
	if err != nil {
		return err
	}
	if result.str("status") != "ok" || result["verified"] != true {
		return errors.New("CPA 未确认定向推理成功，请检查该账号验证状态")
	}
	actual := fileRef(result.obj("credential"))
	if actual.index != ref.index || actual.name != ref.name || actual.workspace != ref.workspace {
		return errors.New("CPA 自检返回的账号标识缺失或不符，无法核验归属")
	}
	return nil
}
