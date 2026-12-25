package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func simulatedAnswer(prompt string) string {
	nums := regexp.MustCompile(`[0-9]+`).FindAllString(prompt, -1)
	n := func(i int) int { v, _ := strconv.Atoi(nums[i]); return v }
	switch {
	case strings.HasPrefix(prompt, "Choose"):
		return "[" + strings.Repeat("17,", 47) + "17]"
	case strings.HasPrefix(prompt, "Pick"):
		return "ABABABABABAB"
	case strings.HasPrefix(prompt, "Compute"):
		return strconv.Itoa((n(0)*n(1) + n(2)) % 97)
	case strings.HasPrefix(prompt, "Directed"):
		return strconv.Itoa(min(n(0)+n(1), n(2)+n(3), n(0)+n(4)+n(3)))
	case strings.HasPrefix(prompt, "Four"):
		edges := regexp.MustCompile(`([ABCD]) finishes before ([ABCD])`).FindAllStringSubmatch(prompt, -1)
		return edges[1][1] + edges[1][2] + edges[0][1] + edges[0][2]
	}
	return "OK"
}
func TestModelProbePrivateEndToEnd(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct{ Role, Content string }
			Model    string
			Stream   bool
			Tools    []any
		}
		if json.Unmarshal(raw, &req) != nil || len(req.Messages) != 1 || req.Messages[0].Role != "user" || req.Model != "test-model" || strings.Contains(string(raw), "private") || r.Header.Get("Authorization") != "Bearer private-fixture" || r.URL.Path != "/v1/chat/completions" {
			t.Error("unexpected payload")
			w.WriteHeader(400)
			return
		}
		prompt := req.Messages[0].Content
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"TI"}}]}

