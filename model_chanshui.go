package main

import (
	"context"

	"errors"
	"fmt"

	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const officialAudit = "https://chanshui.dev"

var errAudit = errors.New("Chanshui 服务协议、任务或报告不完整；已停止，未切换其他引擎")
var errPublic = errors.New("仅支持可从公网访问的 HTTPS 网关与单独授权的官方服务；内网请用本地，CPA 还须部署同源限时组件")
var reportPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var auditSections = []string{"fingerprint", "injection", "cache", "tools", "web", "tokenizer", "identity_signals", "knowledge", "token_inflation", "gpt_official", "iq", "vision"}

func auditBase(o windowOptions) (string, error) {
	if o.Engine == "public" {
		if !o.Transfer || o.Address != officialAudit {
			return "", errPublic
		}
		return officialAudit, nil
	}
	u, e := gatewayURL(o.Address)
	if e != nil || o.Engine != "local" || u.Path != "" || u.Port() == "" {
		return "", errAddress
	}
	ip, e := netip.ParseAddr(u.Hostname())
	if u.Hostname() != "localhost" && (e != nil || !ip.Unmap().IsLoopback()) {
		return "", errors.New("本地 Chanshui 必须是显式端口的回环服务")
	}
	return u.String(), nil
}
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, block := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		if netip.MustParsePrefix(block).Contains(ip) {
			return false
		}
	}
	return true
}

var lookupPublicIPs = net.DefaultResolver.LookupNetIP

