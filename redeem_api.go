package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Credit identifiers are strictly native. Only the ordinal and expiry
// of each selectable item in a short-lived preview reach the UI.
type creditRef struct {
	id      string
	expires int64
}

func selectableCredits(data Fields, now int64) []creditRef {
	items, _ := data["credits"].([]any)
	var out []creditRef
	seen := map[string]bool{}
	for _, obj := range items {
		raw, _ := obj.(map[string]any)
		m := Fields(raw)
		expires := stamp(m.str("expires_at"))
		if m.str("status") != "available" || expires <= now || first(m.str("reset_type"), m.str("resetType")) != "codex_rate_limits" {
			continue
		}
		id := m.str("id")
		if id == "" || len(id) > 512 || strings.ContainsAny(id, "\r\n$") || seen[id] {
			return nil
		}
		seen[id] = true
		out = append(out, creditRef{id, expires})
	}
	slices.SortFunc(out, func(a, b creditRef) int {
		if a.expires < b.expires {
			return -1
		}
		if a.expires > b.expires {
			return 1
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func (api *API) cardAccount(ctx context.Context, previous Row, cpa bool) (Row, error) {
	if cpa {
		files, err := api.cpaFiles(ctx)
		if err != nil {
			return Row{}, err
		}
		for _, a := range files {
			if fileRef(a) != previous.remote || !previous.remote.writable {
				continue
			}
			r := api.cpaRow(ctx, a)
			if r.Problem != "" {
				return Row{}, errors.New(r.Problem)
			}
			if r.Name == previous.Name && r.identity == previous.identity && r.ID == previous.ID {
				return r, nil
			}
			break
		}
	} else {
		list, err := api.accounts(ctx)
		if err != nil {
			return Row{}, err
		}
		for _, a := range list {
			id := strconv.FormatInt(previous.ID, 10)
			if a.str("id") != id {
				continue
			}
			q, err := api.get(ctx, "openai/accounts/"+id+"/quota")
			if err != nil {
				return Row{}, err
			}
			r := readRow(a, q, "", time.Now().Unix())
			if r.Problem != "" {
				return Row{}, errors.New("未能读取实时额度")
			}
			if r.Name == previous.Name && r.identity != "" && previous.identity == r.identity {
				return r, nil
			}
			break
		}
	}
	return Row{}, errors.New("账号标识、名称或工作区发生变化，请刷新并重新选择")
}

type cardOutcome struct {
	status, note string
	expiry       int64
}

func pendingOutcome() cardOutcome {
	return cardOutcome{status: "pending", note: "没有收到明确的用卡结果，可能已扣卡。请到站点核对，切勿重复提交。"}
}
func (api *API) cardHTTPError(code int, cpa bool) cardOutcome {
	msg := ""
	switch code {
	case 401, 403:
		if cpa {
			msg = "CPA 或上游拒绝用卡，请核对管理权限及账号授权"
		} else {
			msg = "用卡被拒绝，请检查 openai.quota.reset 权限与账号范围"
		}
	case 404, 405:
		msg = "用卡接口或账号不可用，请核对站点版本"
	case 429:
		api.limited.Store(true)
		msg = "站点正在限流，已停止请求"
	default:
		return pendingOutcome()
	}
	return cardOutcome{status: "failed", note: msg}
}

// A dedicated one-shot write path. No redirects, API version probing,
// fallback to another card, automatic retries or caller-supplied endpoints.
func (api *API) spendCard(ctx context.Context, r Row, choice int, cpa bool) cardOutcome {
	endpoint := api.root + "/api/v1/admin/openai/accounts/" + strconv.FormatInt(r.ID, 10) + "/reset-quota"
	var body []byte
	if cpa {
		if choice < 0 || choice >= len(r.creditIDs) || !r.remote.writable || api.routes.call == "" {
			return cardOutcome{status: "failed", note: "选中的卡片或账号已变化"}
		}
		headers, err := codexHeaders(r.remote)
		if err != nil {
			return cardOutcome{status: "failed", note: "无法确认工作区"}
		}
		headers["OpenAI-Beta"] = "codex-1"
		headers["Originator"] = "Codex Desktop"
		var nonce [16]byte
		rand.Read(nonce[:])
		nonce[6] = nonce[6]&15 | 64
		nonce[8] = nonce[8]&63 | 128
		id := fmt.Sprintf("%x-%x-%x-%x-%x", nonce[:4], nonce[4:6], nonce[6:8], nonce[8:10], nonce[10:])
		data, _ := json.Marshal(Fields{"credit_id": r.creditIDs[choice].id, "redeem_request_id": id})
		endpoint = api.root + api.routes.call
		body, _ = json.Marshal(Fields{"auth_index": r.remote.index, "method": "POST",
			"url":    "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume",
			"header": headers, "data": string(data)})
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil || ctx.Err() != nil || api.limited.Load() {
		return cardOutcome{status: "failed", note: "已取消或限流，未提交用卡请求"}
	}
	req.GetBody = nil
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "QuotaPort/1.1.0")
	if cpa {
		req.Header.Set("Authorization", "Bearer "+api.key)
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("X-API-Key", api.key)
	}
	client := *api.http
	client.Timeout = 100 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return pendingOutcome()
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return api.cardHTTPError(resp.StatusCode, cpa)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	dec.UseNumber()
	var raw Fields
	if dec.Decode(&raw) != nil {
		return pendingOutcome()
	}
	if cpa {
		code, _ := strconv.Atoi(first(raw.str("status_code"), raw.str("statusCode")))
		if code/100 != 2 {
			return api.cardHTTPError(code, true)
		}
		obj := raw.obj("body")
		if obj == nil && json.Unmarshal([]byte(raw.str("body")), &obj) != nil {
			return pendingOutcome()
		}
		raw = obj
		if actual := raw.obj("credit").str("id"); actual != "" && actual != r.creditIDs[choice].id {
			return pendingOutcome()
		}
	} else if raw.obj("data") != nil {
		if code := raw.str("code"); code != "" && code != "0" && code != "200" {
			return pendingOutcome()
		}
		raw = raw.obj("data")
	}
	switch raw.str("code") {
	case "already_redeemed":
		return cardOutcome{status: "seen", note: "上游返回此卡已兑换，未按本次新消费计数"}
	case "reset":
		note := "已使用 1 张重置卡"
		if n, ok := raw.num("windows_reset"); ok && n >= 0 {
			note += fmt.Sprintf("，上游报告重置 %d 个窗口", int(n))
		}
		switch raw.str("warning_code") {
		case "reset_credit_cache_refresh_failed":
			note += "。站点卡片缓存未更新"
		case "account_state_refresh_failed":
			note += "。站点账号状态未刷新"
		case "account_state_recovery_failed":
			note += "。站点未能恢复调度，请手动检查"
		}
		return cardOutcome{status: "done", note: note, expiry: stamp(raw.obj("credit").str("expires_at"))}
	default:
		return pendingOutcome()
	}
}

// Clear only the selected credential's routing cooldown after redemption.
// Do not enable disabled credentials or substitute a quota-reset route.
func (api *API) recoverCPA(ctx context.Context, before Row) bool {
	files, e := api.cpaFiles(ctx)
	if e != nil {
		return false
	}
	for _, a := range files {
		if fileRef(a) != before.remote || a.flag("disabled") || a.str("email") != "" && a.str("email") != before.Name {
			continue
		}
		route := "/v8/management/routing/cooldown/reset"
		if api.routes.version == "v0" {
			route = "/v0/management/reset-quota"
		}
		res, err := api.cpaRequest(ctx, http.MethodPost, route, Fields{"auth_index": before.remote.index})
		return err == nil && res.str("status") == "ok" && res.str("auth_index") == before.remote.index
	}
	return false
}