data: {"choices":[{"delta":{"content":"DE"},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}

data: [DONE]

`)
			return
		}
		m := Fields{"content": simulatedAnswer(prompt)}
		finish := "stop"
		size := 10
		cached := 0
		if len(req.Tools) > 0 {
			finish = "tool_calls"
			m = Fields{"tool_calls": []Fields{{"id": "test", "type": "function", "function": Fields{"name": "record_color", "arguments": `{"color":"teal"}`}}}}
		}
		if strings.Contains(prompt, tokenWords[1]) {
			size = 60
		}
		if strings.Contains(prompt, tokenWords[2]) {
			size = 30
		}
		if strings.Contains(prompt, "amber bay") {
			size = 1800
			cached = 1024
		}
		json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": m, "finish_reason": finish}}, "usage": Fields{"prompt_tokens": size, "completion_tokens": 1, "total_tokens": size + 1, "prompt_tokens_details": Fields{"cached_tokens": cached}}, "model": "private-response", "id": "private-metadata"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	b := openModelBook(dir)
	p := probeInput{PlainHTTP: true, Endpoint: srv.URL + "/v1/chat/completions", Secret: "private-fixture", Model: "test-model"}
	b.handle("probeStart", p)
	if b.cancel != nil || calls.Load() != 0 {
		t.Fatal("unconfirmed call")
	}
	p.Confirm = true
	for i := 0; i < 4; i++ {
		p.Enroll = i < 3
		b.handle("probeStart", p)
		b.handle("probeStart", p)
		for b.cancel != nil {
			select {
			case e := <-b.events:
				b.receive(e)
			case <-time.After(3 * time.Second):
				t.Fatal("probe timed out")
			}
		}
		if len(b.history) != i+1 {
			t.Fatalf("history %d: %s", i, b.message)
		}
		r := b.history[i]
		if !r.complete() || r.Tool != "通过" || r.Stream != "通过" || r.Cached != 2048 || r.Passed != 3 || r.Reference != p.Enroll || r.Requests != 12 || r.Features.Delta != [2]int{50, 20} {
			t.Fatalf("incorrect report: %+v", r)
		}
		if i < 3 && r.Identity != unknown || i == 3 && (r.Identity != similar || r.Ability != similar) {
			t.Fatal("unsupported conclusion", r)
		}
	}
	if calls.Load() != 48 {
		t.Fatal("unexpected retry")
	}
	raw, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"private", srv.URL, "amber bay", "record_color", "ABABABAB"} {
		if strings.Contains(string(raw)+b.script(), v) {
			t.Fatal("leaked sensitive field")
		}
	}
	b = openModelBook(dir)
	if len(b.history) != 4 {
		t.Fatal("restart")
	}
	if _, err := os.Stat(filepath.Join(dir, "Usage")); !os.IsNotExist(err) {
		t.Fatal("ordinary ledger polluted")
	}
	b.handle("probeClear", probeInput{Confirm: true})
	if len(openModelBook(dir).history) != 0 {
		t.Fatal("history not cleared")
	}
}
func TestModelCrossChecks(t *testing.T) {
	base := modelReport{Channel: "a", Model: "m", Requests: 12, Metered: 12, Passed: 3, Answered: 3, Reference: true, Features: fingerprint{Numeric: true, Behavior: true, Tokenizer: true, Delta: [2]int{31, 29}, Histogram: [10]int{48}}}
	var refs []modelReport
	for i := range 3 {
		base.At = int64(i)
		refs = append(refs, base)
	}
	r := base
	r.Reference = false
	r.Features.Histogram = [10]int{0, 0, 0, 0, 48}
	r.Features.Choices = 4095
	r.evaluate(refs, false)
	if r.Numbers != changedSignal || r.Behavior != changedSignal || r.Identity != unknown {
		t.Fatal("correlated votes", r)
	}
	r.Features.Delta = [2]int{28, 11}
	r.Passed = 1
	r.evaluate(refs, false)
	if r.Identity != "身份疑点" || r.Ability != "能力下降迹象" || r.ReviewIdentity {
		t.Fatal(r)
	}
	r.evaluate(append(refs, r), false)
	if !r.ReviewIdentity || !r.ReviewAbility {
		t.Fatal("review missing")
	}
	r.Channel = "b"
	r.evaluate(refs, false)
	if r.Identity != unknown || r.Ability != unknown {
		t.Fatal("cross-channel inference")
	}
	r.Channel = "a"
	r.Fault = "HTTP 503"
	r.evaluate(refs, false)
	if r.Identity != unknown || r.Ability != unknown {
		t.Fatal("transport failure attributed to model")
	}
	r.Fault = ""
	r.Answered = 2
	r.evaluate(refs, false)
	if r.Identity != unknown || r.Ability != unknown {
		t.Fatal("insufficient answers")
	}
}
func TestModelRejectUnsafeEndpointAndFaults(t *testing.T) {
	for _, endpoint := range []string{"https://user:pass@example.com/v1/chat/completions", "https://example.com/v1/chat/completions?key=x", "http://example.org/v1/chat/completions", "https://example.org/admin", "file:///v1/chat/completions"} {
		if (probeInput{NoAuth: true, Confirm: true, Endpoint: endpoint, Model: "m"}).valid() {
			t.Fatal(endpoint)
		}
	}
	var leaks atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaks.Add(1) }))
	defer other.Close()
	for _, code := range []int{200, 307, 429} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", other.URL)
			w.WriteHeader(code)
			fmt.Fprint(w, `{"error":"private error"}`)
		}))
		p := probeInput{PlainHTTP: true, NoAuth: true, Model: "test", Endpoint: s.URL + "/v1/chat/completions", Confirm: true}
		r, err := runProbe(context.Background(), p, func(int) {})
		s.Close()
		if err != nil || r.Fault == "" || strings.Contains(r.Fault, "private") || r.Requests != 1 || leaks.Load() != 0 {
			t.Fatal("unsafe fault handling", r)
		}
	}
	if _, ok := readStream([]byte("data: [DONE]\n")); ok {
		t.Fatal("empty stream")
	}
	if (&probeUsage{Input: 3, Output: 2, Total: 11}).valid() || validTool(probeMessage{}) {
		t.Fatal("invalid API evidence accepted")
	}
}
func TestModelCancelAndTimeout(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		started := make(chan bool, 1)
		stop := make(chan bool)
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { started <- true; <-stop }))
		duration := time.Second
		if deadline {
			duration = 150 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), duration)
		result := make(chan modelReport, 1)
		go func() {
			r, _ := runProbe(ctx, probeInput{PlainHTTP: true, NoAuth: true, Model: "m", Endpoint: s.URL + "/chat/completions", Confirm: true}, func(int) {})
			result <- r
		}()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("missing request")
		}
		if !deadline {
			cancel()
		}
		r := <-result
		cancel()
		close(stop)
		s.Close()
		if r.Requests != 1 || deadline && r.Fault != "检测超时" || !deadline && r.Fault != "已取消" {
			t.Fatal(r)
		}
	}
}

func TestModelVocabulary(t *testing.T) {
	if bpeCount("abcd", map[string]int{"ab": 3, "bc": 1, "cd": 2, "abc": 4}) != 2 {
		t.Fatal("merge priority")
	}
	path := filepath.Join(t.TempDir(), "bad.tiktoken")
	fixtureFile(t, path, "YQ== 0\n")
	if _, _, err := loadVocabulary(path); err == nil {
		t.Fatal("unverified vocabulary")
	}
	if dir := os.Getenv("QUOTAPORT_TEST_VOCABS"); dir != "" {
		for _, n := range []string{"cl100k_base", "o200k_base"} {
			name, delta, err := loadVocabulary(filepath.Join(dir, n+".tiktoken"))
			if err != nil || name != n || delta[0] <= 0 || delta[1] <= 0 {
				t.Fatal(name, delta, err)
			}
			t.Log(name, delta)
		}
	}
}

func TestModelInsufficientEvidenceAndPrivacy(t *testing.T) {
	var f fingerprint
	f.numbers("[" + strings.Repeat("null,", 47) + "null]")
	f.choices("ABAB")
	if f.Numeric || f.Behavior {
		t.Fatal("accepted invalid fingerprint")
	}
	dir := t.TempDir()
	book := openModelBook(dir)
	if book.issues(time.Now()) != 0 || book.cancel != nil {
		t.Fatal("background probe")
	}
	for _, tc := range []struct {
		kind, body string
		fault      bool
	}{
		{"tool", `{"choices":[{"message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"record_color","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, true},
		{"numbers", `{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3,"prompt_tokens_details":{"cached_tokens":8}}}`, true},
		{"numbers", `{"choices":[{"message":{"content":"OK"},"finish_reason":"stop"}]}`, false},
		{"stream", "data: {\"choices\":[{\"delta\":{\"content\":\"TIDE\"}}]}\n\n", true},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
		var r modelReport
		_, _, err := probeCall(context.Background(), s.Client(), probeInput{Endpoint: s.URL, Model: "example"}, tc.kind, "synthetic", &r)
		s.Close()
		if (err != nil) != tc.fault || r.Metered != 0 || r.Input != 0 {
			t.Fatal("bad integrity check", tc.kind, r)
		}
	}
	fixtureFile(t, book.path, "not valid history")
	bad := openModelBook(dir)
	if !bad.blocked {
		t.Fatal("corrupt history not isolated")
	}
	bad.handle("probeClear", probeInput{Confirm: true})
	if bad.blocked || openModelBook(dir).blocked {
		t.Fatal("history recovery failed")
	}
}
