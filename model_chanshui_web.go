package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
)

var (
	errAuditMode     = errors.New("旧版或未知检测配置已停用，请重新选择检测方式并确认；未提交任务")
	errAuditWeb      = errors.New("服务不支持所需的 Chanshui Web 加密接口或响应不兼容；未降级、未重试")
	errAuditParallel = errors.New("Web 单任务并发须为 1–32 的整数；自定义 v1 不支持指定并发，不能模拟或降级")
	errAuditDraw     = errors.New("鹈鹕绘图需要单独费用授权和服务支持；CPA 公网组件不支持绘图")
)

// Only explicit, current UI contracts are allowed into the scheduler. The zero
// value never means public, nor Web's special unbounded concurrency of zero.
func (o windowOptions) checkService(start bool) error {
	if o.Engine == quickEngine && start {
		return o.validateQuick()
	}
	if o.Quick != nil {
		return errAuditMode
	}
	if (o.Engine != "local" && o.Engine != "public") || o.Embedded != (embeddedOptions{}) || o.Engine == "local" && (o.Transfer || o.GuardConsent) || start && o.Metadata {
		return errAuditMode
	}
	if !o.Times.valid() || start && (o.Times.defaults().Lease > 10) != o.Times.Extend {
		return errAuditLimits
	}
	switch o.API {
	case "web":
		if o.Concurrency < 1 || o.Concurrency > 32 || len(o.Sections) != 0 || !slices.Contains([]string{"fast", "standard", "deep"}, o.Preset) {
			return errAuditParallel
		}
	case "v1":
		if o.Concurrency != 0 || o.Preset != "custom" || len(o.Sections) == 0 {
			return errAuditParallel
		}
		for i, s := range o.Sections {
			if !(s == "pelican" && len(o.Sections) == 1 && o.Pelican) && !slices.Contains(auditSections, s) || slices.Contains(o.Sections[:i], s) {
				return errAudit
			}
		}
	default:
		return errAuditMode
	}
	if start && o.Pelican != o.DrawConsent || o.GuardConsent && (o.Pelican || o.API != "v1") {
		return errAuditDraw
	}
	if start || o.Engine == "local" {
		_, e := auditBase(o)
		return e
	}
	if !o.Metadata || o.Address != officialAudit {
		return errPublic
	}
	return nil
}

// Chanshui 38d76e9: web/lib/seal.ts and internal/api/seal.go. The Web
// endpoint requires a fresh AES-GCM envelope and RSA-OAEP wrapped key. Never
// fall back to cleartext or resubmit an ambiguous POST after key rotation.
func webSealKey(ctx context.Context, c *http.Client, base string) (*rsa.PublicKey, error) {
	var msg struct{ Alg, SPKI string }
	if e := windowJSON(ctx, c, "GET", base+"/api/seal", nil, nil, 200, &msg); e != nil {
		return nil, webServiceError(e)
	}
	if msg.Alg != "RSA-OAEP-256+A256GCM" || len(msg.SPKI) > 1500 {
		return nil, errAuditWeb
	}
	der, e := base64.StdEncoding.DecodeString(msg.SPKI)
	if e != nil {
		return nil, errAuditWeb
	}
	x, e := x509.ParsePKIXPublicKey(der)
	pk, ok := x.(*rsa.PublicKey)
	if e != nil || !ok || pk.N.BitLen() < 2048 || pk.N.BitLen() > 4096 || pk.E != 65537 {
		return nil, errAuditWeb
	}
	return pk, nil
}
func sealWeb(pk *rsa.PublicKey, payload Fields) (Fields, error) {
	raw, e := json.Marshal(payload)
	if e != nil || len(raw) > 32768 {
		return nil, errAuditWeb
	}
	key := make([]byte, 32)
	rand.Read(key)
	defer clear(key)
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, errAuditWeb
	}
	g, e := cipher.NewGCM(block)
	if e != nil {
		return nil, errAuditWeb
	}
	iv := make([]byte, g.NonceSize())
	rand.Read(iv)
	ek, e := rsa.EncryptOAEP(sha256.New(), rand.Reader, pk, key, nil)
	if e != nil {
		return nil, errAuditWeb
	}
	return Fields{"v": 1, "ek": ek, "iv": iv, "ct": g.Seal(nil, iv, raw, nil)}, nil
}
func createAudit(ctx context.Context, c *http.Client, store windowStore, base string, p probeInput, root, key, protocol string, progress func(string)) (auditResponse, error) {
	var job auditResponse
	o := p.Window
	if o.API != "" || o.Engine == "public" {
		if e := o.checkService(true); e != nil {
			return job, e
		}
	}
	payload := Fields{"base_url": root, "model": p.Model, "protocol": protocol, "timeout": o.Times.defaults().Request, "pelican": o.Pelican}
	path := "/api/v1/audits"
	if o.API == "web" {
		pk, e := webSealKey(ctx, c, base)
		if e != nil {
			return job, e
		}
		path = "/api/detect"
		payload["key"] = key
		payload["concurrency"] = o.Concurrency
		payload["preset"] = o.Preset
		payload["cache"] = o.Preset == "standard"
		payload["conversation"] = o.Preset == "deep"
		payload, e = sealWeb(pk, payload)
		if e != nil {
			return job, e
		}
	} else {
		payload["api_key"] = key
		if o.Preset == "custom" {
			payload["sections"] = o.Sections
		} else {
			payload["preset"] = o.Preset
		}
	}
	if e := store.throttle(ctx, base, true, progress); e != nil {
		return job, e
	}
	if e := windowJSON(ctx, c, "POST", base+path, nil, payload, 202, &job); e != nil {
		if o.API == "web" {
			return job, webServiceError(e)
		}
		return job, e
	}
	if o.API == "web" {
		if !reportPattern.MatchString(job.Task) || job.Task != job.Job || job.Task != job.Report || job.ID != "" && job.ID != job.Task {
			return job, errAuditWeb
		}
		// No server-provided path, redirect, control token or visitor cookie is used.
		job.ID = job.Task
		job.Status = "queued"
		job.Poll = path + "/" + job.ID
		job.URL = "/history?id=" + job.ID
	}
	return job, nil
}

func webServiceError(e error) error {
	var status windowHTTPError
	if errors.As(e, &status) && (status == 400 || status == 404 || status == 405 || status == 415 || status == 422) {
		return errors.Join(errAuditWeb, e)
	}
	return e
}
