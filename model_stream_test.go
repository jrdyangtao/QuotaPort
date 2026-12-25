package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStreamAutoSelectsJSONForFingerprint(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		if req.URL.Path != "/v1/responses" {
			t.Errorf("path=%s", req.URL.Path)
		}
		var in Fields
		if json.NewDecoder(req.Body).Decode(&in) != nil {
			t.Error("request json")
			return
		}
		if _, ok := in["stream"]; ok {
			t.Error("numeric fingerprint must default to JSON")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mockResponse("[1]", 10))
	}))
	defer srv.Close()
	p := probeInput{Protocol: "responses", Format: "auto", Endpoint: srv.URL, Model: "test", NoAuth: true, Confirm: true, PlainHTTP: true}
	if !p.valid() {
		t.Fatal("auto admission")
	}
	var r modelReport
	r.Steps = []probeStep{{Kind: "bank"}}
	if _, _, err := probeCall(t.Context(), probeClient(), p, "bank", "numeric", &r); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 || r.Steps[0].Format != "JSON" {
		t.Fatalf("requests=%d step=%+v", requests.Load(), r.Steps[0])
	}
}

func TestStreamAutoSelectsSSEForStreamWithoutRetry(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, mockStream())
	}))
	defer srv.Close()
	p := probeInput{Protocol: "responses", Format: "auto", Endpoint: srv.URL, Model: "test", NoAuth: true, Confirm: true, PlainHTTP: true}
	var r modelReport
	r.Steps = []probeStep{{Kind: "stream"}}
	m, _, err := probeCall(t.Context(), probeClient(), p, "stream", "TIDE", &r)
	if err != nil || m.Content != "TIDE" || requests.Load() != 1 || r.Steps[0].Format != "SSE" {
		t.Fatalf("err=%v message=%q requests=%d step=%+v", err, m.Content, requests.Load(), r.Steps[0])
	}
}

func TestStreamSparseAndReorderedIndexedSnapshotsNeedIDs(t *testing.T) {
	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","item_id":"a","output_index":0,"content_index":0,"delta":"T"}`,
		`data: {"type":"response.output_text.delta","item_id":"b","output_index":1,"content_index":0,"delta":"I"}`,
		`data: {"type":"response.output_text.delta","item_id":"c","output_index":2,"content_index":0,"delta":"DE"}`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"a","role":"assistant","content":[{"type":"output_text","text":"T"}]}}`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"b","role":"assistant","content":[{"type":"output_text","text":"I"}]}}`,
		`data: {"type":"response.output_item.done","output_index":2,"item":{"type":"message","id":"c","role":"assistant","content":[{"type":"output_text","text":"DE"}]}}`,
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","id":"c","role":"assistant","content":[{"type":"output_text","text":"DE"}]},{"type":"message","id":"a","role":"assistant","content":[{"type":"output_text","text":"T"}]},{"type":"message","id":"b","role":"assistant","content":[{"type":"output_text","text":"I"}] }]}}`,
	}, "\n\n") + "\n\n"
	m, _, err := decodeResponse([]byte(body), "stream", "text/event-stream", &modelReport{})
	if err != nil || m.Content != "TIDE" {
		t.Fatalf("content=%q err=%v", m.Content, err)
	}

	noID := strings.ReplaceAll(body, `"item_id":"c",`, "")
	noID = strings.ReplaceAll(noID, `"id":"c",`, "")
	if _, _, err := decodeResponse([]byte(noID), "stream", "text/event-stream", &modelReport{}); err == nil {
		t.Fatal("accepted sparse index without reliable ID")
	}
}

func TestStreamStreamDiagnosticsAreRedactedAndTerminalRequired(t *testing.T) {
	meta := responseStreamMeta{}
	body := `data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"T"}` + "\n\n" +
		`data: {"type":"error","error":{"message":"private body must not persist"}}` + "\n\n"
	_, err := parseResponseReaderMeta(strings.NewReader(body), false, &meta)
	if err == nil || meta.StreamError != "event_error" || meta.EOF || meta.Disconnect || meta.Events["output_text"] != 1 {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}
	if strings.Contains(fmt.Sprint(meta), "private") {
		t.Fatal("diagnostic leaked provider text")
	}
}