func resolvePublic(ctx context.Context, raw string) (string, error) {
	u, e := gatewayURL(raw)
	if e != nil || u.Scheme != "https" {
		return "", errPublic
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") {
		return "", errPublic
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if publicAddr(ip) {
			return ip.String(), nil
		}
		return "", errPublic
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 || !regexp.MustCompile(`^[a-z]{2,63}$`).MatchString(parts[len(parts)-1]) {
		return "", errPublic
	}
	for _, part := range parts {
		if !regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`).MatchString(part) {
			return "", errPublic
		}
	}
	ips, e := lookupPublicIPs(ctx, "ip", host)
	if e != nil || len(ips) == 0 {
		return "", errPublic
	}
	for _, ip := range ips {
		if !publicAddr(ip) {
			return "", errPublic
		}
	}
	return ips[0].String(), nil
}

// Pin the exact address that passed the all-public DNS check. TLS still
// verifies the original host. No proxy, cross-origin dial or second lookup.
func pinnedPublicClient(ctx context.Context, base string) (*http.Client, error) {
	ip, e := resolvePublic(ctx, base)
	if e != nil {
		return nil, e
	}
	u, _ := gatewayURL(base)
	port := u.Port()
	if port == "" {
		port = "443"
	}
	expected := net.JoinHostPort(u.Hostname(), port)
	client := probeClient()
	client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !strings.EqualFold(addr, expected) {
			return nil, errPublic
		}
		return gatewayDial(ctx, network, net.JoinHostPort(ip, port))
	}
	return client, nil
}
func auditClient(ctx context.Context, base string) (*http.Client, error) {
	if base == officialAudit {
		return pinnedPublicClient(ctx, base)
	}
	return probeClient(), nil
}
func auditPing(ctx context.Context, o windowOptions) error {
	base, e := auditBase(o)
	if e != nil {
		return e
	}
	client, e := auditClient(ctx, base)
	if e != nil {
		return e
	}
	defer client.CloseIdleConnections()
	var meta struct {
		Name, Version     string
		Presets, Sections []string
		Rate              struct {
			Limit   int
			Seconds int `json:"window_seconds"`
		} `json:"rate_limit"`
	}
	if e = windowJSON(ctx, client, "GET", base+"/api/v1", nil, nil, 200, &meta); e != nil {
		return e
	}
	if meta.Name != "chanshui" || meta.Version != "v1" || meta.Rate.Limit != 1 || meta.Rate.Seconds != 60 {
		return errAudit
	}
	if o.Pelican && !slices.Contains(meta.Sections, "pelican") {
		return errAuditDraw
	}
	if o.API == "web" {
		if _, e = webSealKey(ctx, client, base); e != nil {
			return e
		}
	}
	if o.Preset == "custom" {
		if len(o.Sections) == 0 || len(o.Sections) > len(auditSections) {
			return errAudit
		}
		seen := map[string]bool{}
		for _, id := range o.Sections {
			if seen[id] || !(id == "pelican" && len(o.Sections) == 1 && o.Pelican) && !slices.Contains(auditSections, id) || !slices.Contains(meta.Sections, id) {
				return errAudit
			}
			seen[id] = true
		}
	} else if !slices.Contains([]string{"fast", "standard", "deep"}, o.Preset) || !slices.Contains(meta.Presets, o.Preset) {
		return errAudit
	}
	return nil
}

// The server limits creates per IP, not polls. Wait BEFORE opening a window,
// never while other accounts are disabled. Persist even an ambiguous submit.
func (s windowStore) throttle(ctx context.Context, base string, commit bool, progress func(string)) error {
	file := filepath.Join(s.dir, "last-"+identity(base))
	data, e := readPrivate(file)
	if e == nil {
		last, e := strconv.ParseInt(string(data), 10, 64)
		if e != nil || last > time.Now().UnixMilli()+1000 {
			return errJournal
		}
		wait := time.Until(time.UnixMilli(last).Add(61 * time.Second))
		if wait > 0 {
			if commit {
				return errLocked
			}
			progress("Chanshui 限频等待（已恢复调度）")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	} else if !os.IsNotExist(e) {
		return errJournal
	}
	if commit {
		if s.write(file, []byte(strconv.FormatInt(time.Now().UnixMilli(), 10)), false) != nil {
			return errJournal
		}
		return s.sync()
	}
	return nil
}

type auditPart struct {
	Key               string
	Known, Applicable bool
	Points            int
	Max               int `json:"max_points"`
}
type auditSummary struct {
	ReadUntil    int64          `json:",omitempty"`
	Drawing      *pelicanInfo   `json:",omitempty"`
	ReadNote     string         `json:",omitempty"`
	API          string         `json:",omitempty"`
	Concurrency  int            `json:",omitempty"`
	Pelican      bool           `json:",omitempty"`
	Ref          string         `json:",omitempty"`
	Document     *auditDocument `json:",omitempty"`
	Verification auditVerification

	Parts                        []auditPart `json:",omitempty"`
	Suspect                      bool
	Mode, Profile                string
	Score, Max, Completed, Total int
	Sections                     []string
	Public                       bool
	Reported                     int
}
type auditResponse struct {
	Task              string `json:"task_id"`
	Job               string `json:"job_id"`
	ID, Status, Model string
	Report            string `json:"report_id"`
	Poll              string `json:"poll_url"`
	URL               string `json:"report_url"`
	Probes            []struct{ ID, Status string }
	Created           string `json:"created_at"`
	Expires           int64  `json:"expires_at"`
	Sections          []string
	Skipped           []struct {
		Section string `json:"id"`
	}
}

func auditRun(ctx context.Context, store windowStore, p probeInput, root, key string, r *modelReport, progress func(string)) error {
	o := p.Window
	base, e := auditBase(o)
	if e != nil {
		return e
	}
	client, e := auditClient(ctx, base)
	if e != nil {
		return e
	}
	defer client.CloseIdleConnections()
	if o.Engine == "public" {
		if _, e = resolvePublic(ctx, root); e != nil {
			return e
		}
	}
	protocol := "chat"
	if p.Protocol == responsesProtocol {
		protocol = "openai"
	}
	job, e := createAudit(ctx, client, store, base, p, root, key, protocol, progress)
	if e != nil {
		return fmt.Errorf("创建检测任务（不重提）：%w", e)
	}
	path := auditPath(o.API, job.ID)
	report := "/history?id=" + url.QueryEscape(job.ID)
	if !reportPattern.MatchString(job.ID) || job.Report != job.ID || job.Poll != path || job.URL != report || job.Status != "queued" && job.Status != "running" {
		return errAudit
	}
	if job.Model != "" && job.Model != p.Model || job.Task != "" && job.Task != job.ID || job.Job != "" && job.Job != job.ID {
		return errAuditIdentity
	}
	if o.API == "" {
		o.API = "v1"
	} // Legacy internal fixture only; startWindow rejects empty API.
	archive := store.reports()
	x, e := archive.beginAudit(r, base, o, job)
	if e != nil {
		return e
	}
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待检测报告：%w", stopped(ctx))
		case <-time.After(1500 * time.Millisecond):
		}
		_, e = x.poll(ctx, client, archive, job, r, progress, false)
		if ctx.Err() != nil && e != nil {
			return fmt.Errorf("等待检测报告：%w", stopped(ctx))
		}
		if errors.Is(e, errAuditWaiting) {
			continue
		}
		if e != nil {
			r.Audit.ReadNote = e.Error()
		}
		return e
	}
}
