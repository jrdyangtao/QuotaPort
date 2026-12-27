package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const quickEngine = "quick"
const quickCap = 2048
const quickBuiltin = "dingdong-v1"

var errQuick = errors.New("快速检测配置或题目已变化，请重新选择题目、次数和推理强度")
var credentialText = regexp.MustCompile(`(?i)\b(sk-[a-z0-9_-]{8,}|bearer\s+\S+|eyJ[\w-]+\.[\w-]+\.[\w-]+)`)

type quickQuestion struct {
	ID, Revision, Name, Prompt, Mode, Expected string
}
type quickOptions struct {
	ID, Revision, Effort string
	NonStream            bool `json:",omitempty"`
}
type quickTrial struct {
	MS            int64
	Hit, Saved    bool
	Input, Output int
}
type quickReport struct {
	quickOptions
	Ref, Batch, Name, Mode string
	Group                  int64
	Planned, Hits          int
	Trials                 []quickTrial
	Metadata, RateLimits   int             `json:",omitempty"`
	Quarantine             []isolatedFrame `json:",omitempty"`
	replies                []string
}
type quickBook struct {
	items          []quickQuestion
	note, selected string
	blocked        bool
}

func (q quickQuestion) version() string {
	return identity("quick-1", q.ID, q.Name, q.Prompt, q.Mode, q.Expected)
}
func dingdong() quickQuestion {
	q := quickQuestion{ID: quickBuiltin, Name: "叮咚鸡", Prompt: "叮咚鸡？", Mode: "contains", Expected: "大狗叫"}
	q.Revision = q.version()
	return q
}
func quickNormalize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r) || unicode.In(r, unicode.Cf) || r == 0xfe0f || r == 0xfe0e || r == 0x20e3 {
			return -1
		}
		return r
	}, s)
}
func quickSensitive(text string, secrets ...string) bool {
	if credentialText.MatchString(text) {
		return true
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(text, secret) {
			return true
		}
	}
	return false
}