func TestStreamStreamFailureStillMatchesIndependentUsage(t *testing.T) {
	var inference atomic.Int32
	const mark = "account-mark"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/admin/usage" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(Fields{"code": 0, "data": Fields{"total": 1, "page": 1, "pages": 1, "items": []Fields{{"request_id": "client:stream-1", "account_id": 1, "model": "test", "inbound_endpoint": "/v1/responses", "actual_cost": 0.019328}}}})
			return
		}
		inference.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Client-Request-ID", "stream-1")
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"TIDE"}`+"\n\n")
	}))
	defer srv.Close()
	p := probeInput{Protocol: "responses", Format: "sse", Endpoint: srv.URL, Model: "test", NoAuth: true, Confirm: true, check: func() error { return nil }}
	ps := probeSite{site: Site{Root: srv.URL}, key: "admin", rows: map[string]Row{mark: {ID: 1}}}
	p.usage = &usageProbe{strict: true, site: ps, seen: &receiptWindow{}, live: func(m string) bool { return m == mark }}
	var r modelReport
	r.Steps = []probeStep{{Kind: "bank"}}
	_, _, err := probeCall(t.Context(), probeClient(), p, "bank", "TIDE", &r)
	if err == nil || inference.Load() != 1 {
		t.Fatalf("err=%v requests=%d", err, inference.Load())
	}
	if len(r.Receipts) != 1 || r.Receipts[0] != mark || r.CostReports != 1 || r.Cost != 0.019328 {
		t.Fatalf("usage not retained: %+v", r)
	}
}

func TestStreamIndexedLifecycle(t *testing.T) {
	const head = `data: {"type":"response.created","response":{"id":"private-r","status":"in_progress"}}

data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"private-reason"}}

data: {"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"private-reason","delta":"private-thought"}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"private-reason"}}

data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"private-m","phase":"final_answer"}}

