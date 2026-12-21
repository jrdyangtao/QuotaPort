package main

import (
	"encoding/json"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Keep each web view's message handlers distinct. Only the dashboard
// accepts credentials, connection changes and native preference changes.
func newWebView(delegate objc.ID, name string, frame rect) objc.ID {
	config := class("WKWebViewConfiguration").Send(sel("new"))
	config.Send(sel("setWebsiteDataStore:"), class("WKWebsiteDataStore").Send(sel("nonPersistentDataStore")))
	config.Send(sel("userContentController")).Send(sel("addScriptMessageHandler:name:"), delegate, ns(name))
	web := class("WKWebView").Send(sel("alloc")).Send(sel("initWithFrame:configuration:"), frame, config)
	if web == 0 {
		panic("WebKit initialization failed")
	}
	web.Send(sel("setNavigationDelegate:"), delegate)
	return web
}
func runJS(web objc.ID, script string) {
	if web != 0 {
		web.Send(sel("evaluateJavaScript:completionHandler:"), ns(script), objc.ID(0))
	}
}
func postView(web objc.ID, event any) {
	raw, e := json.Marshal(event)
	if e == nil {
		runJS(web, "window.receive?.("+string(raw)+")")
	}
}

type menuBar struct {
	tokenHeight, quotaMeasured, appliedHeight int
	trayState
	item, popover, view, service objc.ID
	loaded                       bool
	lastClosed                   time.Time
	previousTitle                string
	previousIcon                 *gauge
}

func (m *menuBar) install(delegate objc.ID) {
	m.item = installStatusItem(delegate)
	m.view = newWebView(delegate, "panel", rect{W: panelWidth, H: quotaHeight})
	vc := class("NSViewController").Send(sel("new"))
	vc.Send(sel("setView:"), m.view)
	m.popover = class("NSPopover").Send(sel("new"))
	m.popover.Send(sel("setContentViewController:"), vc)
	m.popover.Send(sel("setContentSize:"), size{W: panelWidth, H: quotaHeight})
	m.appliedHeight = quotaHeight
	m.popover.Send(sel("setBehavior:"), 1) // NSPopoverBehaviorTransient
	m.popover.Send(sel("setAnimates:"), false)
	m.popover.Send(sel("setDelegate:"), delegate)
	m.view.Send(sel("loadHTMLString:baseURL:"), ns(panelDocument()), objc.ID(0))
	if _, e := purego.Dlopen("/System/Library/Frameworks/ServiceManagement.framework/ServiceManagement", purego.RTLD_GLOBAL|purego.RTLD_LAZY); e == nil {
		if sm := class("SMAppService"); sm != 0 {
			m.service = sm.Send(sel("mainAppService")).Send(sel("retain"))
		}
	}
}
func (m *menuBar) shown() bool { return m.popover != 0 && objc.Send[bool](m.popover, sel("isShown")) }
func (m *menuBar) close() {
	if m.shown() {
		m.popover.Send(sel("performClose:"), objc.ID(0))
	}
}

// On a multi-display Mac the status button can be on a different
// screen from the dashboard. Re-read its usable height on every open.
func (m *menuBar) resize() {
	if m.item == 0 || m.popover == 0 {
		return
	}
	screen := m.item.Send(sel("button")).Send(sel("window")).Send(sel("screen"))
	if screen == 0 {
		screen = class("NSScreen").Send(sel("mainScreen"))
	}
	var available float64
	if screen != 0 {
		frame := objc.Send[rect](screen, sel("visibleFrame"))
		if frame.W >= panelWidth {
			available = frame.H
		}
	}
	measured := m.quotaMeasured
	if m.Options.TokenTab {
		measured = m.tokenHeight
	}
	h := panelHeight(measured, available)
	if h == m.appliedHeight {
		return
	}
	m.appliedHeight = h
	m.popover.Send(sel("setContentSize:"), size{W: panelWidth, H: float64(h)})
}

func (m *menuBar) toggle() {
	if m.shown() {
		m.close()
		return
	}
	// The same mouse-down may already have dismissed a transient popover.
	if time.Since(m.lastClosed) < 140*time.Millisecond {
		return
	}
	b := m.item.Send(sel("button"))
	if b == 0 {
		return
	}
	m.publish(true)
	m.resize()
	bounds := objc.Send[rect](b, sel("bounds"))
	if bounds.W <= 0 || bounds.H <= 0 {
		bounds = rect{W: 26, H: 22}
	}
	m.popover.Send(sel("showRelativeToRect:ofView:preferredEdge:"), bounds, b, 1)
	m.view.Send(sel("window")).Send(sel("makeKeyWindow"))
}
func (m *menuBar) publish(force bool) {
	if m.item == 0 {
		return
	}
	now := time.Now().Unix()
	g := m.gauge(now)
	if m.previousIcon == nil || *m.previousIcon != g {
		data := class("NSData").Send(sel("alloc")).Send(sel("initWithBase64EncodedString:options:"), ns(g.icon()), uintptr(0))
		img := class("NSImage").Send(sel("alloc")).Send(sel("initWithData:"), data)
		if img != 0 {
			img.Send(sel("setSize:"), size{W: 18, H: 18})
			img.Send(sel("setTemplate:"), true)
			m.item.Send(sel("button")).Send(sel("setImage:"), img)
			img.Send(sel("release"))
			m.previousIcon = &g
		}
		data.Send(sel("release"))
	}
	label := m.label(now)
	if m.weekFlag() || m.cardFlag {
		label += " ⚠"
	}
	if label != m.previousTitle || force {
		title := label
		b := m.item.Send(sel("button"))
		if b.Send(sel("image")) == 0 {
			title = "QP " + title
		}
		b.Send(sel("setTitle:"), ns(title))
		m.previousTitle = label
	}
	if m.loaded && (force || m.shown()) {
		postView(m.view, m.trayState)
	}
}
func (m *menuBar) loginStatus() int {
	if m.service == 0 {
		return -1
	}
	return int(m.service.Send(sel("status")))
}
func (m *menuBar) setLogin(want bool) string {
	state := m.loginStatus()
	if want == (state == 1 || state == 2) {
		return ""
	}
	action := "unregisterAndReturnError:"
	if want {
		action = "registerAndReturnError:"
	}
	if m.service == 0 || !objc.Send[bool](m.service, sel("respondsToSelector:"), sel(action)) {
		return "当前系统无法更改登录项，请到系统设置中管理。"
	}
	if !objc.Send[bool](m.service, sel(action), objc.ID(0)) {
		return "登录项未能更改，请检查「系统设置 → 通用 → 登录项」。"
	}
	return ""
}
func (m *menuBar) appearance(web objc.ID, saved bool, problem string) {
	postView(web, Fields{"event": "appearance", "options": m.Options, "loginState": m.loginStatus(), "saved": saved, "problem": problem})
}
func dockPolicy(app objc.ID, showDock bool) {
	policy := 1 // accessory
	if showDock {
		policy = 0
	}
	app.Send(sel("setActivationPolicy:"), policy)
}
