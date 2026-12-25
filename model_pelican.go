package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Do not expose generated HTML, free text, peer entries or raw K-line answers.
// Pointer fields distinguish explicit false/zero from unavailable values.
type pelicanInfo struct {
	Stage, Status, Stop, KLine string
	Truncated, SVG             *bool
	Bytes, MS, Tokens          *int
}
type pelicanWire struct {
	Status    string
	Stop      string `json:"stop_reason"`
	Truncated *bool
	SVG       *bool                   `json:"has_svg"`
	Bytes     *int                    `json:"html_bytes"`
	MS        *int                    `json:"ms"`
	Tokens    *int                    `json:"output_tokens"`
	KLine     string                  `json:"kline_status"`
	Binding   struct{ Status string } `json:"kline_binding"`
}

func (d *pelicanInfo) merge(w pelicanWire) {
	if d.Status == "" && slices.Contains([]string{"ok", "invalid_svg", "blocked", "error"}, w.Status) {
		d.Status = w.Status
	}
	if d.Stop == "" && slices.Contains(strings.Fields("length max_tokens max_output_tokens end_turn stop stop_sequence content_filter tool_calls tool_use completed incomplete timeout error refusal"), w.Stop) {
		d.Stop = w.Stop
	}
	if k := first(w.Binding.Status, w.KLine); d.KLine == "" && slices.Contains(strings.Fields("integrated integrated_model_sum dynamic_integrated caption_only missing corrected mismatch unavailable not_applicable"), k) {
		d.KLine = k
	}
	if d.Truncated == nil || w.Truncated != nil && *w.Truncated {
		d.Truncated = w.Truncated
	}
	if d.SVG == nil || w.SVG != nil && !*w.SVG {
		d.SVG = w.SVG
	}
	for dst, n := range map[**int]*int{&d.Bytes: w.Bytes, &d.MS: w.MS, &d.Tokens: w.Tokens} {
		if *dst == nil && n != nil && *n >= 0 && *n <= 1e10 {
			*dst = n
		}
	}
}
func pelicanResult(raw []byte) *pelicanInfo {
	var env struct{ Verdict struct{ Pelican pelicanWire } }
	d := &pelicanInfo{}
	if json.Unmarshal(raw, &env) == nil {
		d.merge(env.Verdict.Pelican)
	}
	return d
}
func readMine(ctx context.Context, c *http.Client, base, id, model string, r *modelReport) {
	_ = fetchMine(ctx, c, base, id, model, r, 60)
}
func fetchMine(ctx context.Context, c *http.Client, base, id, model string, r *modelReport, seconds int) error {
	r.Art = &artSummary{Challenge: "Chanshui · 本轮鹈鹕", Note: "无可验证的本人作品，未预览"}
	var gallery struct {
		Report string `json:"report_id"`
		Model  string
		Mine   struct {
			pelicanWire
			Report      string `json:"report_id"`
			Model, HTML string
		}
	}
	if !reportPattern.MatchString(id) {
		return errAuditIdentity
	}
	if e := auditGET(ctx, c, base+"/api/reports/"+id+"/pelican", seconds, &gallery); e != nil {
		return fmt.Errorf("读取本人作品：%w", e)
	}
	m := gallery.Mine
	if gallery.Report != id || m.Report != id || gallery.Model != model || m.Model != model {
		return errAuditIdentity
	}
	d := &pelicanInfo{}
	if r.Audit != nil {
		if r.Audit.Drawing == nil {
			r.Audit.Drawing = d
		}
		d = r.Audit.Drawing
	}
	d.merge(m.pelicanWire)
	if d.Truncated != nil && *d.Truncated || d.Stop == "length" || d.Stop == "max_tokens" || d.Stop == "max_output_tokens" {
		r.Art.Note = "服务报告截断或输出达限，未预览；具体上游原因未知"
		return nil
	}
	if d.SVG != nil && !*d.SVG || d.Status == "invalid_svg" || d.Status == "blocked" || d.Status == "error" || len(m.HTML) > 256<<10 {
		r.Art.Note = errArt.Error()
		return nil
	}
	if strings.TrimSpace(m.HTML) == "" {
		return errors.New("未取得本人绘图内容，可稍后续取")
	}
	r.embeddedArt(m.HTML)
	return nil
}