// Compile patterns with Go's linear-time regexp engine. Never send a matcher,
// name or any expected answer to an inference provider.
func (q quickQuestion) matcher() (func(string) bool, error) {
	if strings.TrimSpace(q.Name) == "" || strings.TrimSpace(q.Prompt) == "" || strings.TrimSpace(q.Expected) == "" ||
		len(q.Name) > 128 || len(q.Prompt) > 2048 || len(q.Expected) > 1024 || strings.ContainsAny(q.Name, "\r\n") ||
		strings.ContainsRune(q.Name+q.Prompt+q.Expected, 0) {
		return nil, errors.New("请填写名称、问题及答案，分别最多 128、2048、1024 字节")
	}
	a := q.Expected
	switch q.Mode {
	case "contains":
		return func(s string) bool { return strings.Contains(s, a) }, nil
	case "exact":
		return func(s string) bool { return s == a }, nil
	case "plain":
		a = quickNormalize(a)
		if a == "" {
			return nil, errors.New("去除标点和表情后答案不能为空")
		}
		return func(s string) bool { return quickNormalize(s) == a }, nil
	case "any":
		words := strings.Split(a, "\n")
		for i, w := range words {
			words[i] = strings.TrimSpace(w)
			if words[i] == "" {
				return nil, errors.New("关键词每行一个，请移除空行")
			}
		}
		return func(s string) bool {
			for _, w := range words {
				if strings.Contains(s, w) {
					return true
				}
			}
			return false
		}, nil
	case "regex":
		re, e := regexp.Compile(a)
		if e != nil || re.MatchString("") {
			return nil, errors.New("正则表达式无效或可匹配空字符串，请使用 Go 正则语法")
		}
		return re.MatchString, nil
	}
	return nil, errQuick
}
func (b *modelBook) quickVault() *localVault {
	return &localVault{dir: filepath.Join(filepath.Dir(b.path), "Quick")}
}
func (b *modelBook) loadQuick() {
	b.quick.items = []quickQuestion{dingdong()}
	raw, e := b.quickVault().Read("questions-v1")
	if os.IsNotExist(e) {
		return
	}
	var saved []quickQuestion
	if e == nil && json.Unmarshal([]byte(raw), &saved) == nil && len(saved) <= 32 {
		ok := true
		ids := map[string]bool{quickBuiltin: true}
		for _, q := range saved {
			if _, err := q.matcher(); err != nil || ids[q.ID] || !reportPattern.MatchString(q.ID) || q.Revision != q.version() {
				ok = false
				break
			}
			ids[q.ID] = true
		}
		if ok {
			b.quick.items = append(b.quick.items, saved...)
			return
		}
	}
	b.quick.blocked = true
	b.quick.note = "自定义题库读取失败，已阻止覆盖。内置题仍可使用。"
}
func (b *modelBook) changeQuick(action string, p probeInput) {
	if b.cancel != nil || b.quick.blocked || !p.Confirm || p.Question == nil {
		return
	}
	q := *p.Question
	b.quick.selected = ""
	b.quick.note = errQuick.Error()
	next := slices.Clone(b.quick.items)
	i := slices.IndexFunc(next, func(x quickQuestion) bool { return x.ID == q.ID })
	if i == 0 || q.ID != "" && (i < 0 || next[i].Revision != q.Revision) {
		return
	}
	pick := quickBuiltin
	if action == "quickDelete" {
		if i < 1 {
			return
		}
		next = slices.Delete(next, i, i+1)
	} else {
		q.Name = strings.TrimSpace(q.Name)
		if _, e := q.matcher(); e != nil {
			b.quick.note = e.Error()
			return
		}
		if b.sensitiveQuestion(q) {
			b.quick.note = "题库不接受密钥或令牌，请移除敏感内容"
			return
		}
		if q.ID == "" {
			q.ID = identity(rand.Text())
		}
		for _, x := range next {
			if x.Name == q.Name && x.ID != q.ID {
				b.quick.note = "请换一个未使用的题目名称"
				return
			}
		}
		q.Revision = q.version()
		pick = q.ID
		if i < 0 {
			next = append(next, q)
		} else {
			next[i] = q
		}
	}
	raw, e := json.Marshal(next[1:])
	if len(next) > 33 || len(raw) > 16384 {
		b.quick.note = "题库已满，最多 32 题、合计 16 KiB"
		return
	}
	if e != nil || b.quickVault().Store("questions-v1", string(raw)) != nil {
		b.quick.note = "题库写入失败，请检查本机权限"
		return
	}
	b.quick.items = next
	b.quick.selected = pick
	b.quick.note = "本机题库已更新"
}
func (b *modelBook) sensitiveQuestion(q quickQuestion, secrets ...string) bool {
	for _, site := range b.sites() {
		secrets = append(secrets, site.key)
	}
	return quickSensitive(q.Name+"\n"+q.Prompt+"\n"+q.Expected, secrets...)
}
func (o windowOptions) validateQuick() error {
	q := o.Quick
	if q == nil || q.ID == "" || q.Revision == "" || !slices.Contains([]string{"low", "medium", "high"}, q.Effort) ||
		!slices.Contains([]int{1, 3, 5, 10}, o.Limit) || o.API != quickEngine || o.Engine != quickEngine ||
		o.Preset != "" || o.Address != "" || len(o.Sections) > 0 || o.Concurrency != 0 || o.Pelican || o.DrawConsent ||
		o.Transfer || o.Metadata || o.GuardConsent || o.Embedded != (embeddedOptions{}) || o.Times.AutoRead || o.Times.AutoVerify ||
		!o.Times.valid() || (o.Times.defaults().Lease > 10) != o.Times.Extend {
		return errQuick
	}
	return nil
}
func (b *modelBook) resolveQuick(o windowOptions) (quickQuestion, error) {
	if o.validateQuick() == nil {
		for _, q := range b.quick.items {
			if q.ID == o.Quick.ID && q.Revision == o.Quick.Revision && q.Revision == q.version() {
				if _, e := q.matcher(); e == nil {
					return q, nil
				}
			}
		}
	}
	return quickQuestion{}, errQuick
}

