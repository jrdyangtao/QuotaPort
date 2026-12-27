package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

const historyLimit = 100

// AppKit owns all state; the worker only receives an immutable input and sends
// bounded, redacted events. There is no timer or retry path to start a probe.
type probeEvent struct {
	libraryOp bool
	library   *nativeLibrary
	replace   bool
	browse    *browseEvent
	preview   *windowPreview
	number    int
	more      bool
	message   string
	step      int
	result    modelReport
	err       error
	enroll    bool
}
type modelBook struct {
	quick                quickBook
	pulse                atomic.Pointer[probePulse]
	nextPrune            int64
	libraryMessage, area string
	library              nativeLibrary
	browser              windowBrowser
	preview              *windowPreview
	directory            atomic.Pointer[probeDirectory]
	receipts             receiptWindow
	number, count        int
	path                 string
	events               chan probeEvent
	history              []modelReport
	cancel               context.CancelFunc
	step, total          int
	message              string
	blocked              bool
}

func openModelBook(dir string) *modelBook {
	b := openHistoryBook(dir)
	b.loadLibrary()
	return b
}
func openHistoryBook(dir string) *modelBook {
	b := &modelBook{path: filepath.Join(dir, "ModelChecks", "history.json"), events: make(chan probeEvent, 16)}
	b.loadQuick()
	defer func() {
		if !b.blocked {
			b.pruneNative()
		}
	}()
	f, e := os.OpenFile(b.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(e) {
		b.reconcileReports(false)
		return b
	}
	if e == nil {
		defer f.Close()
		s, err := f.Stat()
		if err == nil && s.Mode().IsRegular() && privateOwner(s) && s.Size() <= 8<<20 {
			raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
			if err == nil && json.Unmarshal(raw, &b.history) == nil && len(b.history) <= historyLimit {
				b.reconcileReports(false)
				return b
			}
		}
	}
	b.history = nil
	b.blocked = true
	b.message = "无法安全读取检测历史，请检查权限或清除检测历史"
	return b
}
func (b *modelBook) persist() bool {
	data, _ := json.Marshal(b.history)
	v := localVault{dir: filepath.Dir(b.path)}
	if err := v.checkDirectory(true); err != nil || len(data) > 8<<20 || v.write(b.path, data, false) != nil {
		b.message = "未能保存检测历史，本次更改仅在内存中有效"
		return false
	} else {
		b.blocked = false
		return true
	}
}
func (b *modelBook) handle(action string, p probeInput) {

	switch action {
	case "quickSave", "quickDelete":
		b.changeQuick(action, p)

	case "bankUpdate", "bankRollback", "bankImport", "bankRemove":
		b.manageLibrary(action, p)
	case "windowCheckAdmin", "windowCheckUser", "windowBrowse", "windowLogin", "windowSavedLogin", "windowEraseLogin", "windowOTP", "windowDismiss", "windowForget":
		b.browse(action, p)
	case "windowStart", "windowPreview", "windowRecover", "windowPing":
		if b.cancel == nil {
			b.area = "window"
		}
		b.startWindow(action, p)
	case "nativeReview", "nativeForget":
		b.nativeReview(action, p)
	case "auditResume":
		b.resumeAudit(p)
	case "auditVerify":
		if b.cancel == nil {
			b.area = "window"
		}
		b.verifySaved(p)
	case "probeCancel":
		if b.cancel != nil {
			b.cancel()
			b.message = "正在取消…"
		}
	case "probeClear":
		if p.Confirm && b.cancel == nil {
			prior := b.history
			b.history = nil
			b.area = "probe"
			b.message = "已清除检测历史和基线"
			if b.persist() {
				for _, r := range prior {
					b.dropReplies(r.Quick)
					if b.deleteArt(r.Art) != nil {
						b.message = "历史已清除，部分作品清理失败"
					}
				}
				b.reconcileReports(true)
				b.pruneNative()
			}
		}
	case "probeStart":
		p.library = b.library.current()
		p.styles = b.library.styles
		if b.blocked || b.cancel != nil || !p.Confirm || recoveryStore(b.path).pending() {
			return
		}
		b.area = "probe"
		jobs, err := b.sites().plan(p)
		if err != nil {
			b.message = err.Error()
			return
		}
		var ctx context.Context
		var cancel context.CancelFunc
		if p.Builtin {
			ctx, cancel = interactiveContext()
		} else {
			ctx, cancel = context.WithCancel(context.Background())
		}
		b.cancel = cancel
		b.step = 0
		b.number = 1
		b.count = len(jobs)
		b.total = 12
		if p.Builtin {
			b.total = p.Native.budget()
		}
		if p.SelfTest {
			b.total = 1
		}
		b.message = "正在准备检测…"
		go func() { defer cancel(); b.runJobs(ctx, jobs) }()
	}
}
func (b *modelBook) receive(e probeEvent) bool {
	if e.browse != nil {
		b.finishBrowse(e.browse)
		return false
	}
	b.step = e.step
	b.number = e.number
	if e.step > 0 {
		b.message = e.message
		return false
	}
	if !e.more {
		b.pulse.Store(nil)
		b.cancel = nil
	}
	if e.preview != nil {
		b.preview = e.preview
	}
	if e.libraryOp {
		b.libraryMessage = e.message
		if e.err != nil {
			b.libraryMessage = e.err.Error()
		}
		if e.library != nil {
			b.library = *e.library
		}
		return false
	}
	b.message = e.message
	if e.err != nil {
		b.message = e.err.Error()
		return false
	}
	r := e.result
	if e.library != nil {
		b.library = *e.library
		return false
	}
	if e.replace && r.NativeCheck != nil {
		v := r.NativeCheck
		i := b.nativeIndex(v.Ref)
		if i < 0 {
			return false
		}
		for k := range r.Steps {
			r.Steps[k].Attribution = r.nativeStep(k)
		}
		b.history[i] = r
		if b.persist() && v.RetryUntil == 0 {
			b.forgetNative(v.Ref)
		}
		return false
	}
	if e.replace {
		if r.Audit == nil {
			return false
		}
		i := b.reportIndex(r.Audit.Ref)
		if i < 0 {
			return false
		}
		b.saveArt(&r)
		b.history[i] = r
		if b.persist() {
			b.finalizeAudit(r)
		}
		return r.issue()
	}
	r.evaluate(b.history, e.enroll)
	if e.enroll && !r.Reference && r.Fault == "" {
		b.message = "本次未纳入基线：需全部计量、完整指纹、三题正确且无渠道错误"
	}
	if r.Requests == 0 && r.SelfTest == "" && r.Binding != "window" {
		return false
	}
	var drop modelReport
	if len(b.history) >= historyLimit {
		drop = b.history[0]
		b.history = b.history[1:]
	}
	b.saveArt(&r)
	b.storeReplies(r.Quick)
	b.history = append(b.history, r)
	if b.persist() {
		b.finalizeAudit(r)
		b.removeReport(drop)
		b.dropReplies(drop.Quick)
		if v := drop.NativeCheck; v != nil && v.Ref != "" {
			b.forgetNative(v.Ref)
		}
		if b.deleteArt(drop.Art) != nil {
			b.message = "旧作品清理失败，请检查目录权限"
		}
	}
	return r.issue()
}
func (b *modelBook) publishPulse(p probePulse) { b.pulse.Store(&p) }
func (b *modelBook) pulseScript() string {
	p := b.pulse.Load()
	if p == nil || b.cancel == nil {
		return ""
	}
	raw, _ := json.Marshal(p)
	return "window.probePulse?.(" + string(raw) + ")"
}
func (b *modelBook) script() string {
	store := recoveryStore(b.path)
	pending := store.pending()
	outstanding := ""
	if b.cancel == nil && pending {
		outstanding = store.outstanding()
	}
	raw, _ := json.Marshal(Fields{"questions": b.quick.items, "quickNote": b.quick.note, "quickSelected": b.quick.selected, "quickBlocked": b.quick.blocked, "quickSites": b.quickSites(), "browse": b.browser.result, "preview": b.preview, "pending": pending, "outstanding": outstanding, "number": b.number, "count": b.count, "area": b.area, "history": b.history, "step": b.step, "total": b.total, "busy": b.cancel != nil, "message": b.message, "blocked": b.blocked})
	return "window.receiveProbes?.(" + string(raw) + ")"
}
func (b *modelBook) issues(now time.Time) int {
	seen := map[string]bool{}
	n := 0
	for i := len(b.history) - 1; i >= 0; i-- {
		r := b.history[i]
		key := r.SiteScope + ":" + r.Account + ":" + protocolName(r.Protocol) + ":" + r.Channel + ":" + r.Model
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
