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
	create              func(uintptr) uintptr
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
		"JSGlobalContextCreate": &jsCore.create, "JSGlobalContextRelease": &jsCore.release,
		"JSStringCreateWithUTF8CString": &jsCore.newString, "JSStringRelease": &jsCore.freeString,
		"JSEvaluateScript": &jsCore.evaluate, "JSValueToStringCopy": &jsCore.copyString, "JSStringGetUTF8CString": &jsCore.utf8,
	} {
		purego.RegisterLibFunc(fn, lib, name)
	}
	return nil
})

// JSCore has typed arrays but no browser atob. Supply just that primitive;
// upstream's tensor decoding, feature extraction and strict scorer are intact.
const scorerPrelude = `"use strict";
function atob(encoded) {
 const alphabet="ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
 let val=0, bits=0, out="";
 for(let i=0;i<encoded.length && encoded[i]!=="=";i++) {
  const n=alphabet.indexOf(encoded[i]); if(n<0) throw Error();
  val=(val<<6)|n; bits+=6;
  if(bits>=8) {bits-=8;out+=String.fromCharCode((val>>>bits)&255)}
 }
 return out;
}
`
const scoreScript = `
const outputs=samples.map(seq=>({text:JSON.stringify(seq),expected_count:seq.length}));
function score(batch){
 const {accepted_model,probability,unknown_probability,runner_up_probability,used_outputs}=
     analyzeGlobalOutputs(batch,bank,{operating_point:"strict"});
 if(used_outputs!==batch.length || ![probability,unknown_probability,runner_up_probability].every(x=>Number.isFinite(x)&&x>=0&&x<=1)) throw Error();
 return {accepted_model,probability,unknown_probability,runner_up_probability};
}
JSON.stringify([score(outputs),...outputs.map(x=>score([x]))]);`

func scoreBank(inputs [][]int) ([]bankScore, error) {
	if _, err := catalog(); err != nil || loadScorer() != nil || len(inputs) != 3 {
		return nil, errBank
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx := jsCore.create(0)
	if ctx == 0 {
		return nil, errBank
	}
	defer jsCore.release(ctx)
	raw, _ := json.Marshal(inputs)
	// The only variable content is serialized []int, never untrusted reply text.
	source := scorerPrelude + strings.ReplaceAll("\n"+scorerJS, "\nexport ", "\n") + "\nconst bank=" + bankJSON + ";const samples=" + string(raw) + ";" + scoreScript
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
	var buf [4096]byte
	n := jsCore.utf8(result, &buf[0], uintptr(len(buf)))
	var scores []bankScore
	if n == 0 || n >= uintptr(len(buf)) || json.Unmarshal(buf[:n-1], &scores) != nil || len(scores) != 4 {
		return nil, errBank
	}
	return scores, nil
}
