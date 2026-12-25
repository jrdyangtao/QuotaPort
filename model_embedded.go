package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	pack "github.com/jrdyangtao/QuotaPort/internal/chanshuipack"
)

const embeddedEngine = "embedded"

var errEmbedded = errors.New("内置 Chanshui 0.1.92 不可用、未授权或校验异常；未切换引擎")
var errEmbeddedPartial = errors.New("原版分项已保存，未形成可计账号总分的完整报告")
var errEmbeddedLimit = errors.New("内置 Chanshui 已停止：发送、时间或授权额度不足；仅保留已取得的原版报告")

type embeddedOptions struct{ Enhanced, Parallel, Pelican, DrawConsent bool }

func (o windowOptions) embeddedValid(cpa bool) bool {
	a := o.Embedded
	if o.Address != "" || o.Transfer || o.Metadata || o.GuardConsent || len(o.Sections) != 0 || o.Limit < 1 || o.Limit > 100 || a.Pelican != a.DrawConsent || a.Parallel && !cpa || o.Preset == "pelican" && !a.Pelican {
		return false
	}
	if !a.Enhanced {
		return a == (embeddedOptions{}) && o.Preset == "fingerprint" && o.Limit == 4
	}
	return slices.Contains([]string{"fingerprint", "fast", "standard", "deep", "iq", "tools", "cache", "pelican"}, o.Preset)
}
func (b *modelBook) csPackPath() string {
	return filepath.Join(filepath.Dir(b.path), "chanshui-"+pack.Commit+".json")
}
func (b *modelBook) csPack() (*pack.Pack, error) {
	v := localVault{dir: filepath.Dir(b.path)}
	if v.checkDirectory(false) != nil {
		return nil, errEmbedded
	}
	raw, e := readLibraryData(b.csPackPath(), 4<<20, true)
	var p pack.Pack
	if e != nil || json.Unmarshal(raw, &p) != nil || !p.Valid() {
		return nil, errEmbedded
	}
	return &p, nil
}

type boundedPipe struct{ bytes.Buffer }

func (w *boundedPipe) Write(p []byte) (int, error) {
	if w.Len()+len(p) > 12<<20 {
		return 0, errEmbedded
	}
	return w.Buffer.Write(p)
}

