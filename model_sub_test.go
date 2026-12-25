package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func dedicatedInput(marks []string) probeInput {
	p := probeInput{Dedicated: true, Confirm: true, Site: "demo", Protocol: responsesProtocol, PlainHTTP: true, Model: "custom"}
	for i, m := range marks {
		p.SubTargets = append(p.SubTargets, subTarget{Mark: m, Secret: fmt.Sprintf("fake-inference-%d", i+1), GroupID: int64(764501 + i), KeyID: int64(984801 + i)})
	}
	return p
}

func TestSubDedicatedPlan(t *testing.T) {
	b, marks := fixtureBook(t, "http://127.0.0.1:8080/p", "sub", "")
	for i, change := range []func(*probeInput){
		func(p *probeInput) { p.Dedicated = false }, func(p *probeInput) { p.SubTargets = nil }, func(p *probeInput) { p.SubTargets = []subTarget{} },
		func(p *probeInput) { p.Site = "" }, func(p *probeInput) { p.PlainHTTP = false }, func(p *probeInput) { p.Protocol = "" }, func(p *probeInput) { p.Confirm = false },
		func(p *probeInput) { p.NoAuth = true }, func(p *probeInput) { p.Secret = "ordinary" }, func(p *probeInput) { p.Endpoint = "http://127.0.0.1:8080/p" },
		func(p *probeInput) { p.Codex = true }, func(p *probeInput) { p.SelfTest = true }, func(p *probeInput) { p.Accounts = marks }, func(p *probeInput) { p.Routes = []probeRoute{{Mark: marks[0]}} },
		func(p *probeInput) { p.SubTargets[1].GroupID = 0 }, func(p *probeInput) { p.SubTargets[1].KeyID = 1 << 53 }, func(p *probeInput) { p.SubTargets[1].Secret = "" },
		func(p *probeInput) { p.SubTargets[1].Secret = "fake-management" }, func(p *probeInput) { p.SubTargets[1].Mark = marks[0] }, func(p *probeInput) { p.SubTargets[1].Mark = "foreign" },
		func(p *probeInput) { p.SubTargets[1].Secret = p.SubTargets[0].Secret }, func(p *probeInput) { p.SubTargets[1].GroupID = p.SubTargets[0].GroupID }, func(p *probeInput) { p.SubTargets[1].KeyID = p.SubTargets[0].KeyID },
	} {
		p := dedicatedInput(marks)
		change(&p)
		if _, err := b.sites().plan(p); err == nil {
			t.Fatal("accepted unsafe binding", i)
		}
	}
	b, marks = fixtureBook(t, "http://127.0.0.1:8080/p", "cpa", "v8")
	if _, err := b.sites().plan(dedicatedInput(marks)); err == nil {
		t.Fatal("cross-platform")
	}
}

// Synthetic gateway with disjoint inference/admin credentials. It never
// receives a caller-defined request ID, a group selector or a key in the URL.
type dedicatedGateway struct {
	t                                 *testing.T
	fault                             string
	posts, reads, preflights, account atomic.Int32
	bank                              bool
	proto                             string
}

