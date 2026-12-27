package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func quickFrame(payload string) string { return "data: " + payload + "\n\n" }

func quickStreamFixture(answer string) string {
	return quickFrame(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_private","status":"in_progress"}}`) +
		quickFrame(`{"type":"response.metadata","sequence_number":1,"response_id":"resp_private","metadata":{"route":"private-route","openai_chatgpt_moderation_metadata":{"presentation":"inline"}}}`) +
		"event: codex.response.metadata\n" + quickFrame(`{"headers":{"openai-model":"private-model"},"metadata":{}}`) +
		quickFrame(`{"type":"response.output_text.delta","sequence_number":2,"delta":"`+answer+`"}`) +
		quickFrame(`{"type":"codex.rate_limits","plan_type":"pro","rate_limits":{"primary":{"used_percent":42,"window_minutes":300}},"credits":null}`) +
		quickFrame(`{"type":"response.completed","sequence_number":3,"response":{"id":"resp_private","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"`+answer+`"}]}],"usage":{"input_tokens":3487,"output_tokens":140,"total_tokens":3627}}}`) +
		"data: [DONE]\n\n"
}

func TestQuickGatewayNotices(t *testing.T) {
	for _, cpa := range []bool{false, true} {
		t.Run(fmt.Sprint("cpa=", cpa), func(t *testing.T) {
			g, b, w, p := quickFixture(t, cpa)
			p.Window.Limit = 1
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				if !body.flag("stream") || i != 1 {
					t.Error("expected one streaming request")
				}
				out.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(out, quickStreamFixture("大狗叫！"))
			}
			h, e := testRound(context.Background(), b, w, p)
			if len(h) != 1 {
				t.Fatalf("missing record: %v", e)
			}
			r := h[0]
			if g.infer != 1 || g.store.pending() || g.off[1] || g.off[2] || r.Requests != 1 || r.Metered != 1 || r.Input != 3487 || r.Output != 140 || !cpa && (g.deleted != 1 || r.CostReports != 1 || r.NativeCheck.Passed != 1) {
				t.Fatal("billing, cleanup or request count changed", e)
			}
			if e != nil || !r.coherent() || r.Quick.Hits != 1 || !strings.Contains(b.quickRead(r.Quick.Ref), "大狗叫！") {
				t.Fatalf("complete, metered response rejected: %v", e)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "大狗叫") {
				t.Fatal("private data in history")
			}
		})
	}
}

func TestQuickNoticeBoundaries(t *testing.T) {
	base := quickStreamFixture("未命中")
	for _, tc := range []struct{ name, from, to, want string }{
		{"metadata is not a hit", "private-route", "大狗叫", ""},
		{"response id", `"response_id":"resp_private"`, `"response_id":"wrong"`, "SSE_RESPONSE_ID"},
		{"sequence", `"sequence_number":1`, `"sequence_number":2`, "SSE_SEQUENCE"},
		{"wrong name", "event: codex.response.metadata\ndata: {", "event: codex.response.metadata\ndata: {\"type\":\"response.metadata\",", "SSE_EVENT_NAME"},
		{"conflicting answer", `"delta":"未命中"`, `"delta":"大狗叫"`, "SSE_TEXT_CONFLICT"},
		{"injected usage", `"credits":null`, `"usage":{"input_tokens":5}`, "SSE_UNKNOWN_EVENT"},
		{"injected text", `"route":"private-route"`, `"route":[{"TEXT":"大狗叫"}]`, "SSE_UNKNOWN_EVENT"},
		{"nested error", `"credits":null`, `"credits":{"error":{"code":"bad"}}`, "SSE_UNKNOWN_EVENT"},
		{"bad status", `"credits":null`, `"status":"failed"`, "SSE_UNKNOWN_EVENT"},
		{"unrecognized", `"codex.rate_limits"`, `"codex.private-secret"`, "SSE_UNKNOWN_EVENT"},
		{"bad JSON", `"credits":null`, `"credits":null,"credits":null`, "SSE_JSON"},
		{"error", `"credits":null`, `"error":{"message":"private"}`, "SSE_EVENT_ERROR"},
		{"refusal", "data: {\"type\":\"response.completed\"", quickFrame(`{"type":"response.refusal.done"}`) + "data: {\"type\":\"response.completed\"", "SSE_REFUSAL"},
		{"no terminal", base, strings.Split(base, `data: {"type":"response.completed"`)[0], "SSE_NO_TERMINAL"},
		{"late notice", "data: [DONE]", quickFrame(`{"type":"codex.rate_limits","rate_limits":{}}`) + "data: [DONE]", ""},
		{"after DONE", base, base + quickFrame(`{"type":"response.metadata","metadata":{}}`), "SSE_TRAILING"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := strings.Replace(base, tc.from, tc.to, 1)
			if s == base {
				t.Fatal("invalid fixture")
			}
			var d responseStreamMeta
			m, u, e := decodeResponseMeta([]byte(s), quickEngine, "text/event-stream", &modelReport{}, &d)
			if (e == nil) != (tc.want == "") || d.Subcode != tc.want || strings.Contains(fmt.Sprint(d, e), "private") {
				t.Fatalf("expected %q, got %v %v", tc.want, e, d)
			}
			if e == nil && (m.Content != "未命中" || !u.within(quickCap) || u.Total != 3627 || d.Events["metadata"] != 2 || d.Events["rate_limits"] < 1 || !d.EOF) {
				t.Fatal("notice became evidence or broke metering")
			}
		})
	}
}

