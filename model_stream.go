package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

var errTideAnswer = errors.New("流式专项答案不是 TIDE，未通过")
var errTideMIME = errors.New("流式专项 MIME 不是 text/event-stream，未通过")

func acceptFormat(stream bool) string {
	if stream {
		return "text/event-stream"
	}
	return "application/json"
}

// Only counters from local enums, never wire type names, payloads, or IDs.
type responseStreamMeta struct {
	onTerminal                            func(int)
	position                              int
	ordinal                               int
	Quarantine                            []isolatedFrame
	Events                                map[string]int
	Indexes                               []string
	Terminal, StreamError, Subcode, Phase string
	EOF, Disconnect                       bool
}

func (d *responseStreamMeta) apply(q *probeStep) {
	if q == nil {
		return
	}
	q.Quarantine = d.Quarantine
	q.Subcode, q.Phase, q.Terminal, q.StreamError = d.Subcode, d.Phase, d.Terminal, d.StreamError
	q.Events, q.Indexes, q.EOF, q.Disconnect = d.Events, d.Indexes, d.EOF, d.Disconnect
}
func (d *responseStreamMeta) event(name string) {
	if d.Events == nil {
		d.Events = map[string]int{}
	}
	d.Events[name]++
}
func (d *responseStreamMeta) index(o, c int) {
	if len(d.Indexes) >= 24 {
		return
	}
	v := fmt.Sprint(o)
	if c >= 0 {
		v += fmt.Sprint(":", c)
	}
	if !slices.Contains(d.Indexes, v) {
		d.Indexes = append(d.Indexes, v)
	}
}
func (d *responseStreamMeta) bad(code string) error {
	d.Subcode = code
	return fmt.Errorf("%w（%s）", errResponseStream, code)
}
func (d *responseStreamMeta) inband() error {
	d.StreamError = "event_error"
	d.event("error")
	return d.bad("SSE_EVENT_ERROR")
}

// Consume incrementally. Only a clean EOF may terminate a final non-blank
// data line. A validation stop is NOT evidence of transport disconnect.
func scanEvents(src io.Reader, d *responseStreamMeta, handle func(string, []byte) error) error {
	d.EOF = false
	d.Phase = "framing"
	scan := bufio.NewScanner(io.MultiReader(src, strings.NewReader("\n\n")))
	scan.Buffer(make([]byte, 8192), (6<<20)+8)
	d.position = 0
	scan.Split(func(data []byte, eof bool) (int, []byte, error) {
		n, line, err := sseLine(data, eof)
		d.position += n
		return n, line, err
	})
	var name string
	var data []string
	first := true
	for scan.Scan() {
		if !utf8.Valid(scan.Bytes()) {
			return d.bad("SSE_UTF8")
		}
		line := scan.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				if name != "" {
					return d.bad("SSE_FRAMING")
				}
				name = value
			case "data":
				data = append(data, value)
			case "":
				d.event("comment")
			case "id", "retry":
			default:
				return d.bad("SSE_FRAMING")
			}
			continue
		}
		if len(data) == 0 {
			if name != "" {
				d.ordinal++
				switch name {
				case "ping", "keepalive", "heartbeat", "response.heartbeat":
					d.event("heartbeat")
				case "error", "response.error":
					return d.inband()
				default:
					d.isolate(name)
				}
			}
			name = ""
			continue
		}
		d.ordinal++
		d.Phase = "event"
		if err := handle(name, []byte(strings.Join(data, "\n"))); err != nil {
			return err
		}
		data = nil
		name = ""
		d.Phase = "framing"
	}
	if err := scan.Err(); err != nil {
		d.Disconnect = true
		d.Subcode = "BODY_DISCONNECT"
		d.Phase = "body"
		if f, ok := err.(bodyFault); ok {
			return f.error
		}
		return errResponseStream
	}
	d.EOF = true
	d.Phase = "terminal"
	return nil
}

