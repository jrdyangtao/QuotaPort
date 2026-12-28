package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func init() { runtime.LockOSThread() }

func framework(name string) uintptr {
	h, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	if err != nil {
		panic(err)
	}
	return h
}

var sel = objc.RegisterName

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
func ns(s string) objc.ID       { return class("NSString").Send(sel("stringWithUTF8String:"), s) }

func menus(app objc.ID) {
	bar := class("NSMenu").Send(sel("new"))
	submenu := func(title string) objc.ID {
		top := class("NSMenuItem").Send(sel("new"))
		bar.Send(sel("addItem:"), top)
		menu := class("NSMenu").Send(sel("alloc")).Send(sel("initWithTitle:"), ns(title))
		top.Send(sel("setSubmenu:"), menu)
		return menu
	}
	item := func(menu objc.ID, title, action, key string) {
		menu.Send(sel("addItemWithTitle:action:keyEquivalent:"), ns(title), sel(action), ns(key))
	}
	main := submenu("QuotaPort")
	item(main, "隐藏 QuotaPort", "hide:", "h")
	item(main, "退出 QuotaPort", "terminate:", "q")
	edit := submenu("编辑")
	item(edit, "撤销", "undo:", "z")
	item(edit, "剪切", "cut:", "x")
	item(edit, "拷贝", "copy:", "c")
	item(edit, "粘贴", "paste:", "v")
	item(edit, "全选", "selectAll:", "a")
	window := submenu("窗口")
	item(window, "最小化", "performMiniaturize:", "m")
	item(window, "关闭", "performClose:", "w")
	app.Send(sel("setMainMenu:"), bar)
}

