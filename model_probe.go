package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Only explicit login actions carry transient credentials. Account tests accept
// opaque row selectors, never a management key or provider ID.
type probeInput struct {
	Question                            *quickQuestion
	quickRule                           quickQuestion
	batchID, quickEffort                string
	clocks                              probeClocks
	budgeted                            bool
	relay                               *auditRelay
	trace                               *wireTrace
	pulse                               probePulse
	publish                             func(probePulse)
	sessionUntil                        time.Time
	Native                              nativeOptions
	library                             *bankCatalog
	styles                              []styleReference
	importPath                          string
	ReportRef                           string
	Window                              windowOptions
	Browse                              browseRequest
	Dedicated                           bool
	SubTargets                          []subTarget
	binding                             *subBinding
	Codex                               bool
	direct                              *codexProbe
	usage                               *usageProbe
	Routes                              []probeRoute
	check                               func() error
	Site                                string
	Accounts                            []string
	SelfTest, Verify, PlainHTTP, NoAuth bool

	Endpoint, Model, Secret, Vocabulary, Protocol, Format, Strategy string
	Confirm, Enroll, Builtin                                        bool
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

func (p probeInput) valid() bool {
	if p.SubTargets != nil || p.Dedicated != (p.binding != nil) || p.Dedicated && (p.Codex || p.NoAuth || p.Site == "") {
		return false
	}
	if p.Codex {
		return p.direct != nil && p.check != nil && p.Confirm && !p.SelfTest && !p.Verify && p.Protocol == responsesProtocol && p.Model != "" && safeSlug(p.Model) == p.Model && p.Endpoint == "" && p.Secret == "" && !p.NoAuth && len(p.Accounts)+len(p.Routes) == 0
	}
	endpoint := p.endpoint()
	if !p.Confirm || p.SelfTest || p.Verify || len(p.Accounts)+len(p.Routes) > 0 || endpoint == "" || !p.PlainHTTP && strings.HasPrefix(endpoint, "http://") {
		return false
	}
	if p.Model == "" || safeSlug(p.Model) != p.Model || p.NoAuth != (p.Secret == "") || len(p.Secret) > 4096 {
		return false
	}
	for _, c := range p.Secret {
		if c < 33 || c > 126 {
			return false
		}
	}
	return p.Secret == "" || !strings.Contains(p.Model, p.Secret)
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

func validTool(m probeMessage) bool {
	if len(m.Calls) != 1 || strings.TrimSpace(m.Content) != "" {
		return false
	}
	c := m.Calls[0]
	var args map[string]string
	return c.ID != "" && c.Type == "function" && c.Function.Name == "record_color" && uniqueJSON([]byte(c.Function.Arguments)) && json.Unmarshal([]byte(c.Function.Arguments), &args) == nil && len(args) == 1 && args["color"] == "teal"
}
func (p probeInput) requestFormat(kind string) string {
	// Fixed protocol/specialty requirements precede explicit format, then strategy.
	if p.Codex || kind == "stream" || p.Format == "sse" {
		return "SSE"
	}
	if p.Format == "json" {
		return "JSON"
	}
	if kind == "art" || p.Builtin && (p.Strategy == "chanshui" || p.Strategy != "strict" && p.Protocol == responsesProtocol && kind == "bank") {
		return "SSE"
	}
	return "JSON"
}
func probeCall(ctx context.Context, client *http.Client, p probeInput, kind, prompt string, r *modelReport) (probeMessage, *probeUsage, error) {
	responses := p.Protocol == responsesProtocol
	maxOutput := outputLimit(kind, p.Builtin)
	data := Fields{"model": p.Model, "store": false}
	if responses {
		data["input"] = prompt
		if p.Builtin && p.Strategy == "chanshui" {
			data["input"] = []Fields{{"role": "user", "content": prompt}}
		}
		data["max_output_tokens"] = maxOutput
	} else {
		data["messages"] = []Fields{{"role": "user", "content": prompt}}
		if p.Builtin && p.Strategy == "chanshui" {
			data["max_tokens"] = maxOutput
		} else {
			data["max_completion_tokens"] = maxOutput
		}
	}
	if kind == quickEngine {
		if responses {
			data["input"] = []Fields{{"role": "user", "content": []Fields{{"type": "input_text", "text": prompt}}}}
			data["reasoning"] = Fields{"effort": p.quickEffort}
		} else {
			data["reasoning_effort"] = p.quickEffort
		}
		data["stream"] = responses && p.Format != "json"
	}
	if s := r.step(); s != nil && p.Builtin {
		s.InputShape = "messages[user]"
		s.CapField = "max_completion_tokens"
		if responses {
			s.InputShape = "input:string"
			s.CapField = "max_output_tokens"
			if p.Strategy == "chanshui" {
				s.InputShape = "input[user]"
			}
			if p.Codex {
				s.InputShape = "input[user/input_text]"
			}
		} else if p.Strategy == "chanshui" {
			s.CapField = "max_tokens"
		}
	}
	if p.requestFormat(kind) == "SSE" {
		data["stream"] = true
		if !responses {
			data["stream_options"] = Fields{"include_usage": true}
		}
	} else if p.Builtin {
		data["stream"] = false
	}
	if kind == "tool" {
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
	var req *http.Request
	var err error
	if p.Codex {
		req, err = p.direct.prepare(ctx, client, p, data, prompt)
		if err != nil {
			return msg, nil, err
		}
	} else {
		raw, _ := json.Marshal(data)
		req, err = http.NewRequestWithContext(ctx, "POST", p.endpoint(), bytes.NewReader(raw))
		if err != nil || req.URL.Host == "" {
			return msg, nil, errors.New("端点格式错误")
		}
		if p.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+p.Secret)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	if ctx.Err() != nil {
		return msg, nil, ctx.Err()
	}
	r.Requests++
	if !p.Codex {
		req.Header.Set("Accept", acceptFormat(data.flag("stream")))
	}
	var res *http.Response
	if p.trace != nil {
		res, err = timedSend(ctx, client, req, p.trace, p.relay != nil)
	} else {
		res, err = sendProbe(client, req)
	}
	if err != nil {
		return msg, nil, err
	}
	defer res.Body.Close()
	if step := r.step(); step != nil {
		step.HTTP = res.StatusCode
		step.State = "响应读取失败"
		if res.StatusCode != 200 {
			step.State = "请求被拒绝"
		}
	}
	if res.StatusCode != 200 {
		if p.Codex {
			return msg, nil, fmt.Errorf("CPA 管理层 HTTP %d · 请检查管理授权、索引、版本或服务端超时，未改用其他路由", res.StatusCode)
		}
		return msg, nil, inferenceFault(res.StatusCode, p.NoAuth)
	}
	limit := int64(256 << 10)
	if responses || kind == "art" || p.Builtin {
		limit = 6 << 20
	} // Escaped SSE carries a JSON envelope per token.
	var body []byte
	var msgWire responseEnvelope
	var usage *probeUsage
	var verdict error
	mime := res.Header.Get("Content-Type")
	labelled := isSSE(nil, mime)
	step := r.step()
	if step != nil {
		if labelled {
			step.Format = "SSE"
		} else if !p.Codex && strings.EqualFold(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]), "application/json") {
			step.Format = "JSON"
		}
	}
	meta := &responseStreamMeta{onTerminal: func(offset int) {
		if p.Codex {
			offset = 0
		}
		p.trace.parsedTerminal("SSE 解码", offset)
	}}
	defer func() {
		meta.apply(step)
		if q := r.Quick; kind == quickEngine && q != nil {
			q.Metadata += meta.Events["metadata"]
			q.RateLimits += meta.Events["rate_limits"]
			q.Quarantine = meta.Quarantine
		}
	}()
	// Only the managed Codex endpoint wraps its stream in JSON. The actual
	// response to this one POST may differ from the requested format.
	live := responses && !p.Codex && labelled && kind != "art"
	if live {
		bounded := &io.LimitedReader{R: res.Body, N: limit + 1}
		msgWire, verdict = parseResponseReaderMeta(bounded, kind != "stream", meta)
		if bounded.N == 0 {
			meta.Subcode = "BODY_LIMIT"
			meta.EOF = false
			verdict = errors.New("流式响应超过 6 MiB，已中止")
		}
	} else {
		body, err = readLimitedProbeBody(res, limit)
		if err != nil {
			meta.Disconnect = strings.Contains(err.Error(), "断流")
			if strings.Contains(err.Error(), "KiB") {
				meta.Subcode = "BODY_LIMIT"
			}
			meta.Phase = "body"
			return msg, nil, err
		}
		meta.EOF = true
	}
	if kind == "art" && p.Secret != "" && bytes.Contains(body, []byte(p.Secret)) {
		return msg, nil, errors.New("绘图响应含敏感信息，未保存")
	}
	if p.trace != nil {
		p.trace.stage("核验终帧、样本与计量", time.Time{})
	}
	if p.Codex {
		body, err = codexBody(body, p.direct.site.rows[p.direct.mark].remote)
		if err != nil {
			meta.Phase = "envelope"
			meta.Subcode = "CODEX_ENVELOPE"
			return msg, nil, err
		}
		labelled = true
		mime = "text/event-stream"
	}
	stream := labelled || isSSE(body, "")
	if step != nil {
		step.State = "协议/结构异常"
		step.Format = "JSON"
		if stream {
			step.Format = "SSE"
		}
	}
	if kind == "stream" {
		r.Stream = "未通过"
	}
	if kind == "tool" {
		r.Tool = "未通过"
	}
	if kind == "stream" && !labelled {
		meta.Subcode = "TIDE_MIME"
		meta.Phase = "mime"
		verdict = errTideMIME
	} else if responses && stream {
		if !live {
			msgWire, verdict = parseResponseReaderMeta(bytes.NewReader(body), kind != "stream" || p.Codex, meta)
		}
		if verdict == nil {
			msg, usage, verdict = validateResponse(msgWire, kind, r)
		} else {
			usage = responseUsage(msgWire)
		}
	} else if responses {
		msg, usage, verdict = decodeResponseMeta(body, kind, mime, r, meta)
	} else if stream {
		msg, usage, verdict = chatStream(body, kind, meta)
		if verdict == nil {
			if kind == "stream" {
				r.Stream = "通过"
			}
			if kind == "tool" {
				r.Tool = "通过"
			}
		}
	} else {
		var reply probeReply
		if !uniqueJSON(body) || json.Unmarshal(body, &reply) != nil || reply.Error != nil || len(reply.Choices) != 1 {
			meta.Subcode = "CHAT_JSON"
			meta.Phase = "decode"
			verdict = errors.New("响应结构不完整")
		} else {
			usage = reply.Usage
			choice := reply.Choices[0]
			meta.Phase = "answer"
			switch choice.Finish {
			case "stop", "tool_calls", "length", "content_filter":
				meta.Terminal = choice.Finish
			default:
				meta.Terminal = "missing_or_unknown"
			}
			msg = choice.Message
			if kind == "tool" {
				if choice.Finish != "tool_calls" || !validTool(msg) {
					r.Tool = "未通过"
					verdict = errToolAnswer
				} else {
					r.Tool = "通过"
				}
			} else if choice.Finish == "length" || choice.Finish == "content_filter" {
				r.Incomplete = true
				if choice.Finish == "length" {
					verdict = errors.New("输出达到长度上限；请核对推理和输出预算")
				} else {
					verdict = errors.New("内容过滤，回答不完整")
				}
			} else if choice.Finish != "stop" || len(msg.Calls) > 0 || strings.TrimSpace(msg.Content) == "" {
				meta.Subcode = "CHAT_FINISH"
				meta.Phase = "terminal"
				verdict = errors.New("回答缺失或被截断")
			}
		}
	}
	if slices.Contains([]string{"completed", "incomplete", "cancelled", "failed", "stop", "tool_calls", "length", "content_filter"}, meta.Terminal) {
		p.trace.parsedTerminal("正文解码", 0)
	}
	if kind == "art" && p.Secret != "" && strings.Contains(msg.Content, p.Secret) {
		verdict = errors.New("绘图响应含敏感信息，未保存")
	}
	if s := r.step(); s != nil {
		if verdict == nil {
			s.State = "已完成"
		} else if verdict == errTideAnswer || verdict == errTideMIME {
			s.State = "流式专项未通过"
		} else if r.Incomplete {
			s.State = "未完成"
		}
		if usage != nil {
			s.Meter = "字段异常"
			if usage.within(maxOutput) {
				s.Input = usage.Input
				s.Output = usage.Output
				s.Meter = "已校验"
				if usage.OutputDetails.Reasoning != nil {
					s.Reasoning = usage.OutputDetails.Reasoning
				}
			}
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
		if verdict == nil {
			verdict = errors.New("用量字段不一致或超过请求上限；请核对网关计量")
		}
		r.Usage = "未通过"
	}
	if p.usage != nil {
		if e := p.usage.match(ctx, client, p, res.Header, r); e != nil {
			// Usage/attribution is a later observation. It must never replace
			// the first response failure or make an interrupted exchange look
			// like a usage-only failure; cost remains explicitly unknown.
			if step != nil {
				if strings.Contains(e.Error(), "尚未入库") || strings.Contains(e.Error(), "用量核对超时") {
					step.UsagePending = true
				} else {
					step.UsageUnmatched = true
				}
			}
			if verdict == nil {
				verdict = e
			} else {
				r.rememberIssue(verdict.Error())
			}
		}
	}
	if p.check != nil && verdict == nil {
		verdict = p.check()
	}
	if step != nil && verdict == errToolAnswer && (responses || meta.Terminal == "tool_calls") {
		step.localFailure = true
	}
	return msg, usage, verdict
}

func (r *modelReport) setNativeVersions(p probeInput) {
	r.Build = nativeBuild
	r.Strategy = first(p.Strategy, "auto")
	r.FormatMode = first(p.Format, "auto")
	if p.Native.counts()[0] > 0 {
		r.Classifier = nativeClassifier
	}
	if p.Codex {
		r.FormatMode = "sse"
		r.Strategy = "codex"
	}
}
func runProbe(ctx context.Context, p probeInput, progress func(int)) (modelReport, error) {
	var r modelReport
	if !p.valid() || !p.nativeValid(p.Builtin) || p.Native.Mode == "art" && (p.Enroll || p.Vocabulary != "") {
		return r, errors.New("请核对地址、前缀与协议、模型 ID、明文确认和本次推理 Key；无认证需单独勾选")
	}
	var c *bankCatalog
	if p.Builtin && p.Native.Mode != "art" {
		if p.Enroll || p.Vocabulary != "" {
			return r, errors.New("内置库检测与个人基线不可混用")
		}
		var err error
		c, err = p.activeCatalog()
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
	client := probeClient()
	if p.Builtin {
		r.setNativeVersions(p)
		client = inferenceClient(ctx, p.relay != nil)
	}
	defer client.CloseIdleConnections()
	if p.Dedicated {
		if p.usage == nil || p.usage.target == "" || p.check == nil {
			return r, errSubSetup
		}
		if err := p.usage.preflight(ctx, client, p); err != nil {
			return r, err
		}
	}
	call := func(kind, prompt string) (string, *probeUsage) {
		if r.Fault != "" || ctx.Err() != nil {
			return "", nil
		}
		if p.check != nil {
			if e := p.check(); e != nil {
				r.Fault = e.Error()
				r.rememberIssue(r.Fault)
				return "", nil
			}
		}
		progress(r.Requests + 1)
		started := time.Now()
		r.Steps = append(r.Steps, probeStep{Kind: kind, Requested: p.requestFormat(kind), Limit: outputLimit(kind, p.Builtin), Meter: "未知", State: "请求失败"})
		callCtx := ctx
		if p.Builtin {
			deadline := started.Add(limits(ctx).insideTotal)
			if p.relay != nil {
				deadline = started.Add(limits(ctx).outsideTotal)
			}
			if end, ok := ctx.Deadline(); ok && context.Cause(ctx) == nil && p.budgeted {
				cap := end.Add(-reserve(p.Native.budget() - r.Requests))
				if time.Until(cap) < 20*time.Second {
					r.Fault = errBudget.Error()
					r.rememberIssue(r.Fault)
					r.step().Problem = r.Fault
					r.step().State = "预算不足，未发送"
					r.step().Subcode = "BUDGET"
					r.step().Phase = "admission"
					t := &wireTrace{start: started}
					t.initLimits(ctx, p, p.Native.budget()-r.Requests)
					r.step().Timing = &t.timing
					return "", nil
				}
				// Enforce the reserved deadline even when the dispatch or
				// managed credential preflight consumes part of the budget.
				var done context.CancelFunc
				callCtx, done = context.WithDeadlineCause(ctx, cap, errBudget)
				defer done()
				deadline = minTime(cap, deadline)
			}
			p.pulse.Requested = p.requestFormat(kind)
			p.pulse.Kind = kind
			if r.Plan != nil {
				for _, part := range r.Plan.Parts {
					if part.Kind == kind {
						p.pulse.PartTotal = part.Planned
						break
					}
				}
				p.pulse.PartStep = 1
				for i := len(r.Steps) - 2; i >= 0 && r.Steps[i].Kind == kind; i-- {
					p.pulse.PartStep++
				}
			}
			p.pulse.Step = r.Requests + 1
			p.pulse.Total = p.Native.budget()
			p.pulse.Started = started.UnixMilli()
			p.trace = &wireTrace{pulse: p.pulse, start: started, cap: deadline, publish: p.publish}
			p.trace.initLimits(ctx, p, p.Native.budget()-r.Requests)
			if p.relay != nil {
				p.relay.current.Store(p.trace)
				p.trace.stage("本机到中继 · 建立连接", deadline)
			}
		}
		m, u, e := probeCall(callCtx, client, p, kind, prompt, &r)
		s := r.step()
		if (e == nil || e.Error() == "已取消" || e == context.Canceled) && (context.Cause(callCtx) == errUserStop || context.Cause(callCtx) == context.Canceled && p.relay == nil) {
			e = stopped(callCtx)
		}
		if p.trace != nil {
			e = p.trace.end(s, e)
		} else {
			s.diagnose(e)
		}
		s.Millis = time.Since(started).Milliseconds()
		if e != nil {
			s.Problem = e.Error()
			r.rememberIssue(s.Problem)
		}
		if e != nil {
			r.Fault = e.Error()
			return "", nil
		}
		return strings.TrimSpace(m.Content), u
	}
	if p.Builtin {
		r.nativeChecks(ctx, c, p, call)
	} else {
		r.personalChecks(call)
	}
	if r.Requests > 0 && r.Requests == r.Metered {
		r.Usage = "已校验"
	}
	if ctx.Err() != nil {
		if r.Fault == "" || r.Fault == "已取消" || r.Fault == context.Canceled.Error() || !p.Builtin && context.Cause(ctx) == context.DeadlineExceeded && strings.Contains(r.Fault, "超时") {
			r.Fault = stopped(ctx).Error()
		}
		r.rememberIssue(r.Fault)
		if r.Bank != nil {
			if !r.independentFingerprint() {
				r.Bank.reject("检测中断，未评分")
			}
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
	r.abilityAndChannel(call)
	r.cacheChecks(call)
}
func (r *modelReport) abilityAndChannel(call func(string, string) (string, *probeUsage)) {
	r.reasoningChecks(call)
	call("tool", toolPrompt)
	call("stream", streamPrompt)
}

const toolPrompt = "Call record_color exactly once with color teal. No other output."
const streamPrompt = "Reply with exactly TIDE."

func (r *modelReport) reasoningChecks(call func(string, string) (string, *probeUsage)) {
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
		if answer != "" {
			if r.Results[i] != unknown {
				r.sample(r.Results[i], true)
			} else {
				r.sample("答案格式不可判定；请检查模型是否按题目直接作答", false)
			}
		}
		if r.Plan != nil && (r.Fault != "" || r.Results[i] == unknown) {
			break
		}
	}
}
func (r *modelReport) cacheChecks(call func(string, string) (string, *probeUsage)) {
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