func TestQuickExplicitJSON(t *testing.T) {
	for _, mode := range []string{"json", "still-streams", "unexpected-event", "unexpected-event-stream"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, p := quickFixture(t, false)
			p.Window.Limit = 1
			nonStream := mode != "unexpected-event-stream"
			p.Window.Quick.NonStream = nonStream
			if nonStream {
				p.Protocol = chatProtocol
				if b.validateWindow(p, w) == nil {
					t.Fatal("Responses option accepted for Chat")
				}
				p.Protocol = responsesProtocol
			}
			if b.validateWindow(p, w) != nil {
				t.Fatal("admission")
			}
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				if body["stream"] != !nonStream || i != 1 || body["store"] != false || body.str("max_output_tokens") != "2048" {
					t.Error("wrong format, cap or retry")
				}
				switch mode {
				case "json":
					json.NewEncoder(out).Encode(Fields{"status": "completed", "output_text": "大狗叫", "usage": Fields{"input_tokens": 3487, "output_tokens": 140, "total_tokens": 3627}})
				case "still-streams":
					out.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(out, quickStreamFixture("未命中"))
				default:
					out.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(out, quickFrame(`{"type":"response.private-id","text":"大狗叫"}`)+quickStreamFixture("大狗叫"))
				}
			}
			h, e := testRound(context.Background(), b, w, p)
			if len(h) != 1 || g.infer != 1 || g.deleted != 1 || g.store.pending() || g.off[1] || g.off[2] {
				t.Fatal("request count or cleanup", e)
			}
			r := h[0]
			q := r.Quick
			if q.NonStream != nonStream || r.Metered != 1 || r.Input != 3487 || r.Output != 140 || r.NativeCheck.Passed != 1 || r.CostReports != 1 {
				t.Fatal("lost usage")
			}
			if strings.HasPrefix(mode, "unexpected-event") {
				if e == nil || !strings.Contains(r.Fault, "SSE_UNKNOWN_EVENT") || r.coherent() || q.Hits != 0 || len(q.Trials) != 0 || len(q.Quarantine) != 1 || q.Quarantine[0].First != 1 || strings.Contains(fmt.Sprint(q, r.Fault), "private") {
					t.Fatal("failed open or lost diagnostics", e)
				}
				return
			}
			if e != nil || !r.coherent() || (q.Hits == 1) != (mode == "json") || (q.Metadata == 2 && q.RateLimits == 1) != (mode == "still-streams") {
				t.Fatal("unexpected classification", e)
			}
		})
	}
}
