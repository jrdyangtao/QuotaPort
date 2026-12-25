package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Only the native plan can build this target. The management host resolves
// Authorization, not QuotaPort. No endpoint, header or proxy from the view.
const codexResponsesURL = "https://chatgpt.com/backend-api/codex/responses"

var codexID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type codexProbe struct {
	site  probeSite
	mark  string
	route cpaRoutes
}

func (s probeSite) codexTarget(mark string) (*codexProbe, error) {
	row, ok := s.rows[mark]
	ref := row.remote
	if !ok || s.site.Platform != cpaPlatform || s.key == "" || probeMark(s.site, row) != mark || !codexID.MatchString(ref.index) || !codexID.MatchString(ref.workspace) || ref.name == "" || ref.id() != row.ID {
		return nil, errAccountChanged
	}
	for _, rt := range routes {
		if rt.version == s.version {
			return &codexProbe{s, mark, rt}, nil
		}
	}
	return nil, errors.New("CPA 接口版本未知，请先刷新站点")
}
func (c *codexProbe) prepare(ctx context.Context, client *http.Client, p probeInput, data Fields, prompt string) (*http.Request, error) {
	// Reread the fixed version's list before *each* billable POST. A stale
	// selection must not switch versions, index, file, workspace, or pool.
	api := &API{root: c.site.site.Root, key: c.site.key, http: client, routes: c.route, strictList: true}
	row := c.site.rows[c.mark]
	fresh, fields, err := api.inspectAccount(ctx, row, true)
	if err != nil {
		return nil, err
	}
	ref := row.remote
	if probeMark(c.site.site, fresh) != c.mark || fields["auth_index"] != ref.index || fields["disabled"] != false ||
		fields.str("account_type") != "" && !strings.EqualFold(fields.str("account_type"), "oauth") ||
		fields.str("chatgpt_account_id") != "" && fields["chatgpt_account_id"] != ref.workspace {
		return nil, errAccountChanged
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	headers, err := codexHeaders(ref)
	if err != nil {
		return nil, err
	}
	headers["Accept"] = "text/event-stream"
	headers["Originator"] = "codex-tui"
	data["instructions"] = "Follow the user's requested output format exactly."
	data["input"] = []Fields{{"type": "message", "role": "user", "content": []Fields{{"type": "input_text", "text": prompt}}}}
	data["stream"] = true
	data["parallel_tool_calls"] = false
	raw, err := json.Marshal(data)
	// CPA also substitutes the sentinel in data. It must only occur in the
	// fixed Authorization header, never in user input or model-visible text.
	if err != nil || bytes.Contains(raw, []byte("$TOKEN$")) {
		return nil, errAccountChanged
	}
	body, _ := json.Marshal(Fields{"method": "POST", "url": codexResponsesURL, "auth_index": ref.index, "header": headers, "data": string(raw)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.root+c.route.call, bytes.NewReader(body))
	if err != nil {
		return nil, errAccountChanged
	}
	req.Header.Set("Authorization", "Bearer "+api.key)
	req.Header.Set("Accept", "application/json")
	return req, nil
}
func codexBody(raw []byte, ref cpaRef) ([]byte, error) {
	var out struct {
		Status int `json:"status_code"`
		Header http.Header
		Body   string
		Index  *string `json:"auth_index"`
		Error  any
	}
	invalid := errors.New("CPA 管理响应缺失、冲突或不完整，未重试")
	if !uniqueJSON(raw) || json.Unmarshal(raw, &out) != nil || out.Error != nil || out.Status < 100 || out.Status > 599 {
		return nil, invalid
	}
	if out.Index != nil && *out.Index != ref.index {
		return nil, errAccountChanged
	}
	if out.Status != 200 {
		hint := "请核对模型、Codex 授权与上游状态"
		switch out.Status {
		case 401, 403:
			hint = "请检查该账号的上游授权和模型权限"
		case 429:
			hint = "请检查该账号限流与额度"
		case 408, 504:
			hint = "上游超时，已发送请求可能计费"
		}
		return nil, fmt.Errorf("CPA 上游 HTTP %d · %s，未重试", out.Status, hint)
	}
	var contentType string
	for k, v := range out.Header {
		switch strings.ToLower(k) {
		case "content-type":
			if len(v) != 1 || contentType != "" {
				return nil, invalid
			}
			contentType = v[0]
		case "chatgpt-account-id":
			if len(v) != 1 || v[0] != ref.workspace {
				return nil, errAccountChanged
			}
		}
	}
	typ, _, _ := strings.Cut(contentType, ";")
	if !strings.EqualFold(strings.TrimSpace(typ), "text/event-stream") || out.Body == "" {
		return nil, invalid
	}
	return []byte(out.Body), nil
}
