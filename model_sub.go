package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// The operator supplies an existing binding. Never fetch a key list, export
// credentials, set routing headers or accept a per-account destination URL.
type subTarget struct {
	Mark, Secret   string
	GroupID, KeyID int64
}

type subBinding struct{ group, key int64 }

var (
	errSubSetup  = errors.New("请为每个目标填写不同的已有单账号分组 ID、对应 Key ID 和专用推理 Key；不能使用普通池或管理密钥")
	errSubGroup  = errors.New("无法核实专用分组：需启用的 OpenAI 单账号分组、无回退及模型路由，并允许读取分组统计；未发推理")
	errSubMember = errors.New("无法核实唯一成员：请确认分组只包含所选可调度账号，允许读取账号分组并刷新列表；未发推理")
)

func (p probeInput) subJobs(d probeDirectory, t probeSite) ([]probeJob, error) {
	if !p.Dedicated || p.Site == "" || platform(t.site.Platform) != subPlatform || !p.Confirm || p.Codex || p.SelfTest || p.Verify || p.NoAuth || p.Endpoint != "" || p.Secret != "" || len(p.Accounts)+len(p.Routes) != 0 || len(p.SubTargets) < 1 || len(p.SubTargets) > maxProbeBatch || (p.Protocol != chatProtocol && p.Protocol != responsesProtocol) {
		return nil, errSubSetup
	}
	inputs := p.SubTargets
	p.SubTargets = nil
	p.Endpoint = t.site.Root
	var jobs []probeJob
	marks, secrets := map[string]bool{}, map[string]bool{}
	groups, keys := map[int64]bool{}, map[int64]bool{}
	for _, in := range inputs {
		if _, ok := t.rows[in.Mark]; !ok || marks[in.Mark] {
			return nil, errAccountChanged
		}
		if in.GroupID <= 0 || in.GroupID >= 1<<53 || in.KeyID <= 0 || in.KeyID >= 1<<53 || in.Secret == "" || groups[in.GroupID] || keys[in.KeyID] || secrets[in.Secret] {
			return nil, errSubSetup
		}
		marks[in.Mark], groups[in.GroupID], keys[in.KeyID], secrets[in.Secret] = true, true, true, true
		q := p
		q.Secret = in.Secret
		q.binding = &subBinding{group: in.GroupID, key: in.KeyID}
		if err := d.validateInference(q); err != nil {
			return nil, err
		}
		jobs = append(jobs, probeJob{input: q, mark: in.Mark, snapshot: t})
	}
	return jobs, nil
}

// Only read paginated admin DTOs. The account list used by the dashboard is
// filtered: counting its visible rows alone cannot prove group isolation.
// Require the independent group-wide count as well as live lite membership.
func (s *usageProbe) inspectPages(ctx context.Context, client *http.Client, p probeInput, path string, invalid error, inspect func(int64, json.RawMessage) error) error {
	seen := map[int64]bool{}
	total := -1
	for page := 1; page <= 100; page++ {
		if err := p.check(); err != nil {
			return err
		}
		u := fmt.Sprintf("%s/api/v1/admin/%spage=%d&page_size=100", s.site.site.Root, path, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return invalid
		}
		req.Header.Set("X-API-Key", s.site.key)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Cache-Control", "no-store")
		res, err := sendProbe(client, req)
		if err != nil {
			return fmt.Errorf("专组预检 · %w", err)
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return fmt.Errorf("专组预检 HTTP %d · %w", res.StatusCode, invalid)
		}
		raw, err := readLimitedProbeBody(res, 4<<20)
		res.Body.Close()
		var doc struct {
			Code *int
			Data struct {
				Page, Pages, Total int
				Items              []json.RawMessage
			}
		}
		if err != nil || !uniqueJSON(raw) || json.Unmarshal(raw, &doc) != nil || doc.Code == nil || *doc.Code != 0 {
			return invalid
		}
		d := doc.Data
		if page == 1 {
			total = d.Total
		}
		if d.Page != page || d.Pages < page || d.Pages > 100 || d.Total != total || total < 1 || total > 10000 || len(d.Items) == 0 || len(d.Items) > 100 {
			return invalid
		}
		for _, item := range d.Items {
			var row struct{ ID int64 }
			if json.Unmarshal(item, &row) != nil || row.ID <= 0 || seen[row.ID] {
				return invalid
			}
			seen[row.ID] = true
			if err := inspect(row.ID, item); err != nil {
				return err
			}
		}
		if page == d.Pages {
			if len(seen) != total {
				return invalid
			}
			return nil
		}
	}
	return invalid
}

func (s *usageProbe) preflight(ctx context.Context, client *http.Client, p probeInput) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	want := p.binding.group
	found := false
	err := s.inspectPages(ctx, client, p, "groups?", errSubGroup, func(id int64, raw json.RawMessage) error {
		if id != want {
			return nil
		}
		var g struct {
			Platform, Status string
			Count            int             `json:"account_count"`
			Routing          *bool           `json:"model_routing_enabled"`
			Fallback         json.RawMessage `json:"fallback_group_id"`
			Invalid          json.RawMessage `json:"fallback_group_id_on_invalid_request"`
			Members          []struct {
				Account int64 `json:"account_id"`
				Group   int64 `json:"group_id"`
			} `json:"account_groups"`
		}
		if json.Unmarshal(raw, &g) != nil || g.Platform != "openai" || g.Status != "active" || g.Count != 1 || g.Routing == nil || *g.Routing || string(g.Fallback) != "null" || string(g.Invalid) != "null" {
			return errSubGroup
		}
		if g.Members != nil && (len(g.Members) != 1 || g.Members[0].Account != s.site.rows[s.target].ID || g.Members[0].Group != want) {
			return errSubMember
		}
		found = true
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return errSubGroup
	}
	found = false
	err = s.inspectPages(ctx, client, p, "accounts?platform=openai&type=oauth&lite=1&", errSubMember, func(id int64, raw json.RawMessage) error {
		var a struct {
			Groups []int64 `json:"group_ids"`
		}
		if json.Unmarshal(raw, &a) != nil {
			return errSubMember
		}
		for _, group := range a.Groups {
			if group != want {
				continue
			}
			var record Fields
			if found || id != s.site.rows[s.target].ID || json.Unmarshal(raw, &record) != nil {
				return errSubMember
			}
			fresh := Row{ID: id}
			applySubState(&fresh, record, time.Now().Unix())
			if fresh.Status != "active" || fresh.Schedulable == nil || !*fresh.Schedulable || probeMark(s.site.site, fresh) != s.target {
				return errSubMember
			}
			found = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return errSubMember
	}
	return p.check()
}
