package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const historyLimit = 100

// AppKit owns all state; the worker only receives an immutable input and sends
// bounded, redacted events. There is no timer or retry path to start a probe.
type probeEvent struct {
	step   int
	result modelReport
	err    error
	enroll bool
}
type modelBook struct {
	path        string
	events      chan probeEvent
	history     []modelReport
	cancel      context.CancelFunc
	step, total int
	message     string
	blocked     bool
}

func openModelBook(dir string) *modelBook {
	b := &modelBook{path: filepath.Join(dir, "ModelChecks", "history.json"), events: make(chan probeEvent, 16)}
	f, e := os.OpenFile(b.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(e) {
		return b
	}
	if e == nil {
		defer f.Close()
		s, err := f.Stat()
		if err == nil && s.Mode().IsRegular() && privateOwner(s) && s.Size() <= 1<<20 {
			raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
			if err == nil && json.Unmarshal(raw, &b.history) == nil && len(b.history) <= historyLimit {
				return b
			}
		}
	}
	b.history = nil
	b.blocked = true
	b.message = "无法安全读取检测历史，请检查权限或清除检测历史"
	return b
}
func (b *modelBook) persist() {
	data, _ := json.Marshal(b.history)
	v := localVault{dir: filepath.Dir(b.path)}
	if err := v.checkDirectory(true); err != nil || v.write(b.path, data, false) != nil {
		b.message = "未能保存检测历史，本次更改仅在内存中有效"
	} else {
		b.blocked = false
	}
}
func (b *modelBook) handle(action string, p probeInput) {
	switch action {
	case "probeCancel":
		if b.cancel != nil {
			b.cancel()
			b.message = "正在取消…"
		}
	case "probeClear":
		if p.Confirm && b.cancel == nil {
			b.history = nil
			b.message = "已清除检测历史和基线"
			b.persist()
		}
	case "probeStart":
		if b.blocked || b.cancel != nil || !p.Confirm {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		b.cancel = cancel
		b.total = 12
		if p.Builtin {
			b.total = 3
		}
		b.message = "正在准备检测…"
		go func() {
			defer cancel()
			r, err := runProbe(ctx, p, func(i int) { b.events <- probeEvent{step: i} })
			b.events <- probeEvent{result: r, err: err, enroll: p.Enroll}
		}()
	}
}
func (b *modelBook) receive(e probeEvent) bool {
	b.step = e.step
	if e.step > 0 {
		b.message = ""
		return false
	}
	b.cancel = nil
	b.message = ""
	if e.err != nil {
		b.message = e.err.Error()
		return false
	}
	r := e.result
	r.evaluate(b.history, e.enroll)
	if e.enroll && !r.Reference {
		b.message = "本次未纳入基线：需全部计量、完整指纹、三题正确且无渠道错误"
	}
	if r.Requests == 0 {
		return false
	}
	if len(b.history) >= historyLimit {
		b.history = b.history[1:]
	}
	b.history = append(b.history, r)
	b.persist()
	return r.issue()
}
func (b *modelBook) script() string {
	var ids []string
	if c, err := catalog(); err == nil {
		ids = c.IDs
	}
	raw, _ := json.Marshal(Fields{"bankModels": ids, "bankVersion": bankVersion, "history": b.history, "step": b.step, "total": b.total, "busy": b.cancel != nil, "message": b.message, "blocked": b.blocked})
	return "window.receiveProbes?.(" + string(raw) + ")"
}
func (b *modelBook) issues(now time.Time) int {
	seen := map[string]bool{}
	n := 0
	for i := len(b.history) - 1; i >= 0; i-- {
		r := b.history[i]
		key := protocolName(r.Protocol) + ":" + r.Channel + ":" + r.Model
		if r.Bank != nil {
			key = "bank:" + key
		}
		if seen[key] || r.At < now.Add(-24*time.Hour).UnixMilli() || r.Fault == "已取消" {
			continue
		}
		seen[key] = true
		if r.issue() {
			n++
		}
	}
	return n
}