// Record fixed startup milestones only. Never log site names, secrets, or payloads.
func startLog(home string) {
	dir := filepath.Join(home, "Library", "Logs", "QuotaPort")
	if os.MkdirAll(dir, 0700) == nil {
		if f, err := os.OpenFile(filepath.Join(dir, "launch.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600); err == nil {
			log.SetOutput(io.MultiWriter(os.Stderr, f))
		}
	}
	log.Println("QuotaPort", clientVersion(), "arm64 | process started")
}

func installStatusItem(target objc.ID) objc.ID {
	// The status bar does not retain its items.
	status := class("NSStatusBar").Send(sel("systemStatusBar")).Send(sel("statusItemWithLength:"), float64(-1)).Send(sel("retain"))
	button := status.Send(sel("button"))
	image := class("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), ns("chart.bar.fill"), ns("QuotaPort"))
	if image != 0 {
		image.Send(sel("setTemplate:"), true)
		button.Send(sel("setImage:"), image)
	} else {
		button.Send(sel("setTitle:"), ns("QP"))
	}
	button.Send(sel("setToolTip:"), ns("QuotaPort · 打开额度与用量监测"))
	button.Send(sel("setTarget:"), target)
	button.Send(sel("setImagePosition:"), 2)
	button.Send(sel("sendActionOn:"), 1<<1)
	button.Send(sel("setAction:"), sel("togglePanel:"))
	return status
}

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}
	if len(os.Args) == 2 && os.Args[1] == "--window-recovery-guard" {
		windowGuard(supportDirectory(home))
		return
	}
	startLog(home)
	framework("Cocoa")
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))
	app := class("NSApplication").Send(sel("sharedApplication"))
	optionsPath := filepath.Join(supportDirectory(home), "menu.json")
	bar := menuBar{trayState: trayState{Options: readOptions(optionsPath)}}
	appDir := filepath.Dir(optionsPath)
	probes := openHistoryBook(appDir)
	probes.browser.logins = newLoginVault(appDir)
	if recoveryStore(probes.path).pending() {
		probes.handle("windowRecover", probeInput{})
	}
	bar.ProbeIssues = probes.issues(time.Now())
	modelWatermark := time.Now().UnixMilli()
	book := loadBook(appDir)
	var updates updateManager
	// A normal quit must not discard a result queued for the AppKit thread
	// or cut off revocation. Explicit cancellation remains available.
	updates.probeBusy = func() bool { return probes.cancel != nil }
	var credits cardAlerts
	activityAlerts := sessionAlerts{started: time.Now().Unix()}
	if _, e := os.Stat(filepath.Join(appDir, "settings.json")); os.IsNotExist(e) {
		if _, e := os.Stat(optionsPath); os.IsNotExist(e) {
			bar.Options.Mode = "fiveTokens"
			_ = bar.Options.save(optionsPath)
		}
	}
	usageRequests := make(chan usageCommand, 16)
	usageReplies := make(chan usageUpdate, 16)
	var latestUsage, latestSessions, pendingSession string
	var pendingPeriod string
	dockPolicy(app, bar.Options.ShowDock)
	menus(app)
	frame := initialFrame()
	log.Println("AppKit ready | creating window")
	win := class("NSWindow").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"), frame, 15, 2, false)
	if win == 0 {
		panic("AppKit failed to create the main window")
	}
	win.Send(sel("setReleasedWhenClosed:"), false)
	win.Send(sel("setContentMinSize:"), size{W: 910, H: 568})
	win.Send(sel("setTitle:"), ns("QuotaPort"))
	win.Send(sel("center"))
	log.Println("window created")
	framework("WebKit")
	var web objc.ID
	var bootStarted, firstReady, openPreferences bool
	requestUsage := func(cmd usageCommand) {
		select {
		case usageRequests <- cmd:
		default:
			runJS(web, usageMessage(Fields{"error": "本机统计正在处理其他操作，请稍后重试"}, nil).script)
		}
	}
	openUsage := func() {
		if pendingPeriod != "" && bootStarted && firstReady {
			if pendingPeriod == "models" {
				runJS(web, "window.showModels?.()")
			} else if pendingSession != "" {
				id, _ := json.Marshal(pendingSession)
				runJS(web, "window.showLiveSession?.("+string(id)+")")
				pendingSession = ""
			} else {
				runJS(web, "window.showUsage?.('"+pendingPeriod+"')")
			}
			pendingPeriod = ""
		}
	}
	var lastProgress time.Time
	var currentPrefs Preferences
	var cardHistory []cardEntry
	// All AppKit operations and delegate callbacks below execute on the main thread.
	show := func() {
		bar.close()
		if objc.Send[bool](win, sel("isMiniaturized")) {
			win.Send(sel("deminiaturize:"), objc.ID(0))
		}
		app.Send(sel("activateIgnoringOtherApps:"), true)
		win.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
		if bootStarted {
			web.Send(sel("evaluateJavaScript:completionHandler:"), ns("window.quotaDidShow?.()"), objc.ID(0))
		}
	}
	var mu sync.Mutex
	var cancel context.CancelFunc
	requests := make(chan Request, 8)
	start := func(r Request) {
		if bar.Busy {
			return
		}
		updates.writing = r.Action == "cardUse" || r.Action == "accountStatus" || r.Action == "accountSchedule" || r.Action == "cardResolve"
		bar.Busy = true
		bar.Progress = ""
		if r.Action == "refresh" || r.Action == "connect" {
			bar.Message = ""
		}
		if r.Action == "refresh" && bootStarted {
			postView(web, Fields{"event": "refreshing"})
		}
		bar.publish(false)
		requests <- r
	}
	checkAlerts := func(observe, force bool) {
		previous, oldDates := bar.Outlook, bar.Expiring
		now := time.Now().Unix()
		n := book.review(&bar.trayState, now, observe)
		due, firstDue := credits.review(&bar.trayState, now, !force)
		if bootStarted && (force || !reflect.DeepEqual(previous, bar.Outlook) || !reflect.DeepEqual(oldDates, bar.Expiring)) {
			postView(web, Fields{"event": "outlook", "outlook": bar.Outlook, "expiring": bar.Expiring})
		}
		if due > 0 {
			sendAlert("cards", "重置卡即将到期", fmt.Sprintf("%d 张重置卡将在 7 天内到期，最早于 %s 到期。打开「账号额度」查看。", due, time.Unix(firstDue, 0).Format("01/02 15:04")))
		}
		if n > 0 {
			sendAlert("week", "周额度使用提醒", fmt.Sprintf("%d 个账号受 5h 窗口限制，周额度可能用不完。打开「账号额度」查看。", n))
		}
	}
	pulse := func(_ objc.ID, _ objc.SEL, _ objc.ID) {
		checkAlerts(false, false)
		bar.ProbeIssues = probes.issues(time.Now())
		if bar.due(time.Now().Unix()) {
			start(Request{Action: "refresh"})
		}
		bar.publish(false)
	}
	openSettings := func() {
		show()
		if !firstReady || !bootStarted {
			openPreferences = true
			return
		}
		bar.appearance(web, false, "")
		runJS(web, "window.openPreferences?.()")
	}
	sendCard := func(reply *cardReply) {
		target := web
		if reply.Panel {
			target = bar.view
		}
		raw, err := json.Marshal(reply)
		if err == nil {
			runJS(target, "window.receiveCard?.("+string(raw)+")")
		}
	}
	onMessage := func(_ objc.ID, _ objc.SEL, _ objc.ID, msg objc.ID) {
		if !objc.Send[bool](msg.Send(sel("frameInfo")), sel("isMainFrame")) {
			return
		}
		// Only the bundled loadHTMLString document may call the bridge.
		source := msg.Send(sel("webView"))
		if source == 0 || (source != web && source != bar.view) {
			return
		}
		url := source.Send(sel("URL"))
		if url != 0 {
			address := objc.Send[string](url.Send(sel("absoluteString")), sel("UTF8String"))
			if address != "" && address != "about:blank" {
				return
			}
		}
		body := msg.Send(sel("body"))
		if !objc.Send[bool](body, sel("isKindOfClass:"), class("NSString")) {
			return
		}
		var r MenuRequest
		s := objc.Send[string](body, sel("UTF8String"))
		if len(s) > 2<<20 || json.Unmarshal([]byte(s), &r) != nil || (len(s) > 16384 && r.Action != "usageSave" && r.Action != "usageRebuild") {
			return
		}
		if updates.handle(r, source == bar.view) {
			return
		}
		if r.Action == "accountStatus" || r.Action == "accountSchedule" {
			if bar.Busy || bar.Demo || !bar.Connected || r.OperationMark == "" {
				return
			}
			if bootStarted {
				postView(web, Fields{"event": "remoteBusy"})
			}
			start(r.Request)
			return
		}
		if r.Action == "cardPreview" || r.Action == "cardUse" || r.Action == "cardResolve" {
			r.Panel = source == bar.view
			if bar.Busy || bar.Demo || (r.Panel && r.Action == "cardResolve") {
				sendCard(&cardReply{Panel: r.Panel, Status: "failed", Note: "演示模式或正在同步，未提交用卡请求"})
				return
			}
			if bootStarted {
				postView(web, Fields{"event": "cardBusy"})
			}
			start(r.Request)
			return
		}
		if r.Action == "foldSites" {
			if bar.Demo {
				return
			}
			next := bar.Options.foldSites(bar.Sites, r.SiteIDs, r.Collapse)
			failed := next.save(optionsPath) != nil
			bar.Options = next
			if bootStarted {
				postView(web, Fields{"event": "foldSites", "collapsed": next.Collapsed, "saveFailed": failed})
			}
			bar.FoldSaveFailed = failed
			bar.publish(true)
			return
		}
		if source == bar.view {
			switch r.Action {
			case "statistics":
				if bar.Connected && !bar.Demo {
					start(Request{Action: "statistics", EnabledOnly: r.EnabledOnly, RoutingOnly: r.RoutingOnly})
				}
			case "panelHeight", "quotaHeight":
				if bar.Options.TokenTab == (r.Action == "panelHeight") && r.Height >= 200 {
					if bar.Options.TokenTab {
						bar.tokenHeight = r.Height
					} else {
						bar.quotaMeasured = r.Height
					}
					if bar.shown() {
						bar.resize()
					}
				}
			case "panelReady":
				bar.loaded = true
				bar.publish(true)
			case "close":
				bar.close()
			case "main":
				show()
				runJS(web, "window.showQuota?.()")
			case "modelMain":
				show()
				pendingSession = ""
				pendingPeriod = "models"
				openUsage()
			case "usageMain":
				pendingSession = ""
				if r.Session != "" && bar.Sessions != nil {
					for _, list := range [][]sessionItem{bar.Sessions.Active, bar.Sessions.Recent} {
						for _, item := range list {
							if item.ID == r.Session {
								pendingSession = r.Session
							}
						}
					}
				}
				show()
				pendingPeriod = "today"
				switch r.Period {
				case "week", "month", "all":
					pendingPeriod = r.Period
				}
				openUsage()
			case "usageRefresh":
				requestUsage(usageCommand{Action: r.Action})
			case "tabTokens", "tabQuota":
				bar.Options.TokenTab = r.Action == "tabTokens"
				bar.resize()
				_ = bar.Options.save(optionsPath)
			case "settings":
				openSettings()
			case "quit":
				app.Send(sel("terminate:"), objc.ID(0))
			case "refresh":
				if bar.Connected {
					start(Request{Action: "refresh", Site: r.Site})
				} else {
					openSettings()
				}
			}
			return
		}
		switch r.Action {
		case "artRead", "artExport", "artRemove":
			if source != web || !r.Probe.Confirm {
				return
			}
			message, data := probes.artAction(r.Action, r.Probe.ReportRef, filepath.Join(home, "Downloads"))
			args, _ := json.Marshal([]any{r.Probe.ReportRef, message, data})
			runJS(web, "window.artResponse?.(..."+string(args)+")")
			if r.Action == "artRemove" {
				runJS(web, probes.script())
			}
			return
		case "auditRead", "auditOpen", "auditJSON", "auditMD":
			ref := r.Probe.ReportRef
			if !r.Probe.Confirm || !reportPattern.MatchString(ref) {
				return
			}
			x, e := probes.report(ref)
			message := errReport.Error()
			var data json.RawMessage
			if e == nil {
				switch r.Action {
				case "auditRead":
					data = x.Data
					message = "本地脱敏报告 · 不联网"
				case "auditOpen":
					message = "原报告已过期或链接不可信，未打开"
					if link := x.trustedLink(time.Now()); link != "" {
						if objc.Send[bool](class("NSWorkspace").Send(sel("sharedWorkspace")), sel("openURL:"), class("NSURL").Send(sel("URLWithString:"), ns(link))) {
							message = "已交给系统浏览器"
						} else {
							message = "浏览器未能打开报告"
						}
					}
				default:
					message = "导出失败，请检查下载文件夹权限"
					if home, err := os.UserHomeDir(); err == nil {
						if name, err := x.exportFile(filepath.Join(home, "Downloads"), r.Action == "auditMD"); err == nil {
							message = "已导出至下载文件夹 · " + name
						}
					}
				}
			}
			args, _ := json.Marshal([]any{ref, message, data})
			runJS(web, "window.auditResponse?.(..."+string(args)+")")
			return
		case "auditDocs", "auditSource":
			link := "https://chanshui.dev/docs"
			if r.Action == "auditSource" {
				link = "https://github.com/kiss-kedaya/chanshui"
			}
			class("NSWorkspace").Send(sel("sharedWorkspace")).Send(sel("openURL:"), class("NSURL").Send(sel("URLWithString:"), ns(link)))
			return
		case "auditCopy":
			board := class("NSPasteboard").Send(sel("generalPasteboard"))
			board.Send(sel("clearContents"))
			ok := objc.Send[bool](board, sel("setString:forType:"), ns(windowPrompt()), ns("public.utf8-plain-text"))
			runJS(web, fmt.Sprintf("window.auditCopied?.(%t)", ok))
			return
		case "quickRead":
			runJS(web, probes.quickRead(r.Probe.ReportRef))
			return
		case "quickSave", "quickDelete", "nativeReview", "nativeForget", "auditVerify", "auditResume", "windowCheckAdmin", "windowCheckUser", "windowBrowse", "windowLogin", "windowSavedLogin", "windowEraseLogin", "windowOTP", "windowDismiss", "windowForget", "windowStart", "windowPreview", "windowPing", "windowRecover", "probeCancel", "probeClear":
			probes.handle(r.Action, r.Probe)
			runJS(web, probes.script())
			bar.ProbeIssues = probes.issues(time.Now())
			bar.publish(true)
			return
		case "usageSave", "usageClear", "usageRefresh", "usageRebuild", "usageExport", "usagePrices":
			requestUsage(usageCommand{Action: r.Action, Config: r.Usage, Filter: r.Filter})
			return
		case "boot":
			bootStarted = true
			runJS(web, probes.script())
			checkAlerts(false, true)
			if latestUsage != "" {
				runJS(web, latestUsage)
			}
			if latestSessions != "" {
				runJS(web, latestSessions)
			}
			log.Println("dashboard script started")
			bar.appearance(web, false, "")
			if firstReady {
				postView(web, Fields{"event": "ready", "prefs": currentPrefs, "cardHistory": cardHistory, "sites": bar.Sites, "notes": bar.Notes, "hasKey": bar.Connected, "native": true})
				if bar.Connected || bar.At != 0 {
					postView(web, Fields{"event": "snapshot", "rows": bar.Rows, "sites": bar.Sites, "notes": bar.Notes, "hasKey": bar.Connected, "prefs": currentPrefs, "time": bar.At, "warning": bar.Message})
				}
				if bar.Busy {
					postView(web, Fields{"event": "refreshing"})
				}
				if bar.Message != "" && bar.At == 0 {
					postView(web, Fields{"event": "failure", "message": bar.Message})
				}
				openUsage()
				if openPreferences {
					openPreferences = false
					openSettings()
				}
			}
			return
		case "quit":
			app.Send(sel("terminate:"), objc.ID(0))
			return
		case "menuRead":
			bar.appearance(web, false, "")
			return
		case "menuSave":
			r.Options.TokenTab = bar.Options.TokenTab
			r.Options.Collapsed = bar.Options.Collapsed
			if r.Options.save(optionsPath) != nil {
				bar.appearance(web, false, "菜单栏设置保存失败")
				return
			}
			previous := bar.Options
			bar.Options = r.Options
			if (!previous.CardNotify && bar.Options.CardNotify) || (!previous.WeekNotify && bar.Options.WeekNotify) || (!previous.SessionNotify && bar.Options.SessionNotify) {
				authorizeAlerts()
			}
			if !previous.SessionNotify && bar.Options.SessionNotify {
				activityAlerts.started = time.Now().Unix() + 1
			}
			checkAlerts(false, true)
			if previous.ShowDock != bar.Options.ShowDock {
				dockPolicy(app, bar.Options.ShowDock)
				show()
			}
			problem := bar.setLogin(r.Login)
			bar.publish(true)
			bar.appearance(web, true, problem)
			return
		case "demo":
			if !bar.Connected && !bar.Busy && len(r.Rows) <= 10 {
				bar.EnabledOnly, bar.RoutingOnly = r.EnabledOnly, r.RoutingOnly
				bar.Rows = r.Rows
				bar.Sites = r.Sites
				bar.Demo = true
				bar.Notes = r.Notes
				bar.At = time.Now().Unix()
				bar.Message = ""
				checkAlerts(false, true)
				bar.publish(true)
			}
			return
		case "importKey", "statistics", "connect", "toggle", "test", "general", "refresh", "forget", "note", "cancel":
		default:
			return
		}
		if r.Action == "cancel" {
			mu.Lock()
			if cancel != nil {
				cancel()
			}
			mu.Unlock()
			return
		}
		start(r.Request)
	}
	deliver := func(_ objc.ID, _ objc.SEL, message objc.ID) {
		raw := objc.Send[string](message, sel("UTF8String"))
		var e incoming
		if json.Unmarshal([]byte(raw), &e) != nil {
			return
		}
		if e.Event == "ready" || e.Event == "snapshot" || e.Event == "partial" {
			currentPrefs = e.Prefs
			if bootStarted {
				runJS(web, probes.quickSitesScript())
			}
		}
		if e.Event == "forgotten" {
			currentPrefs = Preferences{Minutes: 5}
			if bootStarted {
				runJS(web, "window.quickOrigins?.({})")
			}
		}
		if e.CardHistory != nil {
			cardHistory = e.CardHistory
		}
		bar.accept(e, time.Now().Unix())
		if !bar.Busy {
			updates.writing = false
		}
		if e.Event == "forgotten" || (e.Event == "snapshot" && e.Reason == "forget") {
			bar.Options.retainSites(currentPrefs.Sites)
			bar.FoldSaveFailed = bar.Options.save(optionsPath) != nil
			if bootStarted {
				postView(web, Fields{"event": "foldSites", "collapsed": bar.Options.Collapsed, "saveFailed": bar.FoldSaveFailed})
			}
		}
		if e.Event == "forgotten" {
			book.clear()
		} else if e.Event == "snapshot" && e.Reason == "forget" {
			book.retainSites(e.Prefs.Sites)
		}
		if e.Event == "snapshot" || e.Event == "partial" || e.Event == "forgotten" {
			checkAlerts(e.Event == "snapshot", false)
		}
		if e.Event == "progress" && e.Done != e.Total && time.Since(lastProgress) < 200*time.Millisecond {
			return
		}
		if e.Event == "progress" {
			lastProgress = time.Now()
		}
		if e.Event == "ready" {
			firstReady = true
			if bootStarted {
				postView(web, Fields{"event": "ready", "prefs": e.Prefs, "cardHistory": cardHistory, "sites": e.Sites, "warning": e.Warning, "notes": e.Notes, "hasKey": e.HasKey, "native": true})
			}
			missing := false
			for _, site := range e.Sites {
				missing = missing || site.Missing
			}
			if !e.HasKey || missing || bar.Options.ShowMain || bar.item == 0 {
				show()
			}
			openUsage()
			if openPreferences && bootStarted {
				openPreferences = false
				openSettings()
			}
			if e.HasKey {
				start(Request{Action: "refresh"})
			}
		} else if bootStarted {
			if e.CardReply != nil {
				// Keep the one-use confirmation ticket in its originating view.
				postView(web, Fields{"event": e.Event, "reason": e.Reason, "prefs": e.Prefs,
					"hasKey": e.HasKey, "sites": e.Sites, "rows": e.Rows, "notes": e.Notes,
					"time": e.Time, "warning": e.Warning, "cardHistory": e.CardHistory})
			} else {
				runJS(web, "window.receive?.("+raw+")")
			}
		}
		bar.publish(e.Event != "progress")
		if e.CardReply != nil {
			sendCard(e.CardReply)
		}
	}
	launch := func(self objc.ID, _ objc.SEL, _ objc.ID) {
		bar.install(self)
		updates.start(self, web, appDir, &bar)
		go monitorUsage(appDir, home, usageRequests, usageReplies)
		class("NSTimer").Send(sel("scheduledTimerWithTimeInterval:target:selector:userInfo:repeats:"), float64(0.5), self, sel("readUsage:"), objc.ID(0), true)
		// Monitoring must not depend on timers or script execution in a hidden WKWebView.
		start(Request{Action: "boot"})
		if bar.item != 0 && bar.item.Send(sel("button")) != 0 {
			log.Println("menu bar item created")
		} else {
			dockPolicy(app, true)
			show()
		}
		if bar.Options.ShowMain {
			show()
		}
		web.Send(sel("loadHTMLString:baseURL:"), ns(document()), objc.ID(0))
		self.Send(sel("performSelector:withObject:afterDelay:"), sel("checkDashboard:"), objc.ID(0), float64(15))
		class("NSTimer").Send(sel("scheduledTimerWithTimeInterval:target:selector:userInfo:repeats:"), float64(10), self, sel("checkQuotas:"), objc.ID(0), true)
	}
	check := func(_ objc.ID, _ objc.SEL, _ objc.ID) {
		if bootStarted || !objc.Send[bool](win, sel("isVisible")) {
			return
		}
		log.Println("dashboard startup timed out")
		alert := class("NSAlert").Send(sel("new"))
		alert.Send(sel("setMessageText:"), ns("QuotaPort 界面加载超时"))
		alert.Send(sel("setInformativeText:"), ns("请退出并重新打开应用。若仍无法加载，可查看 ~/Library/Logs/QuotaPort/launch.log。"))
		alert.Send(sel("runModal"))
		alert.Send(sel("release"))
	}
	var protocols []*objc.Protocol
	for _, name := range []string{"WKScriptMessageHandler", "NSApplicationDelegate", "NSPopoverDelegate", "WKNavigationDelegate"} {
		if p := objc.GetProtocol(name); p != nil {
			protocols = append(protocols, p)
		}
	}
	cls, err := objc.RegisterClass("QuotaPortDelegate", objc.GetClass("NSObject"), protocols, nil, append(updates.methods(), []objc.MethodDef{
		{Cmd: sel("userContentController:didReceiveScriptMessage:"), Fn: onMessage},
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, source objc.ID) {
			if source == bar.view {
				bar.loaded = false
				source.Send(sel("loadHTMLString:baseURL:"), ns(panelDocument()), objc.ID(0))
			}
			if source == web {
				bootStarted = false
				source.Send(sel("loadHTMLString:baseURL:"), ns(document()), objc.ID(0))
			}
		}},
		{Cmd: sel("deliver:"), Fn: deliver},
		{Cmd: sel("applicationDidFinishLaunching:"), Fn: launch},
		{Cmd: sel("togglePanel:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { bar.toggle(); pulse(0, 0, 0) }},
		{Cmd: sel("popoverDidClose:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			bar.lastClosed = time.Now()
			if bar.loaded && bar.Options.TokenTab {
				runJS(bar.view, "window.resetTokenPanel?.()")
			}
		}},
		{Cmd: sel("checkQuotas:"), Fn: pulse},
		{Cmd: sel("readUsage:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			updates.tick()
			probes.expireNative(time.Now().Unix())
			if bootStarted {
				if js := probes.pulseScript(); js != "" {
					runJS(web, js)
				}
			}
			for {
				select {
				case e := <-probes.events:
					if probes.receive(e) && bar.Usage != nil && bar.Usage.ModelNotify {
						sendAlert("modelProbe", "模型检测需复核", "请在「模型检测」查看渠道及证据详情。")
					}
					if e.step == 0 {
						bar.ProbeIssues = probes.issues(time.Now())
						bar.publish(true)
					}
					if bootStarted {
						runJS(web, probes.script())
					}
				case result := <-usageReplies:
					if result.sessions != nil {
						bar.Sessions = result.sessions
						if bar.Options.SessionNotify {
							waiting, done := activityAlerts.update(result.sessions, time.Now().Unix())
							if waiting > 0 {
								sendAlert("waiting", "AI 会话等待输入", fmt.Sprintf("%d 个会话需要你回答。打开「Token 用量」查看。", waiting))
							}
							if done > 0 {
								sendAlert("done", "AI 本轮任务已完成", fmt.Sprintf("%d 个会话已结束本轮任务。", done))
							}
						}
						latestSessions = result.script
						bar.publish(true)
					}
					if result.panel != nil {
						p := result.panel
						if p.ModelNotify && bar.Usage != nil && !bar.Usage.ModelNotify {
							authorizeAlerts()
						}
						if p.ModelNotify && p.ModelLatest > modelWatermark {
							sendAlert("modelChange", "会话参数发生变化", "发现没有匹配设置记录的变化。打开「模型检测」查看。")
						}
						modelWatermark = max(modelWatermark, p.ModelLatest)
						bar.Usage = result.panel
						latestUsage = result.script
						bar.publish(true)
					}
					if bootStarted {
						runJS(web, result.script)
					}
					if result.export != "" {
						class("NSWorkspace").Send(sel("sharedWorkspace")).Send(sel("selectFile:inFileViewerRootedAtPath:"), ns(result.export), ns(""))
					}
				default:
					return
				}
			}
		}},
		{Cmd: sel("checkDashboard:"), Fn: check},
		{Cmd: sel("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ bool) bool {
			if firstReady {
				show()
			}
			return false
		}},
		{Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return false }},
	}...))
	if err != nil {
		panic(err)
	}
	delegate := objc.ID(cls).Send(sel("new"))
	app.Send(sel("setDelegate:"), delegate)
	web = newWebView(delegate, "quota", frame)
	win.Send(sel("setContentView:"), web)
	log.Println("web view created")
	ctrl := Controller{Path: filepath.Join(appDir, "settings.json"), Vault: newLocalVault(appDir), LegacyRead: readLegacyKey}
	// WebKit is main-thread only. performSelector retains its argument until delivery.
	ctrl.Notify = func(event Fields) {
		if _, ok := event["prefs"]; ok {
			d := ctrl.probeDirectory()
			probes.directory.Store(&d)
		}
		if event.str("event") == "ready" {
			log.Println("preferences loaded | sending initial view")
		}
		data, e := json.Marshal(event)
		if e != nil {
			return
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p := class("NSAutoreleasePool").Send(sel("new"))
		defer p.Send(sel("drain"))
		delegate.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("deliver:"), ns(string(data)), false)
	}
	go func() {
		for r := range requests {
			ctx, stop := context.WithCancel(context.Background())
			mu.Lock()
			cancel = stop
			mu.Unlock()
			ctrl.handle(ctx, r)
			stop()
			mu.Lock()
			cancel = nil
			mu.Unlock()
		}
	}()
	log.Println("starting event loop")
	app.Send(sel("run"))
	runtime.KeepAlive(bar.item)
}