func (g *dedicatedGateway) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(q.URL.String(), "fake-") || q.Header.Get("X-Client-Request-ID") != "" {
		g.t.Error("credential or generated ID leaked")
	}
	if strings.HasPrefix(q.URL.Path, "/prefix/api/v1/admin/") {
		if q.Method != "GET" || q.Header.Get("X-API-Key") != "fake-management" || q.Header.Get("Authorization") != "" {
			g.t.Error("management crossover")
		}
		switch q.URL.Path {
		case "/prefix/api/v1/admin/groups", "/prefix/api/v1/admin/accounts":
			g.list(w, q)
		case "/prefix/api/v1/admin/usage":
			g.usage(w, q)
		default:
			g.t.Error("unapproved management route")
			w.WriteHeader(404)
		}
		return
	}
	account := int32(1)
	if q.Header.Get("Authorization") == "Bearer fake-inference-2" {
		account = 2
	}
	g.account.Store(account)
	if q.Method != "POST" || q.URL.Path != "/prefix"+g.endpoint() || q.URL.RawQuery != "" || q.Header.Get("X-API-Key") != "" || q.Header.Get("Authorization") != fmt.Sprintf("Bearer fake-inference-%d", account) {
		g.t.Error("wrong inference route or credentials")
	}
	n := int(g.posts.Add(1))
	id := fmt.Sprintf("server-dedicated-%d", n)
	if g.fault == "replay" {
		id = "server-dedicated-1"
	}
	if g.fault != "no-header" {
		w.Header().Set("X-Client-Request-ID", id)
	}
	if g.fault == "duplicate-header" {
		w.Header().Add("X-Client-Request-ID", id)
	}
	if g.fault == "http" {
		w.WriteHeader(401)
		fmt.Fprint(w, "mock-sensitive")
		return
	}
	var req Fields
	if json.NewDecoder(q.Body).Decode(&req) != nil || req["account_id"] != nil || req["group_id"] != nil || req["api_key_id"] != nil {
		g.t.Error("invalid inference body")
	}
	if g.bank {
		answer := accountBankText(n)
		if g.proto == chatProtocol {
			if req["messages"] == nil {
				g.t.Error("missing Chat prompt")
			}
			json.NewEncoder(w).Encode(Fields{"choices": []Fields{{"message": Fields{"content": answer}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}})
		} else {
			json.NewEncoder(w).Encode(mockResponse(answer, 10))
		}
		return
	}
	if req["stream"] == true {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, mockStream())
		return
	}
	size := 10
	prompt := req.str("input")
	if prompt == "" || prompt == "hi" {
		g.t.Error("no custom question")
	}
	if strings.Contains(prompt, tokenWords[1]) {
		size = 70
	}
	if strings.Contains(prompt, tokenWords[2]) {
		size = 35
	}
	reply := mockResponse(simulatedAnswer(prompt), size)
	if req["tools"] != nil {
		reply["output"] = []Fields{{"type": "function_call", "name": "record_color", "call_id": "private", "arguments": `{"color":"teal"}`}}
	}
	json.NewEncoder(w).Encode(reply)
}
func (g *dedicatedGateway) endpoint() string {
	if g.proto == chatProtocol {
		return "/v1/chat/completions"
	}
	return "/v1/responses"
}
func (g *dedicatedGateway) list(w http.ResponseWriter, q *http.Request) {
	g.preflights.Add(1)
	groups := strings.HasSuffix(q.URL.Path, "/groups")
	v := q.URL.Query()
	if v.Get("page_size") != "100" || (!groups && (v.Get("lite") != "1" || v.Get("type") != "oauth" || v.Get("platform") != "openai")) {
		g.t.Error("not lite / pagination")
	}
	if g.fault == "denied" {
		w.WriteHeader(403)
		fmt.Fprint(w, "mock-sensitive")
		return
	}
	if g.fault == "redirect" {
		http.Redirect(w, q, "/forbidden", 307)
		return
	}
	if g.fault == "duplicate-json" {
		fmt.Fprint(w, `{"code":1,"code":0,"data":{"page":1,"pages":1,"total":1,"items":[{"id":764501}]}}`)
		return
	}
	page := 1
	if v.Get("page") == "2" {
		page = 2
	}
	id := page
	if g.fault == "duplicate-page" {
		id = 1
	}
	row := Fields{"id": id, "name": fmt.Sprintf("private-%d", id), "status": "active", "platform": "openai", "type": "oauth", "schedulable": true, "group_ids": []int{764500 + id}}
	if groups {
		row = Fields{"id": 764500 + id, "platform": "openai", "status": "active", "model_routing_enabled": false, "fallback_group_id": nil, "fallback_group_id_on_invalid_request": nil, "account_count": 1}
		switch g.fault {
		case "multiple":
			row["account_count"] = 2
		case "no-count":
			delete(row, "account_count")
		case "fallback":
			row["fallback_group_id"] = 9
		case "invalid-fallback":
			row["fallback_group_id_on_invalid_request"] = 42
		case "unknown-fallback":
			delete(row, "fallback_group_id")
		case "routing":
			row["model_routing_enabled"] = true
		case "wrong-member":
			row["account_groups"] = []Fields{{"account_id": 2, "group_id": 764501}}
		case "disabled":
			row["status"] = "inactive"
		}
	} else {
		switch g.fault {
		case "paused":
			row["schedulable"] = false
		case "changed":
			row["name"] = "swapped"
		case "missing-member":
			delete(row, "group_ids")
		case "other-member":
			row["group_ids"] = []int{764501}
		}
	}
	json.NewEncoder(w).Encode(Fields{"code": 0, "data": Fields{"page": page, "pages": 2, "total": 2, "items": []Fields{row}}})
}
func (g *dedicatedGateway) usage(w http.ResponseWriter, q *http.Request) {
	n := int(g.posts.Load())
	k := g.reads.Add(1)
	v := q.URL.Query()
	id := fmt.Sprintf("client:server-dedicated-%d", n)
	if len(v) != 4 || v.Get("request_id") != id || v.Get("exact_total") != "true" || v.Get("page_size") != "2" || v.Get("page") != "1" {
		g.t.Error("not an exact unscoped query")
	}
	a := int(g.account.Load())
	model := "custom"
	if g.bank {
		model = "gpt-6.3-astra"
	}
	r := Fields{"request_id": id, "group_id": 764500 + a, "api_key_id": 984800 + a, "model": model, "inbound_endpoint": g.endpoint(), "account_id": a, "actual_cost": 0.125, "upstream_request_id": "mock-sensitive"}
	switch g.fault {
	case "wrong-key":
		r["api_key_id"] = 2
	case "no-key":
		delete(r, "api_key_id")
	case "wrong-group":
		r["group_id"] = 22
	case "no-group":
		delete(r, "group_id")
	case "wrong-id":
		r["request_id"] = "client:other"
	case "wrong-account":
		r["account_id"] = 2
	case "no-account":
		delete(r, "account_id")
	case "mixed":
		if n == 9 {
			r["account_id"] = 2
		}
	case "no-model":
		delete(r, "model")
	case "wrong-model":
		r["model"] = "other"
	case "no-endpoint":
		delete(r, "inbound_endpoint")
	case "wrong-protocol":
		r["inbound_endpoint"] = "/v1/chat/completions"
	case "model-switch":
		if n == 2 {
			r["upstream_model"] = "other"
		}
	case "model-mismatch":
		r["upstream_model_mismatch"] = true
	case "usage-denied":
		w.WriteHeader(403)
		fmt.Fprint(w, "mock-sensitive")
		return
	}
	items := []Fields{r}
	if g.fault == "duplicate" {
		items = append(items, r)
	}
	if g.fault == "missing" || g.fault == "async" && k == 1 {
		items = []Fields{}
	}
	json.NewEncoder(w).Encode(Fields{"code": 0, "data": Fields{"page": 1, "pages": 1, "total": len(items), "items": items}})
}

