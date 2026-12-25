package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeEndpointProtocols(t *testing.T) {
	for proto, path := range map[string]string{"chat": "/chat/completions", "responses": "/responses"} {
		for _, base := range []string{"", "/", "/v1", "/v1/", "/v1" + path, "/v1" + path + "/", path, path + "/"} {
			p := probeInput{NoAuth: true, Endpoint: "https://EXAMPLE.org" + base, Model: "m", Protocol: proto, Confirm: true}
			want := "https://example.org/v1" + path
			if strings.HasPrefix(base, path) {
				want = "https://example.org" + path
			}
			if !p.valid() || p.endpoint() != want {
				t.Fatal(proto, base, p.endpoint())
			}
		}
	}
	for _, path := range []string{"/v1/chat/completions", "/chat/completions/", "/v1/responses?key=bad", "/v1/responses#", "//v1", "/v1/%72esponses", "/v1/responses/../responses", "/v2"} {
		if (probeInput{Endpoint: "https://example.org" + path, Protocol: "responses"}).endpoint() != "" {
			t.Fatal(path)
		}
	}
	if (probeInput{Endpoint: "https://example.org", Protocol: "auto"}).endpoint() != "" {
		t.Fatal("auto detection not allowed")
	}
}

func mockResponse(text string, input int) Fields {
	part := func(s string) Fields { return Fields{"type": "output_text", "text": s} }
	cut := len(text) / 2
	return Fields{"object": "response", "id": "private-response-id", "status": "completed", "output": []Fields{
		{"type": "reasoning", "summary": "private-ignored"},
		{"type": "message", "role": "assistant", "status": "completed", "content": []Fields{part(text[:cut]), part(text[cut:])}},
	}, "usage": Fields{"input_tokens": input, "input_tokens_details": Fields{"cached_tokens": 3, "cache_write_tokens": 1}, "output_tokens": 4, "output_tokens_details": Fields{"reasoning_tokens": 2}, "total_tokens": input + 4}}
}
func mockStream() string {
	raw, _ := json.Marshal(mockResponse("TIDE", 10))
	return ": heartbeat\r\n\r\nevent: response.created\r\ndata: {\"type\":\"response.created\",\"sequence_number\":0}\r\n\r\n" + `event: response.output_text.delta
data: {"type":"response.output_text.delta",
data: "delta":"TI","sequence_number":2}

data: {"type":"response.output_text.delta","delta":"DE","sequence_number":3}

event: response.output_text.done
data: {"type":"response.output_text.done","text":"TIDE"}

event: response.completed
data: {"type":"response.completed","response":` + string(raw) + "}\n\n"
}
func TestResponsesProbeEndToEnd(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		var in Fields
		if json.NewDecoder(q.Body).Decode(&in) != nil || q.URL.Path != "/v1/responses" || q.Method != "POST" || q.Header.Get("Authorization") != "Bearer private-fixture" || in["messages"] != nil || in["max_completion_tokens"] != nil || in["max_output_tokens"] != float64(384) || in["store"] != false || in["stream_options"] != nil {
			t.Error("wrong protocol")
			w.WriteHeader(400)
			return
		}
		prompt := in["input"].(string)
		if in["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, mockStream())
			return
		}
		size := 10
		if strings.Contains(prompt, tokenWords[1]) {
			size = 60
		}
		if strings.Contains(prompt, tokenWords[2]) {
			size = 30
		}
		out := mockResponse(simulatedAnswer(prompt), size)
		if tools, ok := in["tools"].([]any); ok {
			fn := tools[0].(map[string]any)
			choice := in["tool_choice"].(map[string]any)
			if fn["name"] != "record_color" || fn["function"] != nil || fn["strict"] != true || choice["name"] != fn["name"] || in["parallel_tool_calls"] != false {
				t.Error("non-flat function")
			}
			out["output"] = []Fields{{"type": "reasoning"}, {"type": "function_call", "name": "record_color", "id": "fc_private", "call_id": "private-call", "arguments": `{"color":"teal"}`}}
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	p := probeInput{PlainHTTP: true, Endpoint: srv.URL + "/v1/", Protocol: "responses", Confirm: true, Model: "example", Secret: "private-fixture"}
	r, err := runProbe(context.Background(), p, func(int) {})
	if err != nil || calls.Load() != 12 || !r.complete() || r.Tool != "通过" || r.Stream != "通过" || r.Reasoning != 24 || r.Cached != 36 || r.CacheWritten != 12 || r.ReasoningReports != 12 || r.Output != 48 || r.Passed != 3 {
		t.Fatal(err, r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), srv.URL) {
		t.Fatal("leak")
	}
	ref := r
	ref.Reference = true
	ref.Protocol = ""
	r.evaluate([]modelReport{ref, ref, ref}, false)
	if r.Baseline != 0 || r.Identity != unknown {
		t.Fatal("cross-protocol baseline")
	}
	r.Protocol = "chat"
	r.evaluate([]modelReport{ref, ref, ref}, false)
	if r.Identity != similar {
		t.Fatal("legacy chat baseline lost")
	}
}
func TestResponsesRejectAmbiguity(t *testing.T) {
	s := mockStream()
	for _, wire := range []string{strings.Split(s, "event: response.completed")[0], s + s, strings.Replace(s, `"delta":"TI"`, `"delta":"BI"`, 1), strings.Replace(s, `"sequence_number":3`, `"sequence_number":1`, 1), strings.Replace(s, "event: response.completed", "event: response.failed", 1), s + "data: {\"type\":\"error\"}\n\n", `data: [DONE]` + "\n\n"} {
		if _, _, err := decodeResponse([]byte(wire), "stream", "text/event-stream", &modelReport{}); err == nil {
			t.Fatal("accepted bad stream")
		}
	}
	for _, status := range []string{"incomplete", "cancelled", "failed"} {
		var r modelReport
		wire := fmt.Sprintf("data: {\"type\":\"response.%s\",\"response\":{\"status\":\"%s\"}}\n\n", status, status)
		if _, _, err := decodeResponse([]byte(wire), "stream", "text/event-stream", &r); err == nil || r.Incomplete != (status != "failed") {
			t.Fatal(status, r)
		}
	}
	for _, body := range []string{`{"status":"completed","output":[{"type":"message","content":[{"type":"refusal"}]}]}`, `{"status":"completed","output":[{"type":"function_call","id":"fc","arguments":"{}"}]}`, `{"status":"completed","error":{"message":"private"}}`, `{"choices":[{"finish_reason":"stop"}]}`, `{"status":"incomplete"}`, `{"status":"cancelled"}`, `{"status":"failed"}`, `{"status":"in_progress"}`, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,"output_tokens_details":{"reasoning_tokens":2}}}`} {
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { count.Add(1); fmt.Fprint(w, body) }))
		r, err := runProbe(context.Background(), probeInput{PlainHTTP: true, NoAuth: true, Endpoint: srv.URL, Model: "test", Protocol: "responses", Confirm: true}, func(int) {})
		srv.Close()
		if err != nil || r.Fault == "" || strings.Contains(r.Fault, "private") || r.Metered != 0 || count.Load() != 1 {
			t.Fatal("fallback or malformed evidence", r)
		}
	}
}
func TestResponsesTimeoutAndCancel(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if !timeout {
				cancel()
			}
			<-ctx.Done()
		}))
		r, _ := runProbe(ctx, probeInput{PlainHTTP: true, NoAuth: true, Endpoint: srv.URL, Model: "test", Protocol: "responses", Confirm: true}, func(int) {})
		cancel()
		srv.Close()
		if r.Requests != 1 || timeout && r.Fault != "检测超时" || !timeout && r.Fault != "已取消" {
			t.Fatal(r)
		}
	}
}

func TestResponsesIndexedPartsAndCommentary(t *testing.T) {
	const body = `data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"working"}

data: {"type":"response.output_text.delta","output_index":2,"content_index":0,"delta":"DE"}

data: {"type":"response.output_text.delta","item_id":"a","output_index":1,"content_index":0,"delta":"TI"}

data: {"type":"response.output_text.done","item_id":"a","output_index":1,"content_index":0,"text":"TI"}

data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","phase":"commentary","content":[{"type":"output_text","text":"working"}]},{"type":"message","id":"a","phase":"final_answer","content":[{"type":"output_text","text":"TI"}]},{"type":"message","content":[{"type":"output_text","text":"DE"}]}]}}

`
	m, _, err := decodeResponse([]byte(body), "stream", "text/event-stream", &modelReport{})
	if err != nil || m.Content != "TIDE" {
		t.Fatal(m, err)
	}
	for _, invalid := range []string{strings.Replace(body, `"text":"TI"`, `"text":"x"`, 1), strings.Replace(body, `"item_id":"a"`, `"item_id":"wrong"`, 1), strings.Replace(body, `"output_index":2`, `"output_index":4`, 1)} {
		if _, _, err := decodeResponse([]byte(invalid), "stream", "text/event-stream", &modelReport{}); err == nil {
			t.Fatal("conflicting fragment")
		}
	}
}