func readStream(b []byte) (*probeUsage, bool) {
	_, u, e := chatStream(b, "stream", &responseStreamMeta{})
	return u, e == nil
}
func chatStream(b []byte, kind string, d *responseStreamMeta) (probeMessage, *probeUsage, error) {
	var m probeMessage
	var usage *probeUsage
	var text, args strings.Builder
	var tool probeTool
	var id string
	done, finish := false, false
	chunks := 0
	err := scanEvents(bytes.NewReader(b), d, func(name string, payload []byte) error {
		if done {
			return d.bad("SSE_TRAILING")
		}
		if name == "error" {
			return d.inband()
		}

		if string(bytes.TrimSpace(payload)) == "[DONE]" {
			if name != "" && name != "message" {
				return d.bad("SSE_EVENT_NAME")
			}
			d.event("done")
			done = true
			if finish && d.onTerminal != nil {
				d.onTerminal(d.position)
			}
			if !finish {
				return d.bad("CHAT_NO_FINISH")
			}
			return nil
		}
		if handled, err := d.extension(name, payload, true); handled {
			return err
		}
		var f struct {
			ID, Object string
			Error      any
			Usage      *probeUsage
			Choices    []struct {
				Index  int
				Finish string `json:"finish_reason"`
				Delta  struct {
					Role, Content, Refusal string
					Calls                  []struct {
						Index    int
						ID, Type string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
			}
		}
		if json.Unmarshal(payload, &f) != nil {
			return d.bad("CHAT_JSON")
		}
		if f.Error != nil {
			return d.inband()
		}
		if f.ID != "" {
			if id != "" && id != f.ID {
				return d.bad("SSE_RESPONSE_ID")
			}
			id = f.ID
		}
		if f.Object != "" && f.Object != "chat.completion.chunk" || f.Choices == nil || len(f.Choices) > 1 {
			return d.bad("CHAT_CHOICE")
		}
		if f.Usage != nil {
			if usage != nil {
				return d.bad("CHAT_USAGE_CONFLICT")
			}
			usage = f.Usage
			d.event("usage")
		}
		for _, c := range f.Choices {
			if finish || c.Index != 0 || c.Delta.Role != "" && c.Delta.Role != "assistant" || c.Delta.Refusal != "" {
				return d.bad("CHAT_CHOICE")
			}
			chunks++
			d.event("chunk")
			d.index(0, -1)
			text.WriteString(c.Delta.Content)
			for _, v := range c.Delta.Calls {
				if kind != "tool" || v.Index != 0 || v.ID != "" && tool.ID != "" && v.ID != tool.ID || v.Type != "" && v.Type != "function" {
					return d.bad("CHAT_TOOL")
				}
				tool.ID = first(tool.ID, v.ID)
				tool.Type = first(tool.Type, v.Type)
				tool.Function.Name += v.Function.Name
				args.WriteString(v.Function.Arguments)
				d.event("tool")
			}
			if c.Finish != "" {
				finish = true
				d.event("finish")
				if kind == "tool" && c.Finish == "tool_calls" {
					d.Terminal = "tool_calls"
				} else if kind != "tool" && c.Finish == "stop" {
					d.Terminal = "stop"
				} else {
					d.Terminal = "invalid"
					return d.bad("CHAT_FINISH")
				}
			}
		}
		return nil
	})
	if err != nil {
		return m, nil, err
	}
	if !done || !finish {
		return m, nil, d.bad("CHAT_NO_DONE")
	}
	if len(d.Quarantine) > 0 {
		return m, usage, d.bad("SSE_UNKNOWN_EVENT")
	}
	d.Phase = "answer"
	m.Content = text.String()
	if kind == "tool" {
		tool.Function.Arguments = args.String()
		m.Calls = []probeTool{tool}
		if !validTool(m) {
			d.Subcode = "CHAT_TOOL"
			return m, usage, errToolAnswer
		}
	} else if kind == "stream" && strings.TrimSpace(m.Content) != "TIDE" {
		d.Subcode = "TIDE_ANSWER"
		return m, usage, errTideAnswer
	} else if strings.TrimSpace(m.Content) == "" || kind == "stream" && chunks < 2 {
		return m, usage, d.bad("CHAT_CONTENT")
	}
	return m, usage, nil
}

// Bound diagnostics independently of the wire byte limit. Ordinals count
// dispatched frames, not provider sequence values or internal event counters.
type isolatedFrame struct {
	Class              string
	First, Last, Count int
}

func (d *responseStreamMeta) isolate(name string) {
	class := "extension"
	if name == "" || name == "message" {
		class = "missing_name"
	} else if strings.HasPrefix(name, "response.") {
		class = "response_extension"
	}
	d.event("other")
	for i := range d.Quarantine {
		v := &d.Quarantine[i]
		if v.Class == class {
			v.Last = d.ordinal
			v.Count++
			return
		}
	}
	d.Quarantine = append(d.Quarantine, isolatedFrame{class, d.ordinal, d.ordinal, 1})
}

// Sub2API and CPA may forward these Responses side channels. Keep the
// allowlist exact: an arbitrary extension is still quarantined.
func responseNotice(kind string) string {
	switch kind {
	case "response.metadata", "codex.response.metadata":
		return "metadata"
	case "codex.rate_limits":
		return "rate_limits"
	}
	return ""
}

// No part of a notice is a source of answer text, errors or billing. The
// ordinary decoder still checks response_id and sequence_number. uniqueJSON
// has already bounded nesting and rejected duplicate keys.
func validNotice(class string, payload []byte) bool {
	var fields map[string]any
	if json.Unmarshal(payload, &fields) != nil {
		return false
	}
	for key, value := range fields {
		switch key {
		case "type", "response_id", "sequence_number":
			if value == nil {
				return false
			}
		case "metadata", "headers", "safety_buffering":
			if _, ok := value.(map[string]any); class != "metadata" || !ok && value != nil {
				return false
			}
		case "rate_limits", "credits", "code_review_rate_limits":
			if _, ok := value.(map[string]any); class != "rate_limits" || !ok && value != nil {
				return false
			}
		case "additional_rate_limits":
			if class != "rate_limits" {
				return false
			}
			switch value.(type) {
			case nil, map[string]any, []any:
			default:
				return false
			}
		case "metered_limit_name", "limit_name", "plan_type", "rate_limit_reached_type":
			if _, ok := value.(string); class != "rate_limits" || !ok && value != nil {
				return false
			}
		default:
			return false
		}
	}
	return !noticeConflict(fields)
}

func noticeConflict(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			switch strings.ToLower(k) {
			case "response", "choices", "message", "content", "item", "part", "text", "output_text", "output", "delta",
				"refusal", "arguments", "tool_calls", "function_call", "error", "status", "incomplete", "incomplete_details",
				"usage", "input_tokens", "output_tokens", "total_tokens":
				return true
			}
			if noticeConflict(val) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if noticeConflict(val) {
				return true
			}
		}
	}
	return false
}

