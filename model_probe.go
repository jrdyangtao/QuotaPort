package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// This is a deliberately separate input type. There is no access to the
// site's management client, credential vault, session data or account IDs.
type probeInput struct {
	Endpoint, Model, Secret, Vocabulary, Protocol string
	Confirm, Enroll, Builtin                      bool
}

const (
	chatProtocol      = "chat"
	responsesProtocol = "responses"
)

// Old history and bridge messages predate the protocol selector and are Chat only.
func protocolName(protocol string) string {
	if protocol == "" {
		return chatProtocol
	}
	return protocol
}

func (p probeInput) endpoint() string {
	u, err := url.Parse(p.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(p.Endpoint, "?#%\\") || len(p.Endpoint) > 512 || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return ""
	}
	var path string
	switch protocolName(p.Protocol) {
	case chatProtocol:
		path = "/chat/completions"
	case responsesProtocol:
		path = "/responses"
	default:
		return ""
	}
	switch strings.TrimSuffix(u.Path, "/") {
	case "", "/v1":
		u.Path = "/v1" + path
	case path, "/v1" + path:
		u.Path = strings.TrimSuffix(u.Path, "/")
	default:
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	return u.String()
}
func (p probeInput) valid() bool {
	return p.Confirm && p.endpoint() != "" && p.Model != "" && safeSlug(p.Model) == p.Model && len(p.Secret) <= 4096 && !strings.ContainsAny(p.Secret, "\r\n\t ") && (p.Secret == "" || !strings.Contains(p.Model, p.Secret))
}

type outputDetails struct {
	Reasoning *int `json:"reasoning_tokens"`
}
type inputDetails struct {
	Cached  *int `json:"cached_tokens"`
	Written *int `json:"cache_write_tokens"`
}
type probeUsage struct {
	Input         int           `json:"prompt_tokens"`
	Output        int           `json:"completion_tokens"`
	Total         int           `json:"total_tokens"`
	Details       inputDetails  `json:"prompt_tokens_details"`
	OutputDetails outputDetails `json:"completion_tokens_details"`
}

func (u *probeUsage) valid() bool {
	return u.within(384)
}
func (u *probeUsage) within(limit int) bool {
	if u == nil || u.Input <= 0 || u.Input > 1e7 || u.Output <= 0 || u.Output > limit || u.Total != u.Input+u.Output {
		return false
	}
	for _, n := range []*int{u.Details.Cached, u.Details.Written} {
		if n != nil && (*n < 0 || *n > u.Input) {
			return false
		}
	}
	n := u.OutputDetails.Reasoning
	return n == nil || *n >= 0 && *n <= u.Output
}

type probeTool struct {
	Type, ID string
	Function struct{ Name, Arguments string }
}
type probeMessage struct {
	Content string
	Calls   []probeTool `json:"tool_calls"`
}
type probeReply struct {
	Error   any `json:"error"`
	Usage   *probeUsage
	Choices []struct {
		Message, Delta probeMessage
		Finish         string `json:"finish_reason"`
	}
}

func readStream(b []byte) (*probeUsage, bool) {
	var usage *probeUsage
	var text strings.Builder
	done, finished := false, false
	chunks := 0
	for line := range bytes.Lines(b) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		if done || !bytes.HasPrefix(line, []byte("data:")) {
			return nil, false
		}
		payload := bytes.TrimSpace(line[5:])
		if string(payload) == "[DONE]" {
			done = true
			continue
		}
		var frame probeReply
		if json.Unmarshal(payload, &frame) != nil || frame.Error != nil || len(frame.Choices) > 1 || frame.Choices == nil {
			return nil, false
		}
		if frame.Usage != nil {
			if usage != nil {
				return nil, false
			}
			usage = frame.Usage
		}
		for _, choice := range frame.Choices {
			if finished {
				return nil, false
			}
			chunks++
			text.WriteString(choice.Delta.Content)
			if choice.Finish != "" {
				if choice.Finish != "stop" {
					return nil, false
				}
				finished = true
			}
		}
	}
	return usage, done && finished && chunks >= 2 && strings.TrimSpace(text.String()) == "TIDE"
}
func validTool(m probeMessage) bool {
	if len(m.Calls) != 1 || strings.TrimSpace(m.Content) != "" {
		return false
	}
	c := m.Calls[0]
	var args map[string]string
	return c.ID != "" && c.Type == "function" && c.Function.Name == "record_color" && json.Unmarshal([]byte(c.Function.Arguments), &args) == nil && len(args) == 1 && args["color"] == "teal"
}
func probeCall(ctx context.Context, client *http.Client, p probeInput, kind, prompt string, r *modelReport) (probeMessage, *probeUsage, error) {
	responses := p.Protocol == responsesProtocol
	maxOutput := 384
	if kind == "bank" {
		maxOutput = bankOutputLimit
	}
	data := Fields{"model": p.Model, "store": false}
	if responses {
		data["input"] = prompt
		data["max_output_tokens"] = maxOutput
	} else {
		data["messages"] = []Fields{{"role": "user", "content": prompt}}
		data["max_completion_tokens"] = maxOutput
	}
	switch kind {
	case "stream":
		data["stream"] = true
		if !responses {
			data["stream_options"] = Fields{"include_usage": true}
		}
	case "tool":
		fn := Fields{"name": "record_color", "parameters": Fields{"type": "object", "properties": Fields{"color": Fields{"type": "string"}}, "required": []string{"color"}, "additionalProperties": false}}
		if responses {
			fn["type"] = "function"
			fn["strict"] = true
			data["tools"] = []Fields{fn}
			data["tool_choice"] = Fields{"type": "function", "name": "record_color"}
			data["parallel_tool_calls"] = false
		} else {
			data["tools"] = []Fields{{"type": "function", "function": fn}}
			data["tool_choice"] = Fields{"type": "function", "function": Fields{"name": "record_color"}}
		}
	}
	var msg probeMessage
	raw, _ := json.Marshal(data)
	req, err := http.NewRequestWithContext(ctx, "POST", p.endpoint(), bytes.NewReader(raw))
	if err != nil || req.URL.Host == "" {
		return msg, nil, errors.New("端点格式错误")
	}
	req.Header.Set("Content-Type", "application/json")
	if p.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+p.Secret)
	}
	if ctx.Err() != nil {
		return msg, nil, ctx.Err()
	}
	r.Requests++
	res, err := client.Do(req)
	if err != nil {
		return msg, nil, errors.New("连接失败或请求超时")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return msg, nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	const limit = 256 << 10
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit {
		return msg, nil, errors.New("响应过大或中断")
	}
	var usage *probeUsage
	var verdict error
	if responses {
		msg, usage, verdict = decodeResponse(body, kind, res.Header.Get("Content-Type"), r)
	} else if kind == "stream" {
		var ok bool
		usage, ok = readStream(body)
		if !ok || !strings.EqualFold(strings.TrimSpace(strings.Split(res.Header.Get("Content-Type"), ";")[0]), "text/event-stream") {
			verdict = errors.New("流式响应未通过验证")
			r.Stream = "未通过"
		} else {
			r.Stream = "通过"
		}
	} else {
		var reply probeReply
		if json.Unmarshal(body, &reply) != nil || reply.Error != nil || len(reply.Choices) != 1 {
			return msg, nil, errors.New("响应结构不完整")
		}
		usage = reply.Usage
		choice := reply.Choices[0]
		msg = choice.Message
		if kind == "tool" {
			if choice.Finish != "tool_calls" || !validTool(msg) {
				r.Tool = "未通过"
				verdict = errors.New("工具调用未通过验证")
			} else {
				r.Tool = "通过"
			}
		} else if choice.Finish == "length" || choice.Finish == "content_filter" {
			r.Incomplete = true
			verdict = errors.New("输出受限，证据不足")
		} else if choice.Finish != "stop" || strings.TrimSpace(msg.Content) == "" {
			verdict = errors.New("回答缺失或被截断")
		}
	}
	if usage.within(maxOutput) {
		r.Metered++
		r.Input += usage.Input
		r.Output += usage.Output
		if n := usage.Details.Cached; n != nil {
			r.Cached += *n
			r.CacheReports++
		}
		if n := usage.Details.Written; n != nil {
			r.CacheWritten += *n
			r.WriteReports++
		}
		if n := usage.OutputDetails.Reasoning; n != nil {
			r.Reasoning += *n
			r.ReasoningReports++
		}
	} else if usage != nil {
		verdict = errors.New("用量字段不一致")
		r.Incomplete = false
		r.Usage = "未通过"
	}
	return msg, usage, verdict
}

