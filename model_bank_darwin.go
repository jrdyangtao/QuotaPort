package main

import (
	"encoding/json"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

// A fresh, headless JavaScriptCore context. There is no WebKit bridge, DOM,
// networking, Node runtime, file API or access to the probe's HTTP client.
var jsCore struct {
	group               func() uintptr
	create              func(uintptr, uintptr) uintptr
	release, freeString func(uintptr)
	newString           func(string) uintptr
	evaluate            func(uintptr, uintptr, uintptr, uintptr, int32, *uintptr) uintptr
	copyString          func(uintptr, uintptr, *uintptr) uintptr
	utf8                func(uintptr, *byte, uintptr) uintptr
}
var loadScorer = sync.OnceValue(func() (err error) {
	defer func() {
		if recover() != nil {
			err = errBank
		}
	}()
	lib, err := purego.Dlopen("/System/Library/Frameworks/JavaScriptCore.framework/JavaScriptCore", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return errBank
	}
	for name, fn := range map[string]any{
		"JSContextGroupCreate": &jsCore.group, "JSGlobalContextCreateInGroup": &jsCore.create, "JSGlobalContextRelease": &jsCore.release,
		"JSStringCreateWithUTF8CString": &jsCore.newString, "JSStringRelease": &jsCore.freeString,
		"JSEvaluateScript": &jsCore.evaluate, "JSValueToStringCopy": &jsCore.copyString, "JSStringGetUTF8CString": &jsCore.utf8,
	} {
		purego.RegisterLibFunc(fn, lib, name)
	}
	return nil
})

// Supply only the byte decoder consumed by the embedded scorer. Do not build a
// multi-megabyte string one character at a time in each isolated JS context.
// Older JavaScriptCore versions need the same operation on a typed array.
const scorerPrelude = `"use strict";
const Buffer=Object.freeze({from(encoded,encoding){
 if(encoding!=="base64" || typeof encoded!=="string") throw Error();
 if(typeof Uint8Array.fromBase64==="function") return Uint8Array.fromBase64(encoded);
 const alphabet="ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
 const out=new Uint8Array(Math.floor(encoded.length*3/4));
 let val=0, bits=0, pos=0;
 for(let i=0;i<encoded.length && encoded[i]!=="=";i++) {
  const n=alphabet.indexOf(encoded[i]); if(n<0) throw Error();
  val=(val<<6)|n; bits+=6;
  if(bits>=8) {bits-=8;out[pos++]=(val>>>bits)&255}
 }
 return out.subarray(0,pos);
}});
`
const scoreScript = `
const outputs=samples.map(seq=>({text:JSON.stringify(seq),expected_count:seq.length}));
function score(batch){
 const {accepted_model,probability,unknown_probability,runner_up_probability,used_outputs,results}=
     analyzeGlobalOutputs(batch,bank,{operating_point:"strict"});
 if(used_outputs!==batch.length || ![probability,unknown_probability,runner_up_probability].every(x=>Number.isFinite(x)&&x>=0&&x<=1)) throw Error();
 const Ranking=batch===outputs?results.map(({model,probability})=>({Label:model,Match:probability})):[];
 if(Ranking.some(x=>!Number.isFinite(x.Match)||x.Match<0||x.Match>1))throw Error();
 return {accepted_model,probability,unknown_probability,runner_up_probability,Ranking};
}
JSON.stringify(outputs.length>1?[score(outputs),...outputs.map(x=>score([x]))]:[score(outputs)]);`

func scoreBank(inputs [][]int) ([]bankScore, error) {
	c, err := catalog()
	if err != nil {
		return nil, err
	}
	return scoreCatalog(c, inputs)
}
func scoreCatalog(c *bankCatalog, inputs [][]int) ([]bankScore, error) {
	if len(inputs) != 3 {
		return nil, errBank
	}
	return scorePacket(c, inputs, 4)
}
func partialRanking(c *bankCatalog, inputs [][]int) (bankScore, error) {
	if len(inputs) < 1 || len(inputs) > 2 {
		return bankScore{}, errBank
	}
	expected := 1
	if len(inputs) == 2 {
		expected = 3
	}
	scores, e := scorePacket(c, inputs, expected)
	if e != nil {
		return bankScore{}, e
	}
	s := scores[0]
	// The bundled strict classifier consumes the original pair, without padding.
	// Require two independent, strictly accepted votes as well as the aggregate.
	if len(inputs) != 2 || s.Accepted == "" || s.Probability < .60 || s.Probability < 3.5*s.Runner || s.Probability < 2*s.Unknown || scores[1].Accepted != s.Accepted || scores[2].Accepted != s.Accepted {
		s.Accepted = ""
	}
	return s, nil
}

// A single owner for the JSCore VM. Each evaluation gets a fresh, isolated
// JS global, never a reused script environment or a cross-thread context.
// Avoid repeated VM initialization from arbitrary Go worker threads.
var scorerQueue = sync.OnceValue(func() chan func(uintptr) {
	jobs := make(chan func(uintptr))
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		group := jsCore.group()
		for job := range jobs {
			job(group)
		}
	}()
	return jobs
})

func scorePacket(c *bankCatalog, inputs [][]int, expected int) ([]bankScore, error) {
	if c == nil || loadScorer() != nil {
		return nil, errBank
	}
	var scores []bankScore
	var err error
	done := make(chan struct{})
	scorerQueue() <- func(group uintptr) {
		defer close(done)
		scores, err = scoreIsolated(group, c, inputs, expected)
	}
	<-done
	return scores, err
}
func scoreIsolated(group uintptr, c *bankCatalog, inputs [][]int, expected int) ([]bankScore, error) {
	if group == 0 {
		return nil, errBank
	}
	ctx := jsCore.create(group, 0)
	if ctx == 0 {
		return nil, errBank
	}
	defer jsCore.release(ctx)
	raw, _ := json.Marshal(inputs)
	// Treat the bank as data even when it came from a verified update. Never interpolate raw JSON as executable JavaScript.
	quoted, _ := json.Marshal(c.Raw)
	source := scorerPrelude + strings.ReplaceAll("\n"+scorerJS, "\nexport ", "\n") + "\nconst bank=JSON.parse(" + string(quoted) + ");const samples=" + string(raw) + ";" + scoreScript
	script := jsCore.newString(source)
	if script == 0 {
		return nil, errBank
	}
	defer jsCore.freeString(script)
	var exception uintptr
	v := jsCore.evaluate(ctx, script, 0, 0, 1, &exception)
	if v == 0 || exception != 0 {
		return nil, errBank
	}
	result := jsCore.copyString(ctx, v, &exception)
	if result == 0 || exception != 0 {
		return nil, errBank
	}
	defer jsCore.freeString(result)
	var buf [16384]byte
	n := jsCore.utf8(result, &buf[0], uintptr(len(buf)))
	var scores []bankScore
	if n == 0 || n >= uintptr(len(buf)) || json.Unmarshal(buf[:n-1], &scores) != nil || len(scores) != expected {
		return nil, errBank
	}
	if !validRanking(c, scores[0]) {
		return nil, errBank
	}
	return scores, nil
}