func TestSubDedicatedRefusals(t *testing.T) {
	for _, fault := range []string{"multiple", "no-count", "fallback", "invalid-fallback", "unknown-fallback", "routing", "wrong-member", "disabled", "paused", "changed", "missing-member", "other-member", "denied", "redirect", "duplicate-page", "duplicate-json"} {
		t.Run(fault, func(t *testing.T) {
			g := &dedicatedGateway{t: t, fault: fault}
			srv := httptest.NewServer(g)
			defer srv.Close()
			b, m := fixtureBook(t, srv.URL+"/prefix", "sub", "")
			b.handle("probeStart", dedicatedInput(m))
			drainProbes(t, b)
			if g.posts.Load() != 0 || g.preflights.Load() == 0 || len(b.history) != 0 || b.message == "" {
				t.Fatal("unsafe preflight", b.message)
			}
		})
	}
	for _, fault := range []string{"wrong-key", "no-key", "wrong-group", "no-group", "wrong-id", "wrong-account", "no-account", "no-model", "wrong-model", "no-endpoint", "wrong-protocol", "model-switch", "model-mismatch", "mixed", "duplicate", "replay", "no-header", "duplicate-header", "missing", "usage-denied", "http"} {
		t.Run(fault, func(t *testing.T) {
			g := &dedicatedGateway{t: t, fault: fault}
			srv := httptest.NewServer(g)
			defer srv.Close()
			b, m := fixtureBook(t, srv.URL+"/prefix", "sub", "")
			p := dedicatedInput(m)
			p.Enroll = true
			b.handle("probeStart", p)
			drainProbes(t, b)
			want := int32(1)
			if fault == "mixed" {
				want = 9
			}
			if fault == "model-switch" || fault == "replay" {
				want = 2
			}
			if g.posts.Load() != want || len(b.history) != 1 || fault == "missing" && g.reads.Load() != 5 {
				t.Fatal("retry/fallback", g.posts.Load(), b.message)
			}
			r := b.history[0]
			if r.Binding != "dedicated" || r.Target != m[0] || r.Account != "" || r.Fault == "" || r.Reference || r.Passed != 0 || r.Answered != 0 || r.Features.Numeric || r.Ability != unknown || r.Identity != unknown {
				t.Fatal("unsafe score", r)
			}
		})
	}
}
func TestSubDedicatedBank(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("JavaScriptCore")
	}
	for _, proto := range []string{chatProtocol, responsesProtocol} {
		for _, fault := range []string{"async", "wrong-key"} {
			t.Run(proto+"/"+fault, func(t *testing.T) {
				g := &dedicatedGateway{t: t, proto: proto, bank: true, fault: fault}
				srv := httptest.NewServer(g)
				defer srv.Close()
				b, m := fixtureBook(t, srv.URL+"/prefix", "sub", "")
				p := dedicatedInput(m)
				p.Builtin = true
				p.Model = "gpt-6.3-astra"
				p.Protocol = proto
				b.handle("probeStart", p)
				drainProbes(t, b)
				if fault == "wrong-key" {
					if len(b.history) != 1 || g.posts.Load() != 1 || b.history[0].Bank.Probability != 0 || b.history[0].Bank.Candidate != "" || b.history[0].Fault == "" {
						t.Fatal("mis-scored failed bank")
					}
					return
				}
				if len(b.history) != 2 || g.posts.Load() != 6 || g.reads.Load() != 7 || b.history[0].Channel == b.history[1].Channel {
					t.Fatal("missing account samples", b.message)
				}
				for i, r := range b.history {
					if !r.coherent() || r.Target != m[i] || r.Account != m[i] || r.Bank.Samples != 3 || r.Bank.Probability <= 0 || r.Cost != 0.375 || r.Protocol != proto {
						t.Fatal(r)
					}
				}
			})
		}
	}
}
func TestSubDedicatedPersonal(t *testing.T) {
	g := &dedicatedGateway{t: t}
	srv := httptest.NewServer(g)
	defer srv.Close()
	b, m := fixtureBook(t, srv.URL+"/prefix", "sub", "")
	for i := range 5 {
		p := dedicatedInput(m[:1])
		p.Enroll = i < 3
		if i == 4 {
			p.SubTargets = dedicatedInput(m).SubTargets[1:]
		}
		b.handle("probeStart", p)
		drainProbes(t, b)
		if len(b.history) != i+1 {
			t.Fatal(b.message)
		}
		r := b.history[i]
		if !r.complete() || r.Passed != 3 || r.Reference != p.Enroll || r.Account != p.SubTargets[0].Mark || r.Target != r.Account || r.CostReports != 12 || i == 3 && r.Ability != similar || i == 4 && (r.Baseline != 0 || r.Ability != unknown) {
			t.Fatal(i, r)
		}
	}
	if g.posts.Load() != 60 || g.reads.Load() != 60 {
		t.Fatal("unexpected inference or lookup count")
	}
	for _, change := range []func(*modelReport){func(r *modelReport) { r.Protocol = chatProtocol }, func(r *modelReport) { r.Model = "other" }, func(r *modelReport) { r.Binding = "usage" }, func(r *modelReport) { r.Channel = "other" }, func(r *modelReport) { r.Target = m[1] }} {
		r := b.history[3]
		change(&r)
		r.evaluate(b.history, false)
		if r.Ability != unknown || r.Identity != unknown || r.Baseline != 0 {
			t.Fatal("baseline crossover", r)
		}
	}
	raw, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"fake-", "server-dedicated-", "mock-sensitive", "764501", "984801", "private-", "http://"} {
		if strings.Contains(string(raw)+b.script(), secret) {
			t.Fatal("history or bridge leak")
		}
	}
}
