package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func quickFixture(t *testing.T, cpa bool) (*mockWindow, *modelBook, windowConn, probeInput) {
	g, b, w, p := newMockWindow(t, cpa)
	q := dingdong()
	p.Window.Engine = quickEngine
	p.Window.API = quickEngine
	p.Window.Address = ""
	p.Window.Preset = ""
	p.Window.Quick = &quickOptions{ID: q.ID, Revision: q.Revision, Effort: "high"}
	p.Window.Limit = 3
	var e error
	p.quickRule, e = b.resolveQuick(p.Window)
	if e != nil || b.validateWindow(p, w) != nil {
		t.Fatalf("admission: %v %v", e, b.validateWindow(p, w))
	}
	return g, b, w, p
}
func TestQuickMaintenance(t *testing.T) {
	for _, cpa := range []bool{false, true} {
		for _, proto := range []string{responsesProtocol, chatProtocol} {
			t.Run(fmt.Sprint(cpa, "-", proto), func(t *testing.T) {
				g, b, w, p := quickFixture(t, cpa)
				p.Protocol = proto
				pool, e := w.read(context.Background(), true, nil)
				if e != nil {
					t.Fatal(e)
				}
				p.Accounts = pool.order()
				g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
					raw, _ := json.Marshal(body)
					s := string(raw)
					if strings.Count(s, "叮咚鸡？") != 1 || strings.Contains(s, "大狗叫") || strings.Contains(s, "expected") || strings.Contains(s, "tools") || strings.Contains(s, "previous_response") || body["store"] != false || body["stream"] != (proto == responsesProtocol) {
						t.Errorf("bad request %s", s)
					}
					reply := "大狗叫！🐶"
					if i == 2 {
						reply = "未匹配"
					}
					if proto == responsesProtocol {
						if !strings.Contains(s, `"reasoning":{"effort":"high"}`) || body.str("max_output_tokens") != "2048" {
							t.Error(s)
						}
						json.NewEncoder(out).Encode(Fields{"status": "completed", "output_text": reply, "usage": Fields{"input_tokens": 20, "output_tokens": 9, "total_tokens": 29}})
					} else {
						if body.str("reasoning_effort") != "high" || body.str("max_completion_tokens") != "2048" {
							t.Error(s)
						}
						json.NewEncoder(out).Encode(Fields{"choices": []Fields{{"message": Fields{"content": reply}, "finish_reason": "stop"}}, "usage": Fields{"prompt_tokens": 20, "completion_tokens": 9, "total_tokens": 29}})
					}
				}
				history, e := testRound(context.Background(), b, w, p)
				if e != nil || len(history) != 2 || g.infer != 6 || g.store.pending() || g.off[1] || g.off[2] || !g.off[3] || !cpa && (g.deleted != 2 || g.issued != 2) {
					t.Fatalf("batch %v targets=%d sent=%d", e, len(history), g.infer)
				}
				for i, r := range history {
					if !r.coherent() || r.Account != p.Accounts[i] || r.Quick.Hits != i+2 || r.Quick.Batch == "" || r.Quick.Batch != history[0].Quick.Batch || r.issue() != (i == 0) || r.Input != 60 || r.Output != 27 || r.Metered != 3 || !cpa && (r.CostReports != 3 || r.Cost != 0.03) || cpa && r.CostReports != 0 {
						t.Fatalf("wrong evidence %+v %+v", r, r.Quick)
					}
				}
				ref := history[0].Quick.Ref
				loaded := openHistoryBook(filepath.Dir(filepath.Dir(b.path)))
				if len(loaded.history) != 2 || !strings.Contains(loaded.quickRead(ref), "大狗叫！🐶") || strings.Contains(loaded.script(), "大狗叫！🐶") {
					t.Fatal("reply persistence")
				}
				raw, _ := json.Marshal(loaded.history)
				for _, s := range []string{"大狗叫", "叮咚鸡？", "tx-", mockJWT, mockAdmin, mockInference} {
					if strings.Contains(string(raw), s) {
						t.Fatal("private history field")
					}
				}
				loaded.handle("probeClear", probeInput{Confirm: true})
				if _, e = loaded.quickVault().Read(history[0].Quick.replyKey(0)); e == nil {
					t.Fatal("answer not deleted")
				}
			})
		}
	}
}
func TestQuickNoFalseMatch(t *testing.T) {
	for _, fault := range []string{"trace", "mixed", "delete", "redirect", "cut", "reflection", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			g, b, w, p := quickFixture(t, fault == "trace" || fault == "cancel")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			g.fault = fault
			g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
				answer := "大狗叫"
				if fault == "reflection" {
					answer = "sk-demosecretvalue"
				}
				status := "completed"
				if fault == "cut" {
					status = "incomplete"
				}
				if fault == "cancel" {
					cancel()
				}
				json.NewEncoder(out).Encode(Fields{"status": status, "output_text": answer})
			}
			h, e := testRound(ctx, b, w, p)
			if e == nil || len(h) != 1 || h[0].Account != "" || h[0].coherent() || h[0].Fault == "" || fault != "delete" && (g.store.pending() || g.off[1] || g.off[2]) || fault == "delete" && (!g.store.pending() || h[0].RecoveryFault == "") {
				t.Fatalf("%s: %v records=%d", fault, e, len(h))
			}
			if (fault == "cut" || fault == "reflection" || fault == "cancel") && g.infer != 1 {
				t.Fatal("continued after error")
			}
		})
	}
}
func TestQuickRulesAndVault(t *testing.T) {
	for _, x := range []struct {
		mode, want, text string
		hit              bool
	}{
		{"contains", "大狗叫", "呀大狗叫！", true}, {"exact", "大狗叫", "大狗叫！", false}, {"exact", "大狗叫", "大狗叫", true}, {"plain", "大狗叫", "大狗 叫！🐕", true}, {"any", "猫\n大狗叫", "大狗叫！", true}, {"regex", `^大狗叫[！!]$`, "大狗叫！", true},
	} {
		q := dingdong()
		q.Mode = x.mode
		q.Expected = x.want
		fn, e := q.matcher()
		if e != nil || fn(x.text) != x.hit {
			t.Error(x.mode, e)
		}
	}
	dir := t.TempDir()
	b := openHistoryBook(dir)
	q := quickQuestion{Name: "本地", Mode: "regex", Prompt: "你好呀", Expected: "("}
	save := func() { b.handle("quickSave", probeInput{Question: &q, Confirm: true}) }
	save()
	if len(b.quick.items) != 1 {
		t.Fatal("bad regexp")
	}
	q.Expected = "^hello$"
	save()
	b = openHistoryBook(dir)
	if len(b.quick.items) != 2 || b.quick.items[1].Prompt != "你好呀" {
		t.Fatalf("%+v", b.quick)
	}
	q = b.quick.items[1]
	opt := windowOptions{API: quickEngine, Engine: quickEngine, Limit: 1, Quick: &quickOptions{ID: q.ID, Revision: q.Revision, Effort: "medium"}}
	if _, e := b.resolveQuick(opt); e != nil {
		t.Fatal(e)
	}
	q.Prompt = "替换问题"
	save()
	if _, e := b.resolveQuick(opt); e == nil {
		t.Fatal("stale consent")
	}
	q = b.quick.items[1]
	b.handle("quickDelete", probeInput{Question: &q, Confirm: true})
	q = dingdong()
	q.Prompt = "changed"
	save()
	if len(b.quick.items) != 1 || b.quick.items[0] != dingdong() {
		t.Fatal("built-in changed")
	}
	if opt.checkService(false) == nil {
		t.Fatal("ping allowed")
	}
	for _, mutate := range []func(*windowOptions){
		func(o *windowOptions) { o.Address = officialAudit }, func(o *windowOptions) { o.Limit = 2 }, func(o *windowOptions) { o.Transfer = true }, func(o *windowOptions) { o.Pelican = true }, func(o *windowOptions) { o.API = "web" }, func(o *windowOptions) { o.Quick = nil },
	} {
		o := opt
		mutate(&o)
		if o.checkService(true) == nil {
			t.Fatal("mixed options")
		}
	}
}

