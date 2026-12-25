package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/jrdyangtao/QuotaPort/release"
)

type updateResult struct {
	item        release.Item
	downloading bool
	err         error
}

// All state and Objective-C messages stay on the AppKit thread. Workers
// capture immutable request arguments and only send results back.
type updateManager struct {
	probeBusy func() bool
	updateState
	path, cache                   string
	bar                           *menuBar
	web                           objc.ID
	native, controller            objc.ID
	results                       chan updateResult
	item                          release.Item
	first, writing, pending, auto bool
	last                          time.Time
}

func (u *updateManager) start(delegate, web objc.ID, dir string, bar *menuBar) {
	u.path = filepath.Join(dir, "updates.json")
	u.cache = filepath.Join(dir, "Updates", release.Image)
	u.bar, u.web = bar, web
	u.results = make(chan updateResult, 1)
	u.updatePrefs = readUpdates(u.path)
	u.Current = release.Current
	u.Message = "更新服务暂不可用，请检查安装是否完整"
	exe, e := os.Executable()
	if e != nil {
		return
	}
	framework := filepath.Join(filepath.Dir(exe), "..", "Frameworks", "Sparkle.framework", "Sparkle")
	if _, e = purego.Dlopen(framework, purego.RTLD_GLOBAL|purego.RTLD_LAZY); e != nil {
		log.Println("Sparkle unavailable")
		return
	}
	u.controller = class("SPUStandardUpdaterController").Send(sel("alloc")).Send(sel("initWithStartingUpdater:updaterDelegate:userDriverDelegate:"), false, delegate, objc.ID(0))
	u.native = u.controller.Send(sel("updater"))
	if u.native == 0 || !objc.Send[bool](u.native, sel("startUpdater:"), objc.ID(0)) {
		return
	}
	log.Println("Sparkle ready")
	u.Supported = true
	u.first = true
	if u.Checked == 0 || u.Checked > time.Now().Unix() {
		u.last = time.Now()
	}
	u.Message = "可手动检查更新"
	if !u.Options.OnQuit && objc.Send[bool](u.native, sel("automaticallyDownloadsUpdates")) {
		u.native.Send(sel("setAutomaticallyDownloadsUpdates:"), false)
	}
}
func (u *updateManager) publish() {
	if u.bar == nil {
		return
	}
	postView(u.web, Fields{"event": "updates", "updates": u.updateState})
	v := u.Available
	if u.Armed {
		v = ""
	}
	if u.hidden(u.item.Build, time.Now()) {
		v = ""
	}
	if u.bar.Update != v {
		u.bar.Update = v
		u.bar.publish(true)
	}
}
func (u *updateManager) persist() {
	if u.updatePrefs.save(u.path) != nil {
		u.Message = "更新偏好未能保存，请检查目录权限"
	}
}
func (u *updateManager) check() {
	if !u.Supported || u.Busy || u.Armed {
		return
	}
	u.first = false
	u.last = time.Now()
	u.Busy = true
	u.Message = "正在检查 GitHub 更新…"
	u.publish()
	go func(beta bool) {
		item, err := latestUpdate(beta)
		u.results <- updateResult{item: item, err: err}
	}(u.Options.Beta)
}
func (u *updateManager) download() {
	u.Busy = true
	u.Message = "正在后台下载并验证签名…"
	go func(item release.Item, path string) {
		e := cacheUpdate(context.Background(), item, path)
		u.results <- updateResult{item: item, downloading: true, err: e}
	}(u.item, u.cache)
}
func (u *updateManager) finish(r updateResult) {
	u.Busy = false
	if r.err != nil {
		if r.downloading {
			u.Message = "下载或验签失败，未安装更新，可重试"
		} else {
			u.Message = "无法获取或验证更新清单，请稍后重试"
		}
		return
	}
	if r.downloading {
		u.Ready = true
		u.Message = "下载完成，已验证更新签名"
	} else {
		u.Checked = time.Now().Unix()
		u.persist()
		u.item = r.item
		u.Ready = false
		u.Available, u.Notes = "", ""
		if r.item.Build <= u.Current.Build {
			u.Message = "已是最新版本"
			_ = os.Remove(u.cache)
			return
		}
		u.Available, u.Notes = r.item.Version.Version, r.item.Notes
		u.Message = "发现新版本 " + u.Available
		if u.hidden(u.item.Build, time.Now()) {
			u.Message = "已暂停此版本提醒"
			return
		}
		if u.Options.Download && !u.Options.OnQuit {
			u.download()
			return
		}
	}
	if u.Options.OnQuit {
		u.pending, u.auto = true, true
	}
}
func (u *updateManager) tick() {
	if !u.Supported {
		return
	}
	now := time.Now()
	select {
	case r := <-u.results:
		u.finish(r)
		u.publish()
	default:
	}
	if u.Later != 0 && now.Unix() >= u.Later {
		u.Later = 0
		u.persist()
		u.publish()
	}
	if u.pending && !u.writing && !u.Busy && objc.Send[bool](u.native, sel("canCheckForUpdates")) {
		u.pending = false
		u.Busy = true
		u.Message = "正在启动安装程序…"
		u.publish()
		if u.auto {
			u.native.Send(sel("setAutomaticallyDownloadsUpdates:"), true)
			u.native.Send(sel("checkForUpdatesInBackground"))
		} else {
			class("NSApplication").Send(sel("sharedApplication")).Send(sel("activateIgnoringOtherApps:"), true)
			u.native.Send(sel("checkForUpdates"))
		}
		return
	}
	if !u.pending && !u.Busy && !u.writing && !u.Armed && u.due(now, u.first, u.last) {
		u.check()
	}
	if !u.writing {
		u.first = false
	}
}
func (u *updateManager) handle(r MenuRequest, panel bool) bool {
	if panel && r.Action != "updateInstall" {
		return false
	}
	switch r.Action {
	case "updatesRead":
	case "updateLink":
		link, ok := map[string]string{"home": "", "releases": "/releases", "issues": "/issues"}[r.Link]
		if ok {
			class("NSWorkspace").Send(sel("sharedWorkspace")).Send(sel("openURL:"), class("NSURL").Send(sel("URLWithString:"), ns(release.Project+link)))
		}
	case "updatesSave":
		if !u.Busy && !u.Armed && r.UpdateOptions != nil && r.UpdateOptions.valid() {
			old := u.Options
			u.Options = *r.UpdateOptions
			if old.OnQuit != u.Options.OnQuit {
				u.native.Send(sel("setAutomaticallyDownloadsUpdates:"), u.Options.OnQuit)
			}
			u.Message = "更新设置已保存"
			u.persist()
			if old.Beta != u.Options.Beta || u.Available != "" && (old.Download != u.Options.Download || old.OnQuit != u.Options.OnQuit) {
				u.Available, u.Notes = "", ""
				u.pending = false
				u.Ready = false
				u.check()
			}
		}
	case "updateCheck":
		if !u.Busy && !u.Armed {
			u.Skipped, u.Later = 0, 0
			u.persist()
			u.check()
		}
	case "updateSkip", "updateLater":
		if u.Available != "" && !u.Armed && !u.Busy {
			u.pending = false
			if r.Action == "updateSkip" {
				u.Skipped = u.item.Build
				u.Message = "已跳过此版本"
			} else {
				u.Later = time.Now().Add(24 * time.Hour).Unix()
				u.Message = "将在明天提醒"
			}
			u.persist()
		}
	case "updateInstall":
		if u.Supported && !u.Busy && u.Available != "" {
			u.bar.close()
			u.pending, u.auto = true, false
			u.Message = "等待当前操作完成…"
			u.tick()
		}
	default:
		return false
	}
	u.publish()
	return true
}
func (u *updateManager) methods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("applicationShouldTerminate:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) uint64 {
			if u.writing || u.probeBusy != nil && u.probeBusy() {
				return 0
			}
			return 1
		}},
		{Cmd: sel("feedURLStringForUpdater:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) objc.ID { return ns(u.item.Feed()) }},
		{Cmd: sel("allowedChannelsForUpdater:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) objc.ID {
			if u.Options.Beta {
				return class("NSSet").Send(sel("setWithObject:"), ns("beta"))
			}
			return class("NSSet").Send(sel("set"))
		}},
		{Cmd: sel("updater:willDownloadUpdate:withRequest:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, item, request objc.ID) {
			// Sparkle always authenticates the signed enclosure, including cached files.
			target := objc.Send[string](item.Send(sel("fileURL")).Send(sel("absoluteString")), sel("UTF8String"))
			if u.Ready && target == u.item.URL() {
				if st, e := os.Lstat(u.cache); e == nil && st.Mode().IsRegular() && st.Size() == u.item.Length {
					request.Send(sel("setURL:"), class("NSURL").Send(sel("fileURLWithPath:"), ns(u.cache)))
				}
			}
		}},
		{Cmd: sel("updater:userDidMakeChoice:forUpdate:state:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, choice int64, _ objc.ID, _ objc.ID) {
			if choice == 0 {
				u.Skipped = u.item.Build
				u.Message = "已跳过此版本"
				u.persist()
			} else if choice == 2 {
				u.Message = "更新已推迟"
			}
			u.publish()
		}},
		{Cmd: sel("updater:willInstallUpdateOnQuit:immediateInstallationBlock:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ objc.ID, _ objc.ID) bool {
			u.Armed = true
			u.Busy = false
			u.Ready = true
			u.Message = "更新已就绪，将在退出时安装"
			u.publish()
			return false
		}},
		{Cmd: sel("updater:didFinishUpdateCycleForUpdateCheck:error:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ int64, err objc.ID) {
			u.Busy = false
			if err != 0 {
				code := int64(err.Send(sel("code")))
				if code == 1001 {
					u.Message = "已是最新版本"
					u.Available = ""
				} else {
					u.Message = "更新未完成，请重试或查看发布页"
					u.Ready = false
					u.Armed = false
				}
			} else if !u.Armed && u.Message == "正在启动安装程序…" {
				u.Message = "可稍后安装"
			}
			u.publish()
		}},
	}
}
