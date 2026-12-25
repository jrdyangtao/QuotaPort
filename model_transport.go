package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

// All messages are local constants: neither URL errors nor provider text enter
// history. A failed request may already be billed. Never replay or follow it.
func probeClient() *http.Client {
	tr := &http.Transport{DialContext: gatewayDial, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 90 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableCompression: true, DisableKeepAlives: true}
	return &http.Client{Timeout: 135 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Separate transports: no shared mutation of management or audit clients.
func inferenceClient(ctx context.Context, outer bool) *http.Client {
	c := probeClient()
	c.Timeout = 0
	head := limits(ctx).insideHead
	if outer {
		head = limits(ctx).outsideHead
	}
	tr := c.Transport.(*http.Transport)
	tr.ResponseHeaderTimeout = head
	if !outer {
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return gatewayDialTimeout(ctx, network, addr, 15*time.Second)
		}
	}
	return c
}
func stageError(err error, phase string) error {
	if errors.Is(err, context.Canceled) {
		return errors.New("已取消")
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("%s超时 · 请检查代理超时和上游耗时，已发请求可能计费", phase)
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return errors.New("HTTPS 证书验证失败 · 请核对主机名和证书链")
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return errors.New("域名解析失败 · 请核对站点域名和网络")
	}
	return fmt.Errorf("%s失败或连接中断 · 请核对协议、地址、端口和网关日志", phase)
}
func sendProbe(client *http.Client, req *http.Request) (*http.Response, error) {
	return observedSend(client, req, nil)
}
func observedSend(client *http.Client, req *http.Request, observe func(error)) (*http.Response, error) {
	var phase atomic.Int32
	trace := &httptrace.ClientTrace{TLSHandshakeStart: func() { phase.Store(1) }, GotConn: func(httptrace.GotConnInfo) { phase.Store(2) }, WroteRequest: func(i httptrace.WroteRequestInfo) {
		if i.Err == nil {
			phase.Store(3)
		}
	}}
	req.GetBody = nil
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil {
		if observe != nil {
			observe(err)
		}
		return nil, stageError(err, []string{"建立连接", "TLS 握手", "发送请求", "等待响应头"}[phase.Load()])
	}
	return resp, nil
}
func readProbeBody(res *http.Response) ([]byte, error) {
	return readLimitedProbeBody(res, 256<<10)
}
func readLimitedProbeBody(res *http.Response, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		if f, ok := err.(bodyFault); ok {
			return nil, f.error
		}
		return nil, stageError(err, "读取响应体")
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("响应超过 %d KiB，已中止", limit>>10)
	}
	return body, nil
}
func inferenceFault(status int, anon bool) error {
	hint := "请核对网关日志和请求协议"
	switch status {
	case 401:
		hint = "已发送 Bearer 推理 Key，请核对本站密钥、网关前缀、授权范围及代理是否转发 Authorization；不要使用管理密钥"
		if anon {
			hint = "本次未发送认证，请填写本站推理 Key（非管理密钥）并核对网关前缀"
		}
	case 403:
		hint = "请核对推理 Key 的模型、分组和来源权限"
	case 404, 405:
		hint = "请核对路径前缀、/v1 和所选 Chat 或 Responses 端点"
	case 400, 422:
		hint = "请核对模型 ID、协议和输出上限参数支持"
	case 429:
		hint = "请检查限流和额度，稍后再手动检测"
	case 408, 504:
		hint = "网关或上游超时，请先核对服务端耗时和扣费"
	}
	if status >= 300 && status < 400 {
		hint = "已拒绝重定向，请填写最终可信端点"
	}
	return fmt.Errorf("HTTP %d · %s", status, hint)
}