// Inspect only the discriminator before typed decoding: extension schemas may
// use fields such as delta or item differently. Never merge their IDs, text,
// sequence values or usage into the trusted assembly.
func (d *responseStreamMeta) extension(name string, payload []byte, chat bool) (bool, error) {
	var h struct {
		Type     string
		Error    any
		Choices  json.RawMessage
		Response struct{ Error any }
	}
	if !uniqueJSON(payload) || json.Unmarshal(payload, &h) != nil || !bytes.HasPrefix(bytes.TrimSpace(payload), []byte("{")) {
		if chat {
			return true, d.bad("CHAT_JSON")
		}
		return true, d.bad("SSE_JSON")
	}
	kind := first(h.Type, name)
	if name == "error" || name == "response.error" || h.Error != nil || kind == "error" || kind == "response.error" {
		return true, d.inband()
	}
	if name != "" && name != "message" && h.Type != "" && name != h.Type {
		return true, d.bad("SSE_EVENT_NAME")
	}
	if class := responseNotice(kind); !chat && class != "" {
		if !validNotice(class, payload) {
			d.isolate(kind)
			return true, nil
		}
		return false, nil
	}
	if heartbeat(kind) {
		// Only an inert heartbeat can be ignored. A heart-beat label cannot
		// hide output, tool arguments, status, usage or error information.
		var fields map[string]json.RawMessage
		if json.Unmarshal(payload, &fields) != nil {
			return true, d.bad("SSE_JSON")
		}
		for k, v := range fields {
			if k == "timestamp" || k == "sequence_number" {
				var number *uint64
				if json.Unmarshal(v, &number) == nil && number != nil {
					continue
				}
			}
			if k != "type" {
				d.isolate(kind)
				return true, nil
			}
		}
		if chat {
			d.event("heartbeat")
			return true, nil
		}
		return false, nil
	}
	if !chat && (strings.HasPrefix(kind, "response.reasoning_") || kind == "response.output_text.annotation.added") {
		// Recognized auxiliary events must not smuggle a second answer, status,
		// tool call or receipt. Never retain field names supplied by a provider.
		var fields map[string]json.RawMessage
		if json.Unmarshal(payload, &fields) != nil {
			return true, d.bad("SSE_JSON")
		}
		for k := range fields {
			switch k {
			case "type", "sequence_number", "output_index", "item_id", "response_id", "content_index", "summary_index", "obfuscation":
			case "delta":
				if !strings.HasSuffix(kind, ".delta") {
					return true, d.bad("SSE_CONFLICT")
				}
			case "text":
				if !strings.HasSuffix(kind, "text.done") {
					return true, d.bad("SSE_CONFLICT")
				}
			case "part":
				if !strings.Contains(kind, "_part.") {
					return true, d.bad("SSE_CONFLICT")
				}
			case "annotation", "annotation_index":
				if kind != "response.output_text.annotation.added" {
					return true, d.bad("SSE_CONFLICT")
				}
			default:
				d.isolate(kind)
				return true, nil
			}
		}
	}
	if !chat && kind != "response.failed" && h.Response.Error != nil {
		return true, d.inband()
	}
	if chat {
		if (kind == "" || kind == "message" || kind == "chat.completion.chunk") && h.Choices != nil {
			return false, nil
		}
	} else {
		switch kind {
		case "response.completed", "response.incomplete", "response.failed", "response.cancelled",
			"response.created", "response.queued", "response.in_progress", "response.canceled", "response.refusal.delta", "response.refusal.done",
			"response.output_item.added", "response.output_item.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
			"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done",
			"response.output_text.annotation.added", "response.content_part.added", "response.content_part.done",
			"response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_text.delta", "response.output_text.done":
			return false, nil
		}
	}
	if h.Response.Error != nil {
		return true, d.inband()
	}
	d.isolate(kind)
	return true, nil
}

func heartbeat(kind string) bool {
	switch kind {
	case "ping", "keepalive", "heartbeat", "response.heartbeat":
		return true
	}
	return false
}
