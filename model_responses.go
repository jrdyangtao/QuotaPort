package main

import (
	"encoding/json"
	"errors"
	"strings"
)

// Keep the wire objects separate: a Chat envelope is never evidence of a
// successful Responses request (or vice versa). Nothing here is persisted.
type responseEnvelope struct {
	ID, Object, Status string
	Error              any
	Incomplete         any `json:"incomplete_details"`
	Output             []struct {
		ID, Type, Status, Role, Phase, Name, Arguments string
		CallID                                         string `json:"call_id"`
		Content                                        []struct{ Type, Text string }
	}
	Usage *struct {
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
		return m, usage, errors.New("响应不完整，证据不足")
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
			if item.Role != "" && item.Role != "assistant" || len(item.Content) == 0 {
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
	if kind == "tool" {
		if !validTool(m) {
			return m, usage, errors.New("工具调用未通过验证")
		}
	} else if len(m.Calls) != 0 || strings.TrimSpace(m.Content) == "" {
		return m, usage, errors.New("回答缺失或含非预期工具调用")
	}
	return m, usage, nil
}

var errResponseStream = errors.New("流式响应未通过验证")

// Framing precedes JSON decoding. In particular, [DONE] and output_text.done
// cannot substitute for a terminal response event. Only the latter owns usage.
func responseStream(body []byte) (responseEnvelope, error) {
	var final responseEnvelope
	// Official events address a part by output_index + content_index. Keep
	// compatible unindexed streams separate, and never mix the two forms.
	type position struct{ output, content int }
	type fragment struct {
		text   strings.Builder
		id     string
		closed bool
	}
	parts := map[position]*fragment{}
	var unindexed strings.Builder
	var name, id string
	var data []string
	var terminal, done bool
	last := -1
	stream := strings.ReplaceAll(strings.ReplaceAll(string(body), "\r\n", "\n"), "\r", "\n")
	for line := range strings.SplitSeq(stream, "\n") {
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				data = append(data, value)
			case "", "id", "retry":
			default:
				return final, errResponseStream
			}
			continue
		}
		if len(data) == 0 {
			name = ""
			continue
		}
		payload := strings.Join(data, "\n")
		data = nil
		if done {
			return final, errResponseStream
		}
		if terminal && strings.TrimSpace(payload) == "[DONE]" {
			done = true
			name = ""
			continue
		}
		var e struct {
			Type, Delta string
			Text        *string
			ItemID      string `json:"item_id"`
			Output      *int   `json:"output_index"`
			Content     *int   `json:"content_index"`
			Sequence    *int   `json:"sequence_number"`
			Response    responseEnvelope
			Error       any
		}
		if terminal || json.Unmarshal([]byte(payload), &e) != nil || e.Error != nil || name != "" && name != e.Type {
			return final, errResponseStream
		}
		name = ""
		if e.Sequence != nil {
			if *e.Sequence <= last {
				return final, errResponseStream
			}
			last = *e.Sequence
		}
		if e.Response.ID != "" {
			if id != "" && id != e.Response.ID {
				return final, errResponseStream
			}
			id = e.Response.ID
		}
		switch e.Type {
		case "response.output_text.delta", "response.output_text.done":
			if e.Output == nil && e.Content == nil {
				if e.Type == "response.output_text.delta" {
					unindexed.WriteString(e.Delta)
				}
				continue
			}
			if e.Output == nil || e.Content == nil || *e.Output < 0 || *e.Content < 0 {
				return final, errResponseStream
			}
			key := position{*e.Output, *e.Content}
			f := parts[key]
			if f == nil {
				f = &fragment{id: e.ItemID}
				parts[key] = f
			}
			if f.closed || f.id != "" && e.ItemID != "" && f.id != e.ItemID {
				return final, errResponseStream
			}
			if e.Type == "response.output_text.done" {
				if e.Text == nil || f.text.String() != *e.Text {
					return final, errResponseStream
				}
				f.closed = true
			} else {
				f.text.WriteString(e.Delta)
			}
		case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
			if "response."+e.Response.Status != e.Type {
				return final, errResponseStream
			}
			final = e.Response
			terminal = true
		case "response.created", "response.in_progress", "response.queued", "response.output_item.added", "response.output_item.done", "response.content_part.added", "response.content_part.done", "response.output_text.annotation.added", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done":
			if e.Response.Error != nil {
				return final, errResponseStream
			}
		default:
			return final, errResponseStream
		}
	}
	if !terminal || len(data) > 0 || name != "" {
		return final, errResponseStream
	}
	if final.Status == "completed" {
		// Do not concatenate deltas, done snapshots and final output: that would
		// count one answer multiple times. Require agreement with the final text.
		indexed := len(parts) > 0
		if indexed && unindexed.Len() > 0 {
			return final, errResponseStream
		}
		var text strings.Builder
		for i, item := range final.Output {
			if item.Type != "message" {
				continue
			}
			for j, part := range item.Content {
				if indexed {
					key := position{i, j}
					f := parts[key]
					if f == nil || f.text.String() != part.Text || f.id != "" && item.ID != "" && f.id != item.ID {
						return final, errResponseStream
					}
					delete(parts, key)
				}
				text.WriteString(part.Text)
			}
		}
		if len(parts) > 0 || !indexed && unindexed.String() != text.String() {
			return final, errResponseStream
		}
	}
	return final, nil
}
func decodeResponse(body []byte, kind, contentType string, r *modelReport) (probeMessage, *probeUsage, error) {
	var a responseEnvelope
	if kind == "stream" {
		r.Stream = "未通过"
		typ, _, _ := strings.Cut(contentType, ";")
		if !strings.EqualFold(strings.TrimSpace(typ), "text/event-stream") {
			return probeMessage{}, nil, errResponseStream
		}
		var err error
		if a, err = responseStream(body); err != nil {
			return probeMessage{}, nil, err
		}
	} else if json.Unmarshal(body, &a) != nil {
		return probeMessage{}, nil, errors.New("响应结构不完整")
	}
	m, u, err := a.message(kind, r)
	if kind == "tool" {
		r.Tool = "未通过"
		if err == nil {
			r.Tool = "通过"
		}
	}
	if kind == "stream" && err == nil {
		if strings.TrimSpace(m.Content) != "TIDE" {
			return m, u, errResponseStream
		}
		r.Stream = "通过"
	}
	return m, u, err
}
