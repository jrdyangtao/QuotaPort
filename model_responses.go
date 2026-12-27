package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
)

// Keep the wire objects separate: a Chat envelope is never evidence of a
// successful Responses request (or vice versa). Nothing here is persisted.
type responseItem struct {
	ID, Type, Status, Role, Phase, Name, Arguments string
	CallID                                         string `json:"call_id"`
	Content                                        []struct{ Type, Text string }
}

type responseEnvelope struct {
	ID, Object, Status string
	Error              any
	Incomplete         any     `json:"incomplete_details"`
	Text               *string `json:"output_text"`
	Output             []responseItem
	Usage              *struct {
		Input         int           `json:"input_tokens"`
		Output        int           `json:"output_tokens"`
		Total         int           `json:"total_tokens"`
		Details       inputDetails  `json:"input_tokens_details"`
		OutputDetails outputDetails `json:"output_tokens_details"`
	}
}

func (a *responseEnvelope) message(kind string, r *modelReport) (probeMessage, *probeUsage, error) {
	var m probeMessage
	var usage *probeUsage
	if u := a.Usage; u != nil {
		usage = &probeUsage{Input: u.Input, Output: u.Output, Total: u.Total, Details: u.Details, OutputDetails: u.OutputDetails}
	}
	if a.Object != "" && a.Object != "response" {
		return m, nil, errors.New("响应对象类型错误")
	}
	switch a.Status {
	case "incomplete", "cancelled":
		r.Incomplete = true
		if a.Status == "cancelled" {
			return m, usage, errors.New("端点已取消响应")
		}
		if details, ok := a.Incomplete.(map[string]any); ok {
			switch details["reason"] {
			case "max_output_tokens":
				return m, usage, errors.New("输出达到 max_output_tokens（含推理）；请核对网关预算，未评分")
			case "content_filter":
				return m, usage, errors.New("内容过滤，回答不完整")
			}
		}
		return m, usage, errors.New("响应不完整，证据不足；核对终止原因与输出预算")
	case "completed":
		if a.Error != nil || a.Incomplete != nil {
			return m, usage, errors.New("响应状态冲突")
		}
	default:
		return m, usage, errors.New("响应失败或未完成")
	}
	var text strings.Builder
	for _, item := range a.Output {
		if item.Status != "" && item.Status != "completed" {
			return m, usage, errors.New("输出项未完成")
		}
		switch item.Type {
		case "reasoning":
			continue // never expose reasoning or treat it as answer text
		case "message":
			if item.Role != "" && item.Role != "assistant" || len(item.Content) == 0 || item.Phase != "" && item.Phase != "commentary" && item.Phase != "final_answer" {
				return m, usage, errors.New("回答结构错误")
			}
			for _, part := range item.Content {
				if part.Type == "refusal" {
					r.Incomplete = true
					return m, usage, errors.New("模型拒答，证据不足")
				}
				if part.Type != "output_text" {
					return m, usage, errors.New("非预期内容类型")
				}
				if item.Phase != "commentary" {
					text.WriteString(part.Text)
				}
			}
		case "function_call":
			c := probeTool{ID: item.CallID, Type: "function"}
			c.Function.Name = item.Name
			c.Function.Arguments = item.Arguments
			m.Calls = append(m.Calls, c)
		default:
			return m, usage, errors.New("非预期输出项")
		}
	}
	m.Content = text.String()
	if a.Text != nil {
		if len(a.Output) > 0 && m.Content != *a.Text {
			return m, usage, errors.New("不同回答快照冲突")
		}
		m.Content = *a.Text
	}
	if kind == "tool" {
		if !validTool(m) {
			return m, usage, errToolAnswer
		}
	} else if len(m.Calls) != 0 || strings.TrimSpace(m.Content) == "" {
		return m, usage, errors.New("回答缺失或含非预期工具调用")
	}
	return m, usage, nil
}

var errResponseStream = errors.New("流式响应未通过验证，请查看事件、索引与终帧诊断")