data: {"type":"response.content_part.added","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}

data: {"type":"response.output_text.delta","output_index":1,"item_id":"private-m","content_index":0,"delta":"TIDE"}

data: {"type":"response.output_text.done","output_index":1,"content_index":0,"text":"TIDE"}

data: {"type":"response.content_part.done","output_index":1,"content_index":0,"part":{"type":"output_text","text":"TIDE"}}

`
	const answer = `{"type":"message","id":"private-m","status":"completed","content":[{"type":"output_text","text":"TIDE"}]}`
	const reasoning = `{"type":"reasoning","id":"private-reason"}`
	const item = `data: {"type":"response.output_item.done","output_index":1,"item":` + answer + "}\n\n"
	terminal := func(output string) string {
		return `data: {"type":"response.completed","response":{"id":"private-r","status":"completed"` + output + "}}\n\n"
	}
	for _, snap := range []string{"", `,"output":[]`, `,"output":[` + answer + `]`, `,"output":[` + answer + `,` + reasoning + `]`, `,"output":[` + reasoning + `,` + answer + `]`} {
		for _, done := range []string{"", item} {
			var d responseStreamMeta
			m, _, e := decodeResponseMeta([]byte(head+done+terminal(snap)), "stream", "text/event-stream", &modelReport{}, &d)
			if e != nil || m.Content != "TIDE" || !d.EOF || d.Terminal != "response.completed" || d.Events["reasoning"] < 1 || strings.Contains(fmt.Sprint(d), "private") {
				t.Fatal(e, d)
			}
		}
	}
	end := terminal(`,"output":[` + answer + `]`)
	for _, bad := range []string{head + item, head + item + "data: [DONE]\n\n", head + item + strings.Replace(end, "private-r", "other", 1), head + item + strings.Replace(end, "private-m", "wrong", 1), head + item + strings.Replace(end, "TIDE", "B", 1), head + item + strings.Replace(end, `"status":"completed"`, `"status":"in_progress"`, 1), strings.ReplaceAll(head+item+end, `"output_index":1`, `"output_index":9`), head + item + end + end, head + item + terminal(`,"output":[`+reasoning+`]`), head + item + strings.Replace(end, `"id":"private-m",`, "", 1), head + item + `data: {"type":"response.failed","response":{"status":"failed","error":{"message":"private"}}}`, head + item + `data: {"type":"response.completed","response":{"status":"completed"}`} {
		var d responseStreamMeta
		if _, _, e := decodeResponseMeta([]byte(bad), "stream", "text/event-stream", &modelReport{}, &d); e == nil || d.Subcode == "" || strings.Contains(fmt.Sprint(d), "private") {
			t.Fatal("invalid accepted or leaked", d)
		}
	}
	badTool := `data: {"type":"response.function_call_arguments.delta","delta":"{}"}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","name":"record_color","call_id":"private","arguments":"{\"color\":\"teal\"}"}}

data: {"type":"response.completed","response":{"status":"completed"}}`
	if _, e := parseResponseStream([]byte(badTool), true); e == nil {
		t.Fatal("contradictory arguments accepted")
	}
}

func TestStreamFirstFailureWithExactBill(t *testing.T) {
	for _, mode := range []string{"event", "eof", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = "auto"
			in.Strategy = "strict" // replay a JSON request followed by an unsolicited SSE body
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				if n != 1 || body["stream"] != false {
					t.Error("resend or numeric default")
				}
				g.usage[0]["actual_cost"] = .019328
				out.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(out, `data: {"type":"response.output_text.delta","delta":"private-answer","response_id":"private-id"}`+"\n\n")
				switch mode {
				case "event":
					fmt.Fprint(out, `data: {"type":"error","error":{"message":"private-err"}}`+"\n\n")
				case "conflict":
					fmt.Fprint(out, `data: {"type":"response.completed","response":{"status":"completed","id":"other"}}`+"\n\n")
				}
			}
			h, e := testRound(t.Context(), b, w, in)
			if e == nil || len(h) != 1 || g.infer != 1 || g.issued != 1 || g.deleted != 1 || g.store.pending() || g.temp != nil || g.off[1] || g.off[2] {
				t.Fatal("recovery/no resend", e)
			}
			r := h[0]
			q := r.Steps[0]
			v := r.NativeCheck
			if q.HTTP != 200 || q.Format != "SSE" || q.Requested != "JSON" || q.Subcode != map[string]string{"event": "SSE_EVENT_ERROR", "eof": "SSE_NO_TERMINAL", "conflict": "SSE_RESPONSE_ID"}[mode] || q.EOF != (mode == "eof") || q.Disconnect || r.Bank.Samples != 0 || r.Bank.Candidate != "" || r.Dimensions.AccountVerified || r.Dimensions.Identity != nil || r.Account != "" || v.State != "complete" || v.Passed != 1 || r.Requests != 1 || r.CostReports != 1 || r.Cost != .019328 || r.Recovery != "已撤权并恢复" || q.Attribution != "精确匹配用量" {
				t.Fatal(q, v, r.Cost, r.Recovery)
			}
			saved, err := os.ReadFile(b.path)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"private-answer", "private-id", "private-err", "tx-1", mockJWT, mockAdmin} {
				if strings.Contains(b.script()+string(saved), secret) {
					t.Fatal("private history data")
				}
			}
			t.Logf("HTTP %d %s -> %s %s; samples %d/3; matched %d/%d $%.6f; %s", q.HTTP, q.Requested, q.Format, q.Subcode, r.Bank.Samples, v.Passed, r.Requests, r.Cost, r.Recovery)
		})
	}
}

func TestStreamLaterFailureKeepsFingerprint(t *testing.T) {
	path := os.Getenv("QUOTAPORT_TEST_MODELTRACE")
	if path == "" {
		t.Skip("offline parity packets")
	}
	var fixtures []struct {
		ID        string
		Sequences [][]int
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &fixtures) != nil || len(fixtures) != 23 || fixtures[12].ID != mockModel {
		t.Fatal("parity")
	}
	for _, mime := range []bool{false, true} {
		t.Run(fmt.Sprint(mime), func(t *testing.T) {
			g, b, w, in := deadlineWindow(t)
			in.Format = "json"
			in.Native = nativeOptions{Mode: "full", Rounds: 1, Full: true, Budget: 8}
			in.Window.Limit = 8
			g.nativeReply = func(out http.ResponseWriter, body Fields, n int) {
				if body["stream"] != (n == 8) {
					t.Errorf("wrong stream %d", n)
				}
				if n == 8 {
					if mime {
						json.NewEncoder(out).Encode(mockResponse("TIDE", 10))
					} else {
						out.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(out, strings.NewReplacer("TI", "FA", "DE", "IL").Replace(mockStream()))
					}
					return
				}
				answer := simulatedAnswer(body.str("input"))
				if n <= 3 {
					v, _ := json.Marshal(fixtures[12].Sequences[n-1])
					answer = string(v)
				}
				msg := mockResponse(answer, 10)
				if n == 7 {
					msg["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private", "arguments": `{"color":"teal"}`}}
				}
				json.NewEncoder(out).Encode(msg)
			}
			h, e := testRound(t.Context(), b, w, in)
			if e == nil || len(h) != 1 || g.infer != 8 || g.deleted != 1 || g.store.pending() {
				t.Fatal("window", e, g.infer)
			}
			r := h[0]
			d := r.Dimensions
			want := "TIDE_ANSWER"
			if mime {
				want = "TIDE_MIME"
			}
			if r.Steps[7].Subcode != want || r.Bank.Candidate != mockModel || len(r.Bank.Top) != 5 || d.Identity == nil || !d.FingerprintOnly || d.AccountVerified || r.Account != "" || d.Reasoning == nil || r.NativeCheck.Passed != 8 || r.Stream != "未通过" {
				t.Fatal(want, r.Steps[7], r.Bank.Verdict, d)
			}
		})
	}
}

func streamReply(w http.ResponseWriter, proto, kind, text string, stream bool) {
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	event := func(v Fields) { raw, _ := json.Marshal(v); fmt.Fprintf(w, "data: %s\n\n", raw) }
	const args = `{"color":"teal"}`
	if proto == "responses" {
		msg := mockResponse(text, 10)
		if kind == "tool" {
			msg["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private-call", "arguments": args}}
		}
		if stream {
			if kind == "tool" {
				event(Fields{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": args})
			} else {
				event(Fields{"type": "response.output_text.delta", "delta": text})
			}
			event(Fields{"type": "response.completed", "response": msg})
			return
		}
		json.NewEncoder(w).Encode(msg)
		return
	}
	finish := "stop"
	message := Fields{"content": text}
	if kind == "tool" {
		finish = "tool_calls"
		message = Fields{"tool_calls": []Fields{{"index": 0, "type": "function", "id": "private", "function": Fields{"name": "record_color", "arguments": args}}}}
	}
	u := Fields{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}
	if stream {
		event(Fields{"choices": []Fields{{"delta": Fields{"role": "assistant"}}}})
		event(Fields{"choices": []Fields{{"delta": message, "finish_reason": finish}}, "usage": u})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": message, "finish_reason": finish}}, "usage": u})
}

func TestStreamFormatMatrix(t *testing.T) {
	for _, proto := range []string{"chat", "responses"} {
		for _, mode := range []string{"auto", "json", "sse"} {
			t.Run(proto+"/"+mode, func(t *testing.T) {
				kinds := []string{"bank", "style", "ability", "tool", "stream", "art"}
				want := func(kind string) bool {
					return kind == "stream" || mode == "sse" || (kind == "art" || proto == "responses" && kind == "bank") && mode == "auto"
				}
				var n atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
					i := int(n.Add(1)) - 1
					if i >= len(kinds) {
						t.Error("resend")
						out.WriteHeader(400)
						return
					}
					kind := kinds[i]
					var body Fields
					if json.NewDecoder(req.Body).Decode(&body) != nil || body["stream"] != want(kind) || req.Header.Get("Accept") != acceptFormat(want(kind)) || req.URL.Path != map[string]string{"chat": "/v1/chat/completions", "responses": "/v1/responses"}[proto] || (body["tools"] != nil) != (kind == "tool") || (body["stream_options"] != nil) != (proto == "chat" && want(kind)) {
						t.Errorf("%s wire mismatch", kind)
					}
					streamReply(out, proto, kind, "TIDE", want(kind))
				}))
				defer srv.Close()
				p := probeInput{Protocol: proto, Format: mode, Endpoint: srv.URL, NoAuth: true, Confirm: true, PlainHTTP: true, Builtin: true, Model: mockModel}
				var r modelReport
				for _, kind := range kinds {
					r.Steps = append(r.Steps, probeStep{Kind: kind})
					_, _, e := probeCall(t.Context(), probeClient(), p, kind, "question", &r)
					if e != nil || r.step().Format != p.requestFormat(kind) {
						t.Fatal(kind, e, r.step())
					}
				}
				if n.Load() != int32(len(kinds)) || r.Metered != len(kinds) {
					t.Fatal("direct count")
				}
				for _, cpa := range []bool{true, false} {
					g, b, w, in := newMockWindow(t, cpa)
					in.Protocol = proto
					in.Format = mode
					in.Window.Engine = "native"
					in.Window.Limit = 8
					in.Native = nativeOptions{Mode: "full", Rounds: 1, Full: true, Budget: 8}
					g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
						kind := "ability"
						prompt := body.str("input")
						if proto == "chat" {
							prompt = body["messages"].([]any)[0].(map[string]any)["content"].(string)
						}
						text := simulatedAnswer(prompt)
						switch {
						case i <= 3:
							kind = "bank"
							text = accountBankText(i)
						case i == 7:
							kind = "tool"
						case i == 8:
							kind = "stream"
							text = "TIDE"
						}
						if body["stream"] != want(kind) || i > 8 {
							t.Errorf("relay resend/mode %d %s", i, kind)
						}
						streamReply(out, proto, kind, text, want(kind))
					}
					if e := b.validateWindow(in, w); e != nil {
						t.Fatal(e)
					}
					reports, e := testRound(t.Context(), b, w, in)
					if e != nil || g.infer != 8 || len(reports) != 1 || !reports[0].coherent() || reports[0].Dimensions.AccountVerified != (reports[0].Bank.Candidate != "") || reports[0].Dimensions.Reasoning == nil || g.store.pending() || g.off[1] || g.off[2] || g.temp != nil || !cpa && g.deleted != 1 {
						t.Fatal(cpa, e, g.infer)
					}
					for _, q := range reports[0].Steps {
						if q.Format != p.requestFormat(q.Kind) || q.Format != q.Requested || q.Problem != "" {
							t.Fatal(q)
						}
					}
				}
			})
		}
	}
	if (probeInput{Format: "json", Codex: true}).nativeValid(true) || (probeInput{Format: "bad"}).nativeValid(true) || (probeInput{Format: "sse"}).nativeValid(false) {
		t.Error("invalid selection allowed")
	}
}
