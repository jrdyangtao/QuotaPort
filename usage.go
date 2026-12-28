package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"
)

type usageFilter struct {
	Start, End, Tool, Model, Project, Session, Chat string
	ByProject                                       bool
}
type usageCommand struct {
	Action string
	Config UsageConfig
	Filter usageFilter
}
type usageUpdate struct {
	sessions       *sessionFeed
	panel          *usagePanel
	script, export string
}

func usageMessage(data Fields, panel *usagePanel) usageUpdate {
	raw, _ := json.Marshal(data)
	return usageUpdate{panel: panel, script: "window.receiveUsage?.(" + string(raw) + ")"}
}

// One serial owner for SQLite and all cursor state. The UI polls a small
// result queue without waiting for a scan, DNS, or site synchronization.
func monitorUsage(dir, home string, requests <-chan usageCommand, replies chan<- usageUpdate) {
	monitorPricedUsage(dir, home, requests, replies, getPriceFeed)
}

func monitorPricedUsage(dir, home string, requests <-chan usageCommand, replies chan<- usageUpdate, get priceFetcher) {
	defer func() {
		if recover() != nil {
			replies <- usageMessage(Fields{"error": "本机用量服务已暂停，请重新打开应用"}, &usagePanel{Error: "本机用量服务已暂停"})
		}
	}()
	u, err := initIndex(dir, home)
	if err != nil {
		replies <- usageMessage(Fields{"error": err.Error()}, &usagePanel{Error: err.Error()})
		return
	}
	defer u.db.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var retry time.Time
	var generation int
	type completedSync struct {
		priceResult
		generation int
	}
	ready := make(chan completedSync, 1)
	var stopSync context.CancelFunc
	resetSync := func() {
		if stopSync != nil {
			stopSync()
		}
		generation++
		u.book.Busy = false
		retry = time.Time{}
	}
	startSync := func(manual bool) bool {
		now := time.Now()
		if get == nil || !manual && now.Before(retry) {
			return false
		}
		job := u.book.due(u.config, now, manual)
		if !job.Prices && !job.FX {
			return false
		}
		u.book.Busy = true
		u.book.Problem = ""
		retry = now.Add(30 * time.Minute)
		sub, stop := context.WithCancel(ctx)
		stopSync = stop
		go func(id int) {
			defer stop()
			result := downloadRates(sub, job, get)
			select {
			case ready <- completedSync{result, id}:
			case <-sub.Done():
			}
		}(generation)
		return true
	}
	var latest *usageSnapshot
	var tracker sessionTracker
	var previous *sessionFeed
	u.syncOrca(true)
	sendSessions := func() {
		feed := tracker.poll(u, time.Now())
		if previous != nil && reflect.DeepEqual(*previous, feed) {
			return
		}
		previous = &feed
		raw, _ := json.Marshal(feed)
		replies <- usageUpdate{sessions: previous, script: "window.receiveSessions?.(" + string(raw) + ")"}
	}
	sessionsTick := time.NewTicker(2 * time.Second)
	defer sessionsTick.Stop()
	orcaTick := time.NewTicker(10 * time.Second)
	defer orcaTick.Stop()
	tick := time.NewTicker(8 * time.Second)
	defer tick.Stop()
	var lastDay string
	var nextExpiry int64
	var failed bool
	progress := func(done, total int) {
		if latest != nil {
			return
		}
		select {
		case replies <- usageMessage(Fields{"progress": fmt.Sprintf("索引中 · %d / %d", done, total)}, nil):
		default:
		}
	}
	publish := func(msg string) {
		t := time.Now()
		lastDay = t.Format(time.DateOnly)
		latest = u.snapshot(t)
		nextExpiry = 0
		for _, row := range latest.Models {
			for _, c := range row.Changes {
				expiry := c.At + int64(24*time.Hour/time.Millisecond)
				if !c.Applied && expiry >= t.UnixMilli() && (nextExpiry == 0 || expiry < nextExpiry) {
					nextExpiry = expiry
				}
			}
		}
		if !u.config.DisableSessions && !u.config.Paused {
			tracker.index(latest)
		}
		replies <- usageMessage(Fields{"data": latest, "message": msg}, latest.panel(t))
	}
	if len(u.events) > 0 || u.config.Paused {
		publish("")
	}
	for first := true; ; first = false {
		var cmd usageCommand
		if !first {
			select {
			case result := <-ready:
				if result.generation != generation {
					continue
				}
				u.applyPrices(result.priceResult, time.Now())
				if !failed {
					publish("")
				}
				continue
			case v, ok := <-requests:
				if !ok {
					return
				}
				cmd = v
			case <-orcaTick.C:
				if !failed && u.syncOrca(false) {
					publish("")
					sendSessions()
				}
				continue
			case <-sessionsTick.C:
				if !failed && latest != nil {
					sendSessions()
				}
				continue
			case <-tick.C:
			}
		}
		var msg string
		err = nil
		switch cmd.Action {
		case "usagePrices":
			startSync(true)
			publish("")
			continue
		case "usageClear":
			err = u.save(u.config, true)
			if err == nil {
				resetSync()
			}
			msg = "已清除本机统计并暂停监测，原始日志保持不变"
		case "usageSave", "usageRebuild":
			prev := u.config
			err = u.save(cmd.Config, false)
			if err == nil && (prev.Currency != u.config.Currency || prev.AutoPrices != u.config.AutoPrices || prev.AutoRate != u.config.AutoRate || prev.Paused != u.config.Paused) {
				resetSync()
			}
			if err == nil {
				tracker = sessionTracker{}
			}
			msg = "用量设置已保存"
		case "usageExport":
			if latest != nil {
				file, e := latest.export(u.db.dir, cmd.Filter)
				if e == nil {
					update := usageMessage(Fields{"message": "CSV 已保存，已在访达中定位文件"}, nil)
					update.export = file
					replies <- update
					continue
				}
			}
			err = errors.New("无法导出 CSV，请检查可用空间或筛选条件")
		}
		if err != nil {
			replies <- usageMessage(Fields{"error": err.Error()}, nil)
			continue
		}
		if cmd.Action != "" {
			u.syncOrca(true)
		}
		changed := false
		if cmd.Action != "usageClear" {
			changed, err = u.scan(cmd.Action == "usageRebuild", progress)
		}
		if err != nil {
			if !failed || cmd.Action != "" {
				replies <- usageMessage(Fields{"error": err.Error()}, &usagePanel{Error: err.Error()})
			}
			failed = true
			previous = nil
			replies <- usageUpdate{sessions: &sessionFeed{}, script: "window.receiveSessions?.({})"}
			continue
		}
		if changed || first {
			u.trackPrices(time.Now())
		}
		if startSync(false) || changed || latest == nil || nextExpiry != 0 && time.Now().UnixMilli() > nextExpiry || failed || cmd.Action != "" || time.Now().Format(time.DateOnly) != lastDay {
			publish(msg)
		}
		failed = false
		sendSessions()
	}
}
func csvValue(s string) string {
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") || strings.HasPrefix(s, "\n") {
		return "'" + s
	}
	for _, r := range strings.TrimSpace(s) {
		if strings.ContainsRune("=+-@", r) {
			return "'" + s
		}
		break
	}
	return s
}
func (s *usageSnapshot) export(dir string, filter usageFilter) (string, error) {
	type day struct {
		tokenTotals
		projects, sessions map[string]bool
	}
	days := map[string]*day{}
	for _, b := range s.Rows {
		if b.Day < filter.Start || filter.End != "" && b.Day > filter.End || filter.Tool != "" && filter.Tool != b.Tool || filter.Model != "" && filter.Model != b.Model || filter.ByProject && filter.Project != s.groupKey(b) || filter.Chat != "" && (s.Orca == nil || s.Orca.Links[b.Session] != filter.Chat) || filter.Session != "" && filter.Session != b.Session {
			continue
		}
		d := days[b.Day]
		if d == nil {
			d = &day{projects: map[string]bool{}, sessions: map[string]bool{}}
			days[b.Day] = d
		}
		d.add(b.tokenTotals)
		d.projects[s.groupKey(b)] = true
		d.sessions[b.Session] = true
	}
	if len(days) == 0 {
		return "", errors.New("empty")
	}
	var keys []string
	for k := range days {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	f, e := os.CreateTemp(dir, "QuotaPort-"+time.Now().Format(time.DateOnly)+"-*.csv")
	if e != nil {
		return "", e
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if _, err := f.WriteString("\ufeff"); err != nil {
		return "", err
	}
	w := csv.NewWriter(f)
	w.UseCRLF = true
	w.Write([]string{"日期", "总 Token", "输入", "缓存读取", "缓存写入", "输出", "推理", "未分类用量", "请求", "会话", "活跃项目", "估算 " + s.Config.Currency, "未计价 Token", "筛选项目", "工具", "模型"})
	project := "全部"
	if filter.ByProject {
		project = s.groupName(filter.Project)
	}
	for _, k := range keys {
		v := days[k]
		price := v.USD
		if s.Config.Currency == "CNY" {
			price *= s.rate()
		}
		amount := fmt.Sprintf("%.6f", price)
		if v.Total == v.Missing {
			amount = ""
		}
		str := fmt.Sprint
		w.Write([]string{k, str(v.Total), str(v.In), str(v.Cached), str(v.Write), str(v.Out), str(v.Reason), str(v.Other), str(v.Requests), str(len(v.sessions)), str(len(v.projects)), amount, str(v.Missing), csvValue(project), csvValue(filter.Tool), csvValue(filter.Model)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	ok = true
	return f.Name(), nil
}