// Framing precedes JSON decoding. In particular, [DONE] and output_text.done
// cannot substitute for a terminal response event. Only the latter owns usage.
func responseStream(body []byte) (responseEnvelope, error) {
	return parseResponseStream(body, false)
}
func parseResponseStream(body []byte, buffered bool) (responseEnvelope, error) {
	return parseResponseReader(bytes.NewReader(body), buffered)
}

// Normalize CR/LF boundaries across arbitrary network reads without keeping a
// second copy of the wire stream. A clean EOF may delimit the last event; a
// transport error, a trailing event or [DONE] alone cannot certify success.
func sseLine(b []byte, eof bool) (int, []byte, error) {
	i := bytes.IndexAny(b, "\r\n")
	if i < 0 {
		if eof && len(b) > 0 {
			return len(b), b, nil
		}
		return 0, nil, nil
	}
	n := i + 1
	if b[i] == '\r' {
		if n == len(b) && !eof {
			return 0, nil, nil
		}
		if n < len(b) && b[n] == '\n' {
			n++
		}
	}
	return n, b[:i], nil
}

func parseResponseReader(src io.Reader, buffered bool) (responseEnvelope, error) {
	return parseResponseReaderMeta(src, buffered, &responseStreamMeta{})
}

type streamEvent struct {
	Type                   string
	ItemID                 string `json:"item_id"`
	ResponseID             string `json:"response_id"`
	Output                 *int   `json:"output_index"`
	Content                *int   `json:"content_index"`
	Summary                *int   `json:"summary_index"`
	Sequence               *int   `json:"sequence_number"`
	Delta, Text, Arguments *string
	Item                   *responseItem
	Part                   *struct {
		Type, Text   string
		Error, Usage any
	}
	Response          responseEnvelope
	Error             any
	Status            string
	Usage, Incomplete json.RawMessage
	OutputText        json.RawMessage `json:"output_text"`
	IncompleteDetails json.RawMessage `json:"incomplete_details"`
}
type textSpan struct {
	text                           strings.Builder
	added, delta, closed, partDone bool
}

func (s *textSpan) accept(t *string, delta bool) bool {
	if t == nil || s.partDone || s.closed {
		return false
	}
	if delta {
		s.text.WriteString(*t)
		s.delta = true
		return true
	}
	if s.delta && s.text.String() != *t {
		return false
	}
	if !s.delta {
		s.text.WriteString(*t)
	}
	s.closed = true
	return true
}

type outputSlot struct {
	info        responseItem
	added, done bool
	parts       map[int]*textSpan
	reasoning   map[int]*textSpan
	args        textSpan
}

// Reasoning is checked separately and is never answer text. Missing indexes
// have their own bucket; do not invent an association with a numbered part.
func (o *outputSlot) reasoningEvent(e streamEvent) bool {
	if o.reasoning == nil {
		o.reasoning = map[int]*textSpan{}
	}
	idx := -1
	pos := e.Content
	summary := strings.Contains(e.Type, "summary_")
	if summary {
		pos = e.Summary
	}
	if pos != nil {
		idx = *pos
	}
	if summary {
		idx += 1025
	}
	span := o.reasoning[idx]
	if span == nil {
		span = &textSpan{}
		o.reasoning[idx] = span
	}
	if e.Part != nil {
		if strings.HasSuffix(e.Type, ".added") {
			if span.added || span.delta || span.closed || e.Part.Text != "" {
				return false
			}
			span.added = true
			return true
		}
		if span.partDone || span.closed && span.text.String() != e.Part.Text || !span.closed && !span.accept(&e.Part.Text, false) {
			return false
		}
		span.partDone = true
		return true
	}
	if e.Delta != nil {
		return span.accept(e.Delta, true)
	}
	return span.accept(e.Text, false)
}
func (o *outputSlot) bind(it responseItem) bool {
	m := &o.info
	for _, p := range []struct {
		dst *string
		v   string
	}{{&m.ID, it.ID}, {&m.Type, it.Type}, {&m.Role, it.Role}, {&m.Phase, it.Phase}, {&m.Name, it.Name}, {&m.CallID, it.CallID}} {
		if p.v != "" {
			if *p.dst != "" && *p.dst != p.v {
				return false
			}
			*p.dst = p.v
		}
	}
	return (m.Role == "" || m.Role == "assistant") && (m.Phase == "" || m.Phase == "commentary" || m.Phase == "final_answer") && (m.Type == "message" || m.Type == "reasoning" || m.Type == "function_call")
}
func (o *outputSlot) snapshot(it responseItem) bool {
	if it.Type == "" || it.Status != "" && it.Status != "completed" || !o.bind(it) {
		return false
	}
	if !o.done && (len(o.info.Content) > 0 && !slices.Equal(o.info.Content, it.Content) || o.info.Arguments != "" && o.info.Arguments != it.Arguments) {
		return false
	}
	if o.done && (!slices.Equal(o.info.Content, it.Content) || o.info.Arguments != it.Arguments) {
		return false
	}
	if it.Type == "message" && len(it.Content) == 0 {
		return false
	}
	o.info.Content = it.Content
	o.info.Arguments = it.Arguments
	o.info.Status = it.Status
	o.done = true
	return true
}
func (o *outputSlot) nonAnswer() bool {
	return o.info.Type == "reasoning" || o.info.Type == "message" && o.info.Phase == "commentary"
}