func (in probeInput) startQuick(r *modelReport) {
	q := in.quickRule
	r.Quick = &quickReport{quickOptions: *in.Window.Quick, Ref: identity(rand.Text()), Batch: in.batchID, Name: q.Name, Mode: q.Mode, Group: in.Window.Group, Planned: in.Window.Limit}
	r.Channel = identity("quick-v1", r.SiteScope, r.Target, r.Model, r.Protocol, r.Quick.Group, r.Quick.quickOptions, r.Quick.Planned)
}

func runQuick(relay *auditRelay, in probeInput, r *modelReport, progress func(string)) error {
	q := in.quickRule
	match, e := q.matcher()
	if e != nil {
		return e
	}
	plan := r.Quick
	p := probeInput{Endpoint: relay.base, Secret: relay.capability, Protocol: in.Protocol, Model: in.Model, quickEffort: plan.Effort}
	if plan.NonStream {
		p.Format = "json"
	}
	client := inferenceClient(relay.ctx, true)
	defer client.CloseIdleConnections()
	for i := 1; i <= plan.Planned; i++ {
		if relay.ctx.Err() != nil {
			return stopped(relay.ctx)
		}
		progress(fmt.Sprintf("快速检测 · 第 %d/%d 次", i, plan.Planned))
		started := time.Now()
		ctx, cancel := context.WithTimeout(relay.ctx, limits(relay.ctx).outsideTotal)
		msg, u, err := probeCall(ctx, client, p, quickEngine, q.Prompt, r)
		cancel()
		if err != nil {
			return err
		}
		if quickSensitive(msg.Content, relay.secret, relay.capability, relay.plan.Conn.Admin, relay.plan.Conn.User) {
			return errors.New("回复可能包含凭据，未保存或判定")
		}
		trial := quickTrial{MS: time.Since(started).Milliseconds(), Hit: match(msg.Content)}
		if u.within(quickCap) {
			trial.Input = u.Input
			trial.Output = u.Output
		}
		if trial.Hit {
			plan.Hits++
		}
		plan.Trials = append(plan.Trials, trial)
		plan.replies = append(plan.replies, msg.Content)
	}
	return nil
}
func (q *quickReport) replyKey(i int) string { return fmt.Sprintf("answer:%s:%d", q.Ref, i) }

// Keep answer bodies out of history.json, status broadcasts and notifications.
// Only explicitly expanded rows request a decrypted local copy.
func (b *modelBook) storeReplies(q *quickReport) {
	if q == nil {
		return
	}
	for i, s := range q.replies {
		if b.quickVault().Store(q.replyKey(i), s) == nil {
			q.Trials[i].Saved = true
		}
	}
	q.replies = nil
}
func (b *modelBook) dropReplies(q *quickReport) {
	if q == nil {
		return
	}
	for i, t := range q.Trials {
		if t.Saved && b.quickVault().Delete(q.replyKey(i)) != nil {
			b.message = "部分本机快速检测回复未能清理"
		}
	}
}
func (b *modelBook) quickRead(ref string) string {
	var replies []string
	for _, r := range b.history {
		q := r.Quick
		if q == nil || q.Ref != ref || !reportPattern.MatchString(ref) {
			continue
		}
		for i, t := range q.Trials {
			text := ""
			if t.Saved {
				text, _ = b.quickVault().Read(q.replyKey(i))
			}
			replies = append(replies, text)
		}
		break
	}
	raw, _ := json.Marshal([]any{ref, replies})
	return "window.quickAnswers?.(..." + string(raw) + ")"
}

// Site IDs alone do not bind historical actions to a network origin.
func (b *modelBook) quickSites() map[string]string {
	sites := map[string]string{}
	for id, t := range b.sites() {
		sites[siteScope(t.site)] = id
	}
	return sites
}
func (b *modelBook) quickSitesScript() string {
	raw, _ := json.Marshal(b.quickSites())
	return "window.quickOrigins?.(" + string(raw) + ")"
}
