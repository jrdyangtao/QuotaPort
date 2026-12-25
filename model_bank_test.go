package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBankCatalogAndRejections(t *testing.T) {
	c, err := catalog()
	if err != nil || !slices.Contains(c.IDs, "gpt-6.3-astra") || len(c.IDs) != 23 {
		t.Fatal(c, err)
	}
	for _, sample := range []string{"[]", "[1,2,3]", `["355"]`, "[" + strings.Repeat("17,", 217) + "17]", "[" + strings.Repeat("17,", 217) + "356]"} {
		if bankSample(sample, 218) != nil {
			t.Fatal("invalid sample accepted")
		}
	}
	d := bankDecision{}
	scores := []bankScore{{Accepted: "a", Probability: .8, Unknown: .05}, {Accepted: "b"}, {}, {}}
	d.decide("a", scores)
	if d.Candidate != "" || !strings.Contains(d.Verdict, "冲突") {
		t.Fatal(d)
	}
	scores[1].Accepted = ""
	scores[0].Probability = .51
	d.decide("a", scores)
	if d.Candidate != "" || !strings.Contains(d.Verdict, "低置信度") {
		t.Fatal(d)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	// Deliberately out-of-distribution negative control, not a model fixture.
	rng := rand.New(rand.NewPCG(123, 456))
	var seqs [][]int
	for _, q := range c.Questions {
		v := make([]int, q.Count)
		for i := range v {
			v[i] = 1 + rng.IntN(355)
		}
		seqs = append(seqs, v)
	}
	actual, err := scoreBank(seqs)
	if err != nil {
		t.Fatal(err)
	}
	d.decide(c.IDs[0], actual)
	if d.Candidate != "" {
		t.Fatal("unknown sample accepted", d)
	}
}

func TestBankUnknownOrInvalidNoRetry(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(mockResponse("private sample not a list", 10))
	}))
	defer srv.Close()
	p := probeInput{PlainHTTP: true, NoAuth: true, Model: "not-in-the-bank", Protocol: "responses", Confirm: true, Builtin: true, Endpoint: srv.URL}
	if _, err := runProbe(context.Background(), p, func(int) {}); err == nil || !strings.Contains(err.Error(), "未收录") || calls.Load() != 0 {
		t.Fatal("unsupported model was billed")
	}
	p.Model = "gpt-6.3-astra"
	p.Enroll = true
	if _, err := runProbe(context.Background(), p, func(int) {}); err == nil || calls.Load() != 0 {
		t.Fatal("mixed modes")
	}
	p.Enroll = false
	r, err := runProbe(context.Background(), p, func(int) {})
	if err != nil || calls.Load() != 1 || r.Bank == nil || r.Bank.Candidate != "" || !strings.Contains(r.Bank.Verdict, "拒判") || r.issue() {
		t.Fatal(r, err)
	}
}

// Optional upstream oracle. Its real reference outputs are never committed or
// embedded. scripts/modeltrace_parity.mjs reads a pinned, local checkout only.
func TestBankUpstreamParityAndFirstUse(t *testing.T) {
	path := os.Getenv("QUOTAPORT_TEST_MODELTRACE")
	if path == "" || runtime.GOOS != "darwin" {
		t.Skip("requires local ModelTrace parity file and JavaScriptCore")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID        string
		Sequences [][]int
		Scores    []bankScore
	}
	c, err := catalog()
	if err != nil || json.Unmarshal(raw, &cases) != nil || len(cases) != len(c.IDs) {
		t.Fatal("reference file")
	}
	var maxDiff float64
	for i, tc := range cases {
		scores, err := scoreBank(tc.Sequences)
		if err != nil || len(tc.Scores) != 4 || tc.ID != c.IDs[i] {
			t.Fatal(tc.ID, err)
		}
		for j, a := range scores {
			want := tc.Scores[j]
			diff := max(math.Abs(a.Probability-want.Probability), math.Abs(a.Unknown-want.Unknown), math.Abs(a.Runner-want.Runner))
			maxDiff = max(maxDiff, diff)
			if a.Accepted != want.Accepted || diff > 1e-10 {
				t.Fatalf("%s #%d: %+v vs %+v", tc.ID, j, a, want)
			}
		}
		if tc.ID != "gpt-6.3-astra" {
			continue
		}
		for _, proto := range []string{"chat", "responses"} {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				n := int(calls.Add(1)) - 1
				var in struct {
					Input    string
					Messages []struct{ Content string }
					Max      int `json:"max_output_tokens"`
					Chat     int `json:"max_completion_tokens"`
				}
				if json.NewDecoder(q.Body).Decode(&in) != nil || n >= 3 {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				answer, _ := json.Marshal(tc.Sequences[n])
				prompt := c.Questions[n].Prompt
				if proto == "responses" {
					if in.Input != prompt || in.Max != bankOutputLimit || len(in.Messages) != 0 {
						t.Error("wrong Responses challenge")
					}
					out := mockResponse(string(answer), 100)
					out["usage"] = Fields{"input_tokens": 100, "output_tokens": 540, "total_tokens": 640}
					json.NewEncoder(w).Encode(out)
				} else {
					if len(in.Messages) != 1 || in.Messages[0].Content != prompt || in.Chat != bankOutputLimit || in.Input != "" {
						t.Error("wrong Chat challenge")
					}
					json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": Fields{"content": string(answer)}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 100, "completion_tokens": 540, "total_tokens": 640}})
				}
			}))
			dir := t.TempDir()
			b := openModelBook(dir)
			p := probeInput{PlainHTTP: true, Endpoint: srv.URL, Protocol: proto, Model: tc.ID, Secret: "private-fixture", Builtin: true, Confirm: true}
			b.handle("probeStart", p)
			for b.cancel != nil {
				b.receive(<-b.events)
			}
			srv.Close()
			h := openModelBook(dir).history
			if calls.Load() != 3 || len(h) != 1 || h[0].Bank == nil || h[0].Bank.Candidate != tc.ID || h[0].Reference || h[0].Baseline != 0 || h[0].Output != 1620 || h[0].issue() {
				t.Fatal(proto, h, b.message)
			}
			sample, _ := json.Marshal(tc.Sequences[0])
			data, _ := os.ReadFile(b.path)
			for _, private := range []string{srv.URL, p.Secret, string(sample[:30]), c.Questions[0].Prompt, "private-response-id"} {
				if strings.Contains(b.script()+string(data), private) {
					t.Fatal("leaked sample or metadata")
				}
			}
			t.Logf("%s first-use %s p=%.12f", proto, h[0].Bank.Candidate, h[0].Bank.Probability)
		}
	}
	t.Log(fmt.Sprintf("%d upstream packets, %d strict decisions, max absolute error %.3g", len(cases), 4*len(cases), maxDiff))
}