// Avoid bytes.Buffer.ReadFrom bypassing Write via io.Copy.
func (w *boundedPipe) ReadFrom(r io.Reader) (int64, error) { return io.Copy(struct{ io.Writer }{w}, r) }
func embeddedCommand(ctx context.Context, path string, input pack.Input) (pack.Output, error) {
	var out pack.Output
	host, port, e := net.SplitHostPort(strings.TrimPrefix(input.Base, "http://"))
	if e != nil || host != "127.0.0.1" || port == "" || strings.Trim(port, "0123456789") != "" {
		return out, errEmbedded
	}
	profile := fmt.Sprintf(`(version 1)(allow default)(deny network*)(deny file-write*)(allow network-outbound (remote ip "localhost:%s"))`, port)
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", profile, path)
	cmd.Env = []string{"HOME=/nonexistent", "TMPDIR=/nonexistent", "LANG=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = 2 * time.Second
	data, e := json.Marshal(input)
	if e != nil {
		return out, errEmbedded
	}
	defer clear(data)
	cmd.Stdin = bytes.NewReader(data)
	var stdout boundedPipe
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if cmd.Run() != nil || ctx.Err() != nil || json.Unmarshal(stdout.Bytes(), &out) != nil || out.Revision != pack.Commit || out.Sent < 1 || out.Sent > input.Limit || len(out.Report) > 8<<20 || !uniqueJSON(out.Report) || bytes.Contains(stdout.Bytes(), []byte(input.Capability)) {
		if ctx.Err() != nil {
			return pack.Output{}, ctx.Err()
		}
		return pack.Output{}, errEmbedded
	}
	return out, nil
}
func captureEmbedded(store windowStore, out pack.Output, in probeInput, r *modelReport) error {
	var result auditResponse
	if json.Unmarshal(out.Report, &result) != nil || result.ID != result.Report || !reportPattern.MatchString(result.ID) || result.Model != in.Model || !slices.Contains([]string{"done", "partial", "cancelled"}, result.Status) {
		return errEmbedded
	}
	result.Expires = 0
	r.Build = "Chanshui " + pack.Version + " · " + pack.Commit[:7]
	r.Strategy = "安全 · 单并发"
	if in.Window.Embedded.Enhanced {
		r.Strategy = fmt.Sprintf("增强 · 最多 %d 次", in.Window.Limit)
	}
	if in.Window.Embedded.Parallel {
		r.Strategy += " · 3 并发"
	}
	data, ready := normalizeAudit(out.Report, result, result, in.Window, r)
	if r.Audit == nil {
		return errEmbedded
	}
	if in.Window.Embedded.Pelican {
		r.embeddedArt(out.Artwork)
	}
	if err := store.reports().capture(r, "", result, result, data); err != nil {
		return err
	}
	if out.Sent != r.Audit.Reported {
		return errReceipt
	}
	if out.Blocked {
		return errEmbeddedLimit
	}
	if !ready {
		return errEmbeddedPartial
	}
	return nil
}

// The parent owns the final wire budget. Charge slots before sending, never
// refund ambiguous requests, and re-read the leased key on every admission.
type embeddedBudget struct {
	mu       sync.Mutex
	live     func() bool
	slots    chan struct{}
	enhanced bool
	used     float64
	hashes   map[string]bool
}

func newEmbeddedBudget(o windowOptions, live func() bool) *embeddedBudget {
	n := 1
	if o.Embedded.Parallel {
		n = 3
	}
	return &embeddedBudget{live: live, slots: make(chan struct{}, n), enhanced: o.Embedded.Enhanced, hashes: map[string]bool{}}
}
func (b *embeddedBudget) debit(ctx context.Context, p *recoveryPlan, raw []byte, limit, attempt int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := checksum(raw)
	if !b.live() || !b.enhanced && b.hashes[key] || attempt >= limit || ctx.Err() != nil {
		return errEmbeddedLimit
	}
	end, ok := ctx.Deadline()
	if !ok || time.Until(end) < 5*time.Second {
		return errEmbeddedLimit
	}
	if !p.Conn.cpa() {
		k := p.Key
		if k == nil || !k.Created || k.Quota <= 0 || k.Quota > 10 || math.IsNaN(k.Quota) || time.Until(time.Unix(k.Expires, 0)) < 20*time.Second {
			return errWindowKey
		}
		var lease leasedKey
		if e := p.Conn.request(ctx, "GET", fmt.Sprintf("/api/v1/keys/%d", k.ID), nil, &lease); e != nil {
			return e
		}
		if !k.owns(lease) || lease.Group != p.Conn.Group || lease.Status != "active" || lease.Quota != k.Quota || lease.Expires.Unix() != k.Expires || lease.Used == nil || *lease.Used < 0 || *lease.Used >= k.Quota {
			return errWindowKey
		}
		// Reserve one equal portion per packet, in addition to checking actual usage.
		next := max(b.used, *lease.Used) + k.Quota/float64(limit)
		if next > k.Quota+1e-9 {
			return errEmbeddedLimit
		}
		b.used = next
	}
	b.hashes[key] = true
	return nil
}

// Gateway vision tasks use inline images, never uploaded files or URLs.
func embeddedContent(x any, depth int) bool {
	if depth > 24 {
		return false
	}
	switch v := x.(type) {
	case []any:
		for _, item := range v {
			if !embeddedContent(item, depth+1) {
				return false
			}
		}
	case map[string]any:
		for k, item := range v {
			switch k {
			case "file_id", "file_url", "image_id", "web_search_options", "server_url", "webhook_url":
				return false
			case "image_url", "url":
				if nested, ok := item.(map[string]any); ok && k == "image_url" {
					if _, ok = nested["url"].(string); !ok {
						return false
					}
					break
				}
				data, ok := item.(string)
				mime, body, found := strings.Cut(data, ",")
				if !ok || !found || !slices.Contains([]string{"data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64"}, mime) || len(body) == 0 {
					return false
				}
				if _, e := base64.StdEncoding.DecodeString(body); e != nil {
					return false
				}
			}
			if !embeddedContent(item, depth+1) {
				return false
			}
		}
	}
	return true
}
func embeddedBody(fields Fields) ([]byte, error) {
	if !embeddedContent(fields["input"], 0) || !embeddedContent(fields["messages"], 0) {
		return nil, errRelay
	}
	if v, ok := fields["tool_choice"].(map[string]any); ok && v["type"] != "function" {
		return nil, errRelay
	}
	allowed := strings.Fields("model stream messages input stream_options temperature max_tokens max_completion_tokens max_output_tokens reasoning reasoning_effort prompt_cache_key tools tool_choice store")
	for k := range fields {
		if !slices.Contains(allowed, k) {
			return nil, errRelay
		}
	}
	if tools, ok := fields["tools"]; ok {
		defs, ok := tools.([]any)
		if !ok || len(defs) > 16 {
			return nil, errRelay
		}
		for _, v := range defs {
			f, ok := v.(map[string]any)
			if !ok || f["type"] != "function" {
				return nil, errRelay
			}
		}
	}
	if v, ok := fields["store"]; ok && v != false {
		return nil, errRelay
	}
	fields["store"] = false
	raw, e := json.Marshal(fields)
	if e != nil || len(raw) > 2<<20 {
		return nil, errRelay
	}
	return raw, nil
}
