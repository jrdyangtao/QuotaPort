package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jrdyangtao/QuotaPort/internal/strictjson"
)

func uniqueJSON(raw []byte) bool { return strictjson.Unique(raw) }

var receiptID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
var errReceipt = errors.New("Sub2API 归属记录不唯一、缺失或不匹配，未评分")

type probeReceipt struct {
	Input         *int   `json:"input_tokens"`
	Output        *int   `json:"output_tokens"`
	CacheRead     *int   `json:"cache_read_tokens"`
	CacheWrite    *int   `json:"cache_creation_tokens"`
	Group         int64  `json:"group_id"`
	Key           int64  `json:"api_key_id"`
	Mismatch      bool   `json:"upstream_model_mismatch"`
	ResponseModel string `json:"upstream_response_model"`
	Channel       int64  `json:"channel_id"`
	Request       string `json:"request_id"`
	Account       int64  `json:"account_id"`
	Model         string
	Upstream      string   `json:"upstream_model"`
	Endpoint      string   `json:"inbound_endpoint"`
	Cost          *float64 `json:"actual_cost"`
}

// Bounded in-memory replay guard across jobs and manual rounds; never written
// to the model history, including when a lookup failed or was cancelled.
type receiptWindow []string

func (w *receiptWindow) take(site, id string) bool {
	digest := identity("receipt", site, id)
	if slices.Contains(*w, digest) {
		return false
	}
	if len(*w) >= 2048 {
		*w = (*w)[1:]
	}
	*w = append(*w, digest)
	return true
}

type usageProbe struct {
	strict    bool
	site      probeSite
	target    string
	seen      *receiptWindow
	effective string
	live      func(string) bool
}

func (s *usageProbe) lookup(ctx context.Context, client *http.Client, requestID string) (probeReceipt, error) {
	var zero probeReceipt
	u := s.site.site.Root + "/api/v1/admin/usage?exact_total=true&page=1&page_size=2&request_id=" + url.QueryEscape(requestID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return zero, errReceipt
	}
	req.Header.Set("X-API-Key", s.site.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	send := sendProbe
	if s.strict {
		send = sendWindow
	}
	res, err := send(client, req)
	if err != nil {
		return zero, fmt.Errorf("Sub2API 用量核对 · %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return zero, fmt.Errorf("Sub2API 用量核对 HTTP %d · 请检查管理读取权限与站点前缀，未评分", res.StatusCode)
	}
	raw, err := readProbeBody(res)
	if err != nil {
		return zero, err
	}
	var envelope struct {
		Code *int
		Data struct {
			Total *int
			Page  *int
			Pages *int
			Items []probeReceipt
		}
	}
	if !uniqueJSON(raw) || json.Unmarshal(raw, &envelope) != nil || envelope.Code != nil && *envelope.Code != 0 || s.strict && envelope.Code == nil {
		return zero, errReceipt
	}
	d := envelope.Data
	if s.strict && (d.Page == nil || d.Pages == nil) || d.Total == nil || d.Items == nil || *d.Total != len(d.Items) || d.Page != nil && *d.Page != 1 || d.Pages != nil && (*d.Pages > 1 || *d.Pages < 0) {
		return zero, errReceipt
	}
	if len(d.Items) == 0 {
		return zero, nil
	}
	if len(d.Items) != 1 || d.Items[0].Request != requestID || d.Items[0].Account <= 0 || d.Pages != nil && *d.Pages != 1 {
		return zero, errReceipt
	}
	return d.Items[0], nil
}
func (s *usageProbe) match(ctx context.Context, client *http.Client, p probeInput, headers http.Header, r *modelReport) error {
	ids := headers.Values("X-Client-Request-ID")
	if len(ids) != 1 || !receiptID.MatchString(ids[0]) || !s.seen.take(s.site.site.Root, ids[0]) {
		return errors.New("Sub2API 响应缺少唯一且未重复的 X-Client-Request-ID，归属未知，未评分")
	}
	child, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, delay := range []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second} {
		select {
		case <-child.Done():
			return errors.New("Sub2API 用量核对超时，未评分")
		case <-time.After(delay):
		}
		if err := p.check(); err != nil {
			return err
		}
		rec, err := s.lookup(child, client, "client:"+ids[0])
		if err != nil {
			return err
		}
		if rec.Account == 0 {
			continue
		}
		if err := p.check(); err != nil {
			return err
		}
		want := "/chat/completions"
		if p.Protocol == responsesProtocol {
			want = "/responses"
		}
		if rec.Model != "" && rec.Model != p.Model || rec.Endpoint != "" && (!strings.HasSuffix(rec.Endpoint, want) || !strings.HasPrefix(rec.Endpoint, "/") || !strings.HasSuffix(p.endpoint(), rec.Endpoint)) {
			return errReceipt
		}
		mark := ""
		for k, row := range s.site.rows {
			if row.ID == rec.Account {
				if mark != "" {
					return errReceipt
				}
				mark = k
			}
		}
		if mark == "" || !s.live(mark) {
			return errors.New("Sub2API 用量账号不在本站可核对列表中，未评分")
		}
		r.Receipts = append(r.Receipts, mark)
		if rec.Cost != nil && *rec.Cost >= 0 && *rec.Cost < 1e7 {
			r.Cost += *rec.Cost
			r.CostReports++
		}
		if s.target != "" && mark != s.target || r.Receipts[0] != mark {
			return errors.New("Sub2API 实际账号与目标不符或同轮串号，已停止，未混合评分")
		}
		effective := first(rec.Upstream, p.Model)
		if p.Dedicated {
			if rec.Group != p.binding.group || rec.Key != p.binding.key {
				return errors.New("Sub2API 用量分组或 Key ID 缺失或不符，请核对专用推理 Key；已停止，未评分")
			}
			if rec.Model != p.Model || rec.Endpoint != "/v1"+want || rec.Mismatch {
				return errors.New("Sub2API 用量模型或协议缺失、冲突，未评分")
			}
			effective = identity("sub-model", effective, rec.ResponseModel, rec.Channel)
		}
		if s.effective != "" && effective != s.effective {
			return errors.New("Sub2API 同轮上游模型映射变化，已停止，未评分")
		}
		s.effective = effective
		return nil
	}
	return errors.New("Sub2API 用量尚未入库或无法精确匹配，未评分；未补发推理")
}