type responseAssembly struct {
	slots                                      map[int]*outputSlot
	ids                                        map[string]int
	loose, looseArgs                           textSpan
	looseID                                    string
	final                                      responseEnvelope
	responseID                                 string
	seq, stage                                 int
	terminal, done, created, refusal, buffered bool
	meta                                       *responseStreamMeta
}

func parseResponseReaderMeta(src io.Reader, buffered bool, d *responseStreamMeta) (responseEnvelope, error) {
	if d == nil {
		d = &responseStreamMeta{}
	}
	a := responseAssembly{slots: map[int]*outputSlot{}, ids: map[string]int{}, seq: -1, buffered: buffered, meta: d}
	err := scanEvents(src, d, a.consume)
	if err != nil {
		return a.final, err
	}
	if !a.terminal {
		return a.final, d.bad("SSE_NO_TERMINAL")
	}
	if a.final.Status != "completed" {
		d.Subcode = "SSE_NOT_COMPLETED"
		return a.final, nil
	}
	d.Phase = "align"
	err = a.align()
	if err == nil && len(d.Quarantine) > 0 {
		return a.final, d.bad("SSE_UNKNOWN_EVENT")
	}
	if err == nil {
		d.Phase = "answer"
	}
	return a.final, err
}
func (a *responseAssembly) consume(name string, payload []byte) error {
	d := a.meta
	if a.done {
		return d.bad("SSE_TRAILING")
	}
	if string(bytes.TrimSpace(payload)) == "[DONE]" {
		d.event("done")
		if name != "" && name != "message" {
			return d.bad("SSE_EVENT_NAME")
		}
		if !a.terminal {
			return d.bad("SSE_NO_TERMINAL")
		}
		a.done = true
		return nil
	}
	var e streamEvent
	if name == "error" || name == "response.error" {
		return d.inband()
	}
	if handled, err := d.extension(name, payload, false); handled {
		return err
	}
	if json.Unmarshal(payload, &e) != nil {
		return d.bad("SSE_JSON")
	}
	if name != "" && name != "message" && e.Type != "" && e.Type != name {
		return d.bad("SSE_EVENT_NAME")
	}
	e.Type = first(e.Type, name)
	notice := responseNotice(e.Type)
	if a.terminal && !heartbeat(e.Type) && notice == "" {
		return d.bad("SSE_TRAILING")
	}
	// A known side event is never a second source of output or billing.
	if e.Part != nil && (e.Part.Error != nil || e.Part.Usage != nil) || e.Status != "" || e.Usage != nil || e.IncompleteDetails != nil || e.Incomplete != nil || e.OutputText != nil {
		return d.bad("SSE_CONFLICT")
	}
	if e.Type == "response.canceled" && e.Response.Status == "canceled" {
		e.Type = "response.cancelled"
		e.Response.Status = "cancelled"
	}
	if e.Item != nil && e.Type != "response.output_item.added" && e.Type != "response.output_item.done" || e.Part != nil && !strings.HasPrefix(e.Type, "response.content_part.") && !strings.HasPrefix(e.Type, "response.reasoning_summary_part.") {
		return d.bad("SSE_ITEM_CONFLICT")
	}
	if e.Delta != nil && !strings.HasSuffix(e.Type, ".delta") || e.Text != nil && !strings.HasSuffix(e.Type, ".done") || e.Arguments != nil && e.Type != "response.function_call_arguments.done" {
		return d.bad("SSE_CONFLICT")
	}
	if e.Error != nil || e.Type == "error" || e.Type == "response.error" {
		return d.inband()
	}
	if e.Sequence != nil {
		if *e.Sequence <= a.seq {
			return d.bad("SSE_SEQUENCE")
		}
		a.seq = *e.Sequence
	}
	for _, id := range []string{e.ResponseID, e.Response.ID} {
		if id != "" {
			if strings.TrimSpace(id) != id {
				return d.bad("SSE_RESPONSE_ID")
			}
			if a.responseID != "" && a.responseID != id {
				return d.bad("SSE_RESPONSE_ID")
			}
			a.responseID = id
		}
	}
	if e.Response.Object != "" && e.Response.Object != "response" {
		return d.bad("SSE_OBJECT")
	}
	if e.Summary != nil && (*e.Summary < 0 || *e.Summary >= 1024) || e.Output != nil && (*e.Output < 0 || *e.Output >= 1024) || e.Content != nil && (*e.Content < 0 || *e.Content >= 1024) {
		return d.bad("SSE_INDEX")
	}
	if e.ItemID != "" && strings.TrimSpace(e.ItemID) != e.ItemID {
		return d.bad("SSE_ITEM_ID")
	}
	if e.Output != nil {
		c := -1
		if e.Content != nil {
			c = *e.Content
		}
		d.index(*e.Output, c)
	}
	switch e.Type {
	case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
		d.event("terminal")
		d.Terminal = e.Type
		d.Phase = "terminal"
		if "response."+e.Response.Status != e.Type {
			return d.bad("SSE_STATUS_CONFLICT")
		}
		if e.Response.Error != nil || e.Type == "response.failed" {
			d.StreamError = "response_failed"
			d.event("error")
		}
		if e.Type == "response.completed" && (e.Response.Error != nil || e.Response.Incomplete != nil) {
			return d.bad("SSE_STATUS_CONFLICT")
		}
		if d.onTerminal != nil {
			d.onTerminal(d.position)
		}
		a.terminal = true
		a.final = e.Response
		return nil
	case "response.created", "response.queued", "response.in_progress":
		d.event("lifecycle")
		stage := map[string]int{"response.created": 1, "response.queued": 2, "response.in_progress": 3}[e.Type]
		status := e.Response.Status
		if e.Response.Usage != nil {
			return d.bad("SSE_USAGE_CONFLICT")
		}
		if stage < a.stage || stage == 1 && a.created || len(e.Response.Output) > 0 || e.Response.Text != nil || e.Response.Error != nil || e.Response.Incomplete != nil || status != "" && !(stage == 1 && (status == "queued" || status == "in_progress")) && "response."+status != e.Type {
			return d.bad("SSE_LIFECYCLE")
		}
		a.stage = stage
		a.created = a.created || stage == 1
		return nil
	}
	if e.Response.Usage != nil || e.Response.Error != nil || e.Response.Incomplete != nil || e.Response.Status != "" || len(e.Response.Output) > 0 || e.Response.Text != nil {
		return d.bad("SSE_LIFECYCLE")
	}
	if heartbeat(e.Type) {
		d.event("heartbeat")
		return nil
	}
	if notice != "" {
		d.event(notice)
		return nil
	}
	a.stage = 4
	kind := "message"
	switch e.Type {
	case "response.refusal.delta", "response.refusal.done":
		d.event("refusal")
		a.refusal = true
		return nil
	case "response.output_item.added", "response.output_item.done":
		d.event("output_item")
		if e.Item != nil && e.Output == nil && e.Type == "response.output_item.done" && e.Item.ID != "" {
			if idx, ok := a.ids[e.Item.ID]; ok {
				e.Output = &idx
			}
		}
		if e.Item == nil || e.Item.Type == "" || e.Output == nil {
			return d.bad("SSE_ITEM")
		}
		kind = e.Item.Type
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done":
		kind = "reasoning"
		if strings.Contains(e.Type, "_part.") && (e.Part == nil || e.Part.Type != "summary_text") || strings.HasSuffix(e.Type, ".delta") && e.Delta == nil || strings.HasSuffix(e.Type, "text.done") && e.Text == nil {
			return d.bad("SSE_REASONING")
		}
		d.event("reasoning")
		if e.Output == nil && e.ItemID == "" {
			return nil
		}
	case "response.output_text.annotation.added":
		d.event("annotation")
		if e.Output == nil && e.ItemID == "" {
			return nil
		}
	case "response.content_part.added", "response.content_part.done":
		d.event("content_part")
		if e.Part != nil && e.Part.Type == "reasoning_text" && e.Content != nil {
			// An explicit reasoning part may only belong to a reasoning slot.
			kind = "reasoning"
			d.event("reasoning")
			break
		}
		if e.Part == nil || e.Part.Type != "output_text" || e.Content == nil {
			return d.bad("SSE_PART")
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		d.event("tool")
		kind = "function_call"
		if !a.buffered {
			return d.bad("SSE_TOOL")
		}
	case "response.output_text.delta", "response.output_text.done":
		d.event("output_text")
		delta := e.Type == "response.output_text.delta"
		v := e.Text
		if delta {
			v = e.Delta
		}
		if e.Output == nil && e.Content == nil {
			if idx, ok := a.ids[e.ItemID]; ok && a.slots[idx].done {
				return d.bad("SSE_ITEM_CLOSED")
			}
			if e.ItemID != "" && a.looseID != "" && a.looseID != e.ItemID {
				return d.bad("SSE_ITEM_ID")
			}
			a.looseID = first(a.looseID, e.ItemID)
			if !a.loose.accept(v, delta) {
				return d.bad("SSE_TEXT_CONFLICT")
			}
			return nil
		}
		if e.Content == nil {
			// Missing content index: only a single explicitly opened part with a
			// matching non-empty item ID can resolve it. Never infer slot zero.
			if o := a.slots[*e.Output]; o != nil && e.ItemID != "" && e.ItemID == o.info.ID && len(o.parts) == 1 {
				for j, f := range o.parts {
					if f.added && !f.partDone {
						e.Content = &j
					}
				}
			}
			if e.Content == nil {
				return d.bad("SSE_INDEX")
			}
		}
	default:
		d.event("other")
		return d.bad("SSE_UNKNOWN_EVENT")
	}
	if e.Output == nil {
		// With no item/index, only the sole tool can own these fragments.
		// Its snapshot must still agree with the assembled argument bytes.
		if kind == "function_call" && e.ItemID == "" {
			delta := e.Type == "response.function_call_arguments.delta"
			v := e.Arguments
			if delta {
				v = e.Delta
			}
			if !a.looseArgs.accept(v, delta) {
				return d.bad("SSE_TOOL_CONFLICT")
			}
			return nil
		}
		index, ok := a.ids[e.ItemID]
		if !ok {
			return d.bad("SSE_INDEX")
		}
		e.Output = &index
	}
	i := *e.Output
	o := a.slots[i]
	if o == nil {
		o = &outputSlot{parts: map[int]*textSpan{}}
		a.slots[i] = o
	}
	if o.done {
		return d.bad("SSE_ITEM_CLOSED")
	}
	if !o.bind(responseItem{Type: kind, ID: e.ItemID}) {
		return d.bad("SSE_ITEM_ID")
	}
	if e.Item != nil {
		if e.Type != "response.output_item.added" && e.Type != "response.output_item.done" {
			return d.bad("SSE_ITEM_CONFLICT")
		}
		if !o.bind(*e.Item) {
			return d.bad("SSE_ITEM_CONFLICT")
		}
		if kind == "reasoning" {
			d.event("reasoning")
		} else if o.info.Phase == "commentary" {
			d.event("commentary")
		}
	}
	if id := o.info.ID; id != "" {
		if strings.TrimSpace(id) != id {
			return d.bad("SSE_ITEM_ID")
		}
		if prev, ok := a.ids[id]; ok && prev != i {
			return d.bad("SSE_ITEM_ID")
		}
		a.ids[id] = i
	}
	if kind == "reasoning" && e.Item == nil {
		if !o.reasoningEvent(e) {
			return d.bad("SSE_REASONING_CONFLICT")
		}
		return nil
	}
	switch e.Type {
	case "response.output_item.added":
		if o.added || len(o.reasoning) > 0 || len(o.parts) > 0 || o.args.delta || o.args.closed || e.Item.Status != "" && e.Item.Status != "in_progress" && e.Item.Status != "completed" {
			return d.bad("SSE_ITEM_ORDER")
		}
		o.added = true
		if len(e.Item.Content) > 0 || e.Item.Arguments != "" {
			o.info.Content = e.Item.Content
			o.info.Arguments = e.Item.Arguments
		}
	case "response.output_item.done":
		if !o.snapshot(*e.Item) {
			return d.bad("SSE_SNAPSHOT")
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		delta := e.Type == "response.function_call_arguments.delta"
		v := e.Arguments
		if delta {
			v = e.Delta
		}
		if !o.args.accept(v, delta) {
			return d.bad("SSE_TOOL_CONFLICT")
		}
	case "response.output_text.delta", "response.output_text.done", "response.content_part.added", "response.content_part.done":
		j := *e.Content
		f := o.parts[j]
		if f == nil {
			f = &textSpan{}
			o.parts[j] = f
		}
		switch e.Type {
		case "response.content_part.added":
			if f.added || f.delta || f.closed || f.partDone || e.Part.Text != "" {
				return d.bad("SSE_PART_ORDER")
			}
			f.added = true
		case "response.content_part.done":
			if f.partDone || f.closed && f.text.String() != e.Part.Text || !f.closed && !f.accept(&e.Part.Text, false) {
				return d.bad("SSE_PART_CONFLICT")
			}
			f.partDone = true
		default:
			delta := e.Type == "response.output_text.delta"
			v := e.Text
			if delta {
				v = e.Delta
			}
			if !f.accept(v, delta) {
				return d.bad("SSE_TEXT_CONFLICT")
			}
		}
	}
	return nil
}

// Reconcile in original output_index order, not terminal array order. Index
// shifts require matching unique IDs and real evidence for every skipped slot.
func (a *responseAssembly) align() error {
	d := a.meta
	if a.refusal {
		return d.bad("SSE_REFUSAL")
	}
	seen := map[int]bool{}
	ids := map[string]bool{}
	hasSnapshot := len(a.final.Output) > 0
	if len(a.final.Output) > 1024 {
		return d.bad("SSE_INDEX")
	}
	for j, it := range a.final.Output {
		i := j
		if it.ID != "" {
			if ids[it.ID] || strings.TrimSpace(it.ID) != it.ID {
				return d.bad("SSE_ITEM_ID")
			}
			ids[it.ID] = true
			if k, ok := a.ids[it.ID]; ok {
				i = k
			}
		}
		if seen[i] {
			return d.bad("SSE_ALIGNMENT")
		}
		seen[i] = true
		o := a.slots[i]
		if o == nil {
			o = &outputSlot{}
			a.slots[i] = o
		}
		if !o.snapshot(it) {
			return d.bad("SSE_SNAPSHOT")
		}
	}
	// The terminal array may omit reasoning/commentary or reorder known
	// items. Never infer a gap from text equality, or invent a placeholder.
	// Also validate omitted commentary against its own text events.
	var out []responseItem
	var finalText, allText strings.Builder
	toolItems := 0
	indexed, answerEvidence := false, false
	loose := a.loose.delta || a.loose.closed
	looseFound := false
	for i := 0; i < len(a.slots); i++ {
		o := a.slots[i]
		if o == nil {
			return d.bad("SSE_INDEX_GAP")
		}
		it := o.info
		if hasSnapshot && !seen[i] && !o.nonAnswer() {
			return d.bad("SSE_ALIGNMENT")
		}
		if it.Type == "reasoning" {
			for _, part := range it.Content {
				if part.Type != "reasoning_text" {
					return d.bad("SSE_REASONING")
				}
			}
			if it.Arguments != "" || it.CallID != "" || it.Name != "" || it.Role != "" || it.Phase != "" {
				return d.bad("SSE_REASONING")
			}
			continue
		}
		if it.Type == "function_call" {
			if !o.done || (o.args.delta || o.args.closed) && o.args.text.String() != it.Arguments {
				return d.bad("SSE_TOOL_CONFLICT")
			}
			if (a.looseArgs.delta || a.looseArgs.closed) && (o.args.delta || o.args.closed || a.looseArgs.text.String() != it.Arguments) {
				return d.bad("SSE_TOOL_CONFLICT")
			}
			toolItems++
			out = append(out, it)
			continue
		}
		if it.Type != "message" {
			return d.bad("SSE_ITEM")
		}
		if !o.done {
			if len(o.parts) == 0 && it.Phase == "commentary" {
				continue
			}
			if len(o.parts) == 0 && loose && (a.looseID == "" || a.looseID == it.ID) && len(a.slots) == 1 {
				it.Content = []struct{ Type, Text string }{{"output_text", a.loose.text.String()}}
			} else {
				if len(o.parts) == 0 || i > 0 && it.ID == "" || len(it.Content) > 0 {
					return d.bad("SSE_NO_SNAPSHOT")
				}
				for j := 0; j < len(o.parts); j++ {
					f := o.parts[j]
					if f == nil || !f.delta && !f.closed || !f.closed && (o.added || f.added) {
						return d.bad("SSE_PART_GAP")
					}
					it.Content = append(it.Content, struct{ Type, Text string }{"output_text", f.text.String()})
				}
			}
		}
		if len(o.parts) > 0 {
			indexed = true
			for j, f := range o.parts {
				if j >= len(it.Content) || (f.delta || f.closed) && f.text.String() != it.Content[j].Text {
					return d.bad("SSE_TEXT_CONFLICT")
				}
				if (f.delta || f.closed) && it.Phase != "commentary" {
					answerEvidence = true
				}
			}
		}
		var content strings.Builder
		for _, p := range it.Content {
			if p.Type != "output_text" {
				return d.bad("SSE_PART")
			}
			content.WriteString(p.Text)
		}
		if a.looseID != "" && a.looseID == it.ID {
			if content.String() != a.loose.text.String() {
				return d.bad("SSE_TEXT_CONFLICT")
			}
			looseFound = true
			answerEvidence = it.Phase != "commentary"
		}
		allText.WriteString(content.String())
		if it.Phase != "commentary" {
			finalText.WriteString(content.String())
		}
		out = append(out, it)
	}
	if (a.looseArgs.delta || a.looseArgs.closed) && toolItems != 1 {
		return d.bad("SSE_TOOL_CONFLICT")
	}
	if loose && indexed {
		return d.bad("SSE_MIXED_INDEX")
	}
	if len(out) == 0 && loose && len(a.slots) == 0 {
		v := a.loose.text.String()
		if a.final.Text != nil && *a.final.Text != v {
			return d.bad("SSE_TEXT_CONFLICT")
		}
		a.final.Text = &v
		finalText.WriteString(v)
		allText.WriteString(v)
		looseFound = true
		answerEvidence = true
	}
	if loose {
		if a.looseID != "" && !looseFound {
			return d.bad("SSE_ITEM_ID")
		}
		if a.looseID == "" {
			if a.loose.text.String() != finalText.String() && a.loose.text.String() != allText.String() {
				return d.bad("SSE_TEXT_CONFLICT")
			}
			answerEvidence = finalText.Len() > 0
		}
	}
	if !a.buffered && !answerEvidence {
		return d.bad("SSE_NO_TEXT_EVENTS")
	}
	if len(out) > 0 && a.final.Text != nil && *a.final.Text != finalText.String() {
		return d.bad("SSE_TEXT_CONFLICT")
	}
	if len(out) == 0 && len(a.slots) > 0 {
		return d.bad("SSE_NO_ANSWER")
	}
	a.final.Output = out
	return nil
}
func isSSE(body []byte, contentType string) bool {
	typ, _, _ := strings.Cut(contentType, ";")
	b := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff")))
	return strings.EqualFold(strings.TrimSpace(typ), "text/event-stream") || bytes.HasPrefix(b, []byte("event:")) || bytes.HasPrefix(b, []byte("data:")) || bytes.HasPrefix(b, []byte(":"))
}
func decodeResponse(body []byte, kind, contentType string, r *modelReport) (probeMessage, *probeUsage, error) {
	return decodeResponseMeta(body, kind, contentType, r, nil)
}

func decodeResponseMeta(body []byte, kind, contentType string, r *modelReport, meta *responseStreamMeta) (probeMessage, *probeUsage, error) {
	var a responseEnvelope
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\ufeff")))
	if kind == "stream" {
		r.Stream = "未通过"
		typ, _, _ := strings.Cut(contentType, ";")
		if !strings.EqualFold(strings.TrimSpace(typ), "text/event-stream") {
			return probeMessage{}, nil, errTideMIME
		}
	}
	if isSSE(body, contentType) {
		var err error
		if meta != nil {
			if a, err = parseResponseReaderMeta(bytes.NewReader(body), kind != "stream", meta); err != nil {
				return probeMessage{}, responseUsage(a), err
			}
		} else if a, err = parseResponseStream(body, kind != "stream"); err != nil {
			return probeMessage{}, nil, err
		}
	} else if !uniqueJSON(body) || json.Unmarshal(body, &a) != nil {
		if meta != nil {
			meta.Phase = "decode"
			meta.Subcode = "RESPONSES_JSON"
		}
		return probeMessage{}, nil, errors.New("Responses JSON 不完整或字段冲突；核对协议与网关分段")
	}
	if meta != nil && !isSSE(body, contentType) {
		meta.Phase = "answer"
		switch a.Status {
		case "completed", "failed", "incomplete", "cancelled", "in_progress", "queued":
			meta.Terminal = a.Status
		default:
			meta.Terminal = "missing_or_unknown"
		}
		if a.Status != "completed" {
			meta.Phase = "terminal"
			meta.Subcode = "JSON_NOT_COMPLETED"
		} else if a.Error != nil || a.Incomplete != nil {
			meta.Phase = "terminal"
			meta.Subcode = "JSON_STATUS_CONFLICT"
		}
	}
	return validateResponse(a, kind, r)
}
func decodeBufferedCodex(body []byte, kind string, r *modelReport) (probeMessage, *probeUsage, error) {
	a, err := parseResponseStream(body, true)
	if err != nil {
		return probeMessage{}, nil, err
	}
	return validateResponse(a, kind, r)
}
func responseUsage(a responseEnvelope) *probeUsage {
	if a.Usage == nil {
		return nil
	}
	u := a.Usage
	return &probeUsage{Input: u.Input, Output: u.Output, Total: u.Total, Details: u.Details, OutputDetails: u.OutputDetails}
}

func validateResponse(a responseEnvelope, kind string, r *modelReport) (probeMessage, *probeUsage, error) {
	m, u, err := a.message(kind, r)
	if kind == "tool" {
		r.Tool = "未通过"
		if err == nil {
			r.Tool = "通过"
		}
	}
	if kind == "stream" && err == nil {
		if strings.TrimSpace(m.Content) != "TIDE" {
			return m, u, errTideAnswer
		}
		r.Stream = "通过"
	}
	return m, u, err
}