func TestQuickCustomStreaming(t *testing.T) {
	g, b, w, p := quickFixture(t, true)
	q := quickQuestion{Name: "本地备选", Prompt: "请说暗号", Expected: "TIDE\nRAIN", Mode: "any"}
	b.handle("quickSave", probeInput{Question: &q, Confirm: true})
	q = b.quick.items[1]
	p.Window.Limit = 1
	p.Window.Quick = &quickOptions{ID: q.ID, Revision: q.Revision, Effort: "medium"}
	p.quickRule = q
	g.nativeReply = func(out http.ResponseWriter, body Fields, i int) {
		raw, _ := json.Marshal(body)
		payload := string(raw)
		if !strings.Contains(payload, "请说暗号") || strings.Contains(payload, "TIDE") || strings.Contains(payload, "RAIN") || !strings.Contains(payload, `"effort":"medium"`) {
			t.Error(payload)
		}
		out.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(out, mockStream())
	}
	h, e := testRound(context.Background(), b, w, p)
	if e != nil || len(h) != 1 || !h[0].coherent() || h[0].Quick.Hits != 1 || h[0].Input != 10 || h[0].Output != 4 || !strings.Contains(b.quickRead(h[0].Quick.Ref), "TIDE") {
		t.Fatalf("unexpected stream %v", e)
	}
}