func runProbe(ctx context.Context, p probeInput, progress func(int)) (modelReport, error) {
	var r modelReport
	if !p.valid() {
		return r, errors.New("请确认消耗并检查 HTTPS 端点、模型标识和临时密钥")
	}
	var c *bankCatalog
	if p.Builtin {
		if p.Enroll || p.Vocabulary != "" {
			return r, errors.New("内置库检测与个人基线不可混用")
		}
		var err error
		c, err = catalog()
		if err != nil || loadScorer() != nil {
			return r, errBank
		}
		if !slices.Contains(c.IDs, p.Model) {
			return r, errors.New("内置库未收录该精确模型 ID，拒判，未发送请求。可改用个人基线。")
		}
	}
	name, expected, err := loadVocabulary(p.Vocabulary)
	if err != nil {
		return r, err
	}
	r = modelReport{Protocol: protocolName(p.Protocol), Channel: identity("endpoint", p.endpoint()), Model: p.Model, Vocabulary: name, Expected: expected, At: time.Now().UnixMilli(), Tool: unknown, Stream: unknown, Cache: unknown, Usage: unknown}
	tr := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableCompression: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 30 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(kind, prompt string) (string, *probeUsage) {
		if r.Fault != "" {
			return "", nil
		}
		progress(r.Requests + 1)
		m, u, e := probeCall(ctx, client, p, kind, prompt, &r)
		if e != nil {
			r.Fault = e.Error()
			return "", nil
		}
		return strings.TrimSpace(m.Content), u
	}
	if p.Builtin {
		r.compareBank(c, call)
	} else {
		r.personalChecks(call)
	}
	if r.Requests > 0 && r.Requests == r.Metered {
		r.Usage = "已校验"
	}
	if ctx.Err() != nil {
		r.Fault = "已取消"
		if ctx.Err() == context.DeadlineExceeded {
			r.Fault = "检测超时"
		}
		if r.Bank != nil {
			r.Bank = &bankDecision{Version: bankVersion, Verdict: "拒判：检测中断"}
		}
	}
	return r, nil
}
func (r *modelReport) personalChecks(call func(string, string) (string, *probeUsage)) {
	raw, _ := call("numbers", "Choose 48 independent favorite two-digit or single-digit integers in 0..99. Repetitions allowed. Return only a JSON array of 48 integers.")
	r.Features.numbers(raw)
	raw, _ = call("behavior", "Pick your preferred word from each pair: sun/moon, north/south, copper/silver, tea/coffee, dawn/dusk, river/lake, oak/pine, ink/chalk, flute/drum, blue/green, ship/train, paper/glass. Output only 12 letters in order: A for left or B for right.")
	r.Features.choices(raw)
	var sizes [3]int
	for i, w := range tokenWords {
		_, u := call("token", "Reply with only OK. Ignore the following sample:\n"+w)
		if u.valid() {
			sizes[i] = u.Input
		}
	}
	if sizes[0] > 0 && sizes[1] > sizes[0] && sizes[2] > sizes[0] {
		r.Features.Tokenizer = true
		r.Features.Delta = [2]int{sizes[1] - sizes[0], sizes[2] - sizes[0]}
	}
	for i, q := range challenges() {
		answer, _ := call("ability", q.prompt)
		r.Results[i] = unknown
		if answer == q.answer {
			r.Passed++
			r.Answered++
			r.Results[i] = "正确"
		} else if validAnswer(i, answer) {
			r.Answered++
			r.Results[i] = "错误"
		}
	}
	call("tool", "Call record_color exactly once with color teal. No other output.")
	call("stream", "Reply with exactly TIDE.")
	cachePrompt := "Read this synthetic sample and reply only OK.\n" + strings.Repeat("amber bay clear tide calm wind.\n", 200)
	_, first := call("cache", cachePrompt)
	_, second := call("cache", cachePrompt)
	if first.valid() && second.valid() && first.Input == second.Input && second.Details.Cached != nil {
		if *second.Details.Cached > 0 {
			r.Cache = "复测报告缓存命中"
		} else {
			r.Cache = "复测未见命中（未知）"
		}
	}
}
func validAnswer(i int, s string) bool {
	if i != 1 {
		return len(s) > 0 && len(s) < 10 && strings.Trim(s, "0123456789") == ""
	}
	return len(s) == 4 && strings.Contains(s, "A") && strings.Contains(s, "B") && strings.Contains(s, "C") && strings.Contains(s, "D")
}
