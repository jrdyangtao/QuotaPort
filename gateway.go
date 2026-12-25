package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	gatewaySegment = regexp.MustCompile(`^[a-zA-Z0-9_.~-]+$`)
	apiVersion     = regexp.MustCompile(`^v[0-9]+$`)
	errAddress     = errors.New("地址无效：请检查协议、主机、端口和路径，不要包含登录信息、转义、查询或锚点")
	errPlain       = errors.New("HTTP 仅允许回环或私网 IP（IPv6 请用方括号）；其他地址请使用 HTTPS")
)

// No DNS-based LAN exception. Even localhost is dialled as a loopback literal.
func gatewayURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 1024 || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "?#%\\") || strings.HasSuffix(u.Host, ":") || strings.Contains(u.Path, "//") || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errAddress
	}
	if u.Port() != "" {
		n, e := strconv.ParseUint(u.Port(), 10, 16)
		if e != nil || n == 0 {
			return nil, errAddress
		}
	}
	host := strings.ToLower(u.Hostname())
	ip, e := netip.ParseAddr(host)
	if strings.ContainsAny(u.Host, "[]") || strings.Count(u.Host, ":") > 1 {
		if e != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") {
			return nil, errAddress
		}
	}
	if u.Scheme == "http" && host != "localhost" && (e != nil || !(ip.Unmap().IsLoopback() || ip.Unmap().IsPrivate())) {
		return nil, errPlain
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" {
		for _, s := range strings.Split(u.Path[1:], "/") {
			if s == "." || s == ".." || !gatewaySegment.MatchString(s) {
				return nil, errAddress
			}
		}
	}
	return u, nil
}
func gatewayDial(ctx context.Context, network, addr string) (net.Conn, error) {
	return gatewayDialTimeout(ctx, network, addr, 10*time.Second)
}
func gatewayDialTimeout(ctx context.Context, network, addr string, timeout time.Duration) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(addr)
	if strings.EqualFold(host, "localhost") {
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	return (&net.Dialer{Timeout: timeout}).DialContext(ctx, network, addr)
}
func httpScope(root, kind string) string {
	if strings.HasPrefix(root, "http://") {
		return identity("plaintext", platform(kind), root)
	}
	return ""
}
func (s Site) approved() bool { return s.HTTPConsent == httpScope(s.Root, s.Platform) }

func cleanRoot(raw string) (string, error) { return cleanSiteRoot(raw, subPlatform) }
func cleanSiteRoot(raw, kind string) (string, error) {
	// The CPA web UI links to a client-side fragment; it is never part of an API URL.
	if base, fragment, ok := strings.Cut(strings.TrimSpace(raw), "#"); ok && kind == cpaPlatform && strings.HasSuffix(base, "/management.html") && strings.HasPrefix(fragment, "/") {
		raw = base
	}
	u, err := gatewayURL(raw)
	if err != nil {
		return "", err
	}
	suffixes := []string{"/v1/chat/completions", "/v1/responses", "/chat/completions", "/responses"}
	if kind == cpaPlatform {
		suffixes = append(suffixes, "/management.html", "/v8/management/credentials", "/v0/management/auth-files", "/v8/management", "/v0/management")
	} else {
		suffixes = append(suffixes, "/api/v1/admin/accounts", "/api/v1/admin", "/api/v1", "/admin/accounts", "/admin", "/login")
	}
	for _, suffix := range append(suffixes, "/v1") {
		if strings.HasSuffix(u.Path, suffix) {
			u.Path = strings.TrimSuffix(u.Path, suffix)
			break
		}
	}
	return u.String(), nil
}

func (p probeInput) endpoint() string {
	u, err := gatewayURL(p.Endpoint)
	if err != nil {
		return ""
	}
	path := "/chat/completions"
	switch protocolName(p.Protocol) {
	case chatProtocol:
	case responsesProtocol:
		path = "/responses"
	default:
		return ""
	}
	// Strip only a matching complete suffix. Never reinterpret another protocol,
	// an administrative URL or a partially specified version as a gateway prefix.
	base, complete := strings.CutSuffix(u.Path, path)
	prefix, versioned := strings.CutSuffix(base, "/v1")
	for _, part := range strings.Split(strings.ToLower(prefix), "/") {
		switch part {
		case "responses", "chat", "completions", "messages", "models", "admin", "management", "management.html", "login":
			return ""
		}
		if apiVersion.MatchString(part) {
			return ""
		}
	}
	if !complete && !versioned {
		base += "/v1"
	}
	u.Path = base + path
	u.Host = strings.ToLower(u.Host)
	return u.String()
}
