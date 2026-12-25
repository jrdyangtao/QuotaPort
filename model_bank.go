package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Guard 0.1.7, ModelTrace c7faf6b. The exact files and license are documented
// in MODEL-MONITOR-NOTICES. The executable scorer and prompts are always embedded, never updated over HTTP.
const (
	bankVersion     = "ModelTrace v6 · 2026-12-21 · c7faf6b"
	bankDigest      = "bd068528a2495887a119335e6c2c30be0a2260a6f99a738ca85b84e4e742b56b"
	scorerDigest    = "41d2db86d6a9cf6b1e8a4b6e57bf334279babcd2cecfd9c4800fe3e7a8bf72f8"
	challengeDigest = "97d6426e892daa544296abe64e91d399c7421dff21ef94c0a20f2913aa3ba200"
	bankOutputLimit = 4096
	fullOutputLimit = 1536
	artOutputLimit  = 8192
)

//go:embed third_party/modeltrace/unified_bank.json
var bankJSON string

//go:embed third_party/modeltrace/fingerprint-core.mjs
var scorerJS string

//go:embed third_party/modeltrace/challenges.json
var bankChallenges string

type bankQuestion struct {
	Prompt string
	Count  int `json:"expected_count"`
}
type bankCatalog struct {
	Raw, Version, Digest, Built string
	IDs                         []string
	Questions                   []bankQuestion
}

var errBank = errors.New("内置指纹库或本地评分引擎不可用，拒判")
var catalog = sync.OnceValues(func() (*bankCatalog, error) {
	for hash, raw := range map[string]string{bankDigest: bankJSON, scorerDigest: scorerJS, challengeDigest: bankChallenges} {
		if fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) != hash {
			return nil, errBank
		}
	}
	return parseCatalog(bankJSON, bankVersion, bankDigest)
})

func parseCatalog(raw, version, digest string) (*bankCatalog, error) {
	var bank struct {
		Built  string `json:"built_at"`
		Schema string
		Models []struct {
			ID    string
			Count int `json:"response_count"`
		}
		Portable struct {
			Sources []string `json:"present_sources"`
		} `json:"v6_portable"`
	}
	c := &bankCatalog{Raw: raw, Version: version, Digest: digest}
	if json.Unmarshal([]byte(raw), &bank) != nil || bank.Schema != "absolute-dominance-v6-bank" || len(bank.Models) != 23 || json.Unmarshal([]byte(bankChallenges), &c.Questions) != nil || len(c.Questions) != 3 {
		return nil, errBank
	}
	for _, m := range bank.Models {
		if m.ID == "" || safeSlug(m.ID) != m.ID || m.Count <= 0 || slices.Contains(c.IDs, m.ID) {
			return nil, errBank
		}
		c.IDs = append(c.IDs, m.ID)
	}
	if !slices.Equal(c.IDs, bank.Portable.Sources) {
		return nil, errBank
	}
	c.Built = bank.Built
	return c, nil
}

// Only plain integer arrays are re-encoded for the JS context. Do not salvage
// numbers from prose, a partial array, a copied pattern or a repeated answer.
func bankSample(raw string, n int) []int { v, _ := sampleDetail(raw, n); return v }
func sampleDetail(raw string, n int) ([]int, string) {
	raw = strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "\ufeff")), "\r\n", "\n")
	for _, prefix := range []string{"```json\n", "```JSON\n", "```\n"} {
		if strings.HasPrefix(raw, prefix) && strings.HasSuffix(raw, "```") {
			raw = strings.TrimSpace(raw[len(prefix) : len(raw)-3])
			break
		}
	}

	var v []int
	if len(raw) > 8192 || !strings.HasPrefix(raw, "[") || json.Unmarshal([]byte(raw), &v) != nil {
		return nil, "非完整 JSON 整数数组；请核对分段、截断或额外说明"
	}
	if len(v)*5 < n*4 || len(v)*5 > n*6 {
		return nil, fmt.Sprintf("数量 %d，期望 %d（允许 ±20%%）；核对输出上限", len(v), n)
	}
	var seen [356]bool
	distinct, run := 0, 0
	for i, x := range v {
		if x < 1 || x > 355 {
			return nil, "值越界或空值；要求 1–355 整数"
		}
		if !seen[x] {
			seen[x] = true
			distinct++
		}
		if i >= 2 && x-v[i-1] == v[i-1]-v[i-2] {
			run++
			if run >= 8 {
				return nil, "连续等差模式，拒绝规则样本"
			}
		} else {
			run = 0
		}
	}
	if distinct < 32 {
		return nil, "不同数字少于 32，样本多样性不足"
	}
	for k := 1; k <= len(v)/2; k++ {
		if slices.Equal(v[k:], v[:len(v)-k]) {
			return nil, "重复周期；核对缓存或固定回答"
		}
	}
	return v, fmt.Sprintf("有效 %d / 期望 %d", len(v), n)
}

type bankScore struct {
	Ranking     []matchScore
	Accepted    string  `json:"accepted_model"`
	Probability float64 `json:"probability"`
	Unknown     float64 `json:"unknown_probability"`
	Runner      float64 `json:"runner_up_probability"`
}

// A partial round is a display-only reference. It has no identity vote,
// probability of identity, or effect on any account dimension.
type partialReference struct {
	Reference      string `json:",omitempty"`
	Round, Samples int
	Top            []matchScore
	Unknown        float64
}
type bankDecision struct {
	Partial                         *partialReference `json:",omitempty"`
	Digest                          string            `json:",omitempty"`
	Top                             []matchScore      `json:",omitempty"`
	Rounds                          []roundEvidence   `json:",omitempty"`
	Planned, Valid, Decisive, Agree int
	Gap, ExpectedMatch              float64
	Supplement                      *styleReport `json:",omitempty"`
	Version, Verdict, Candidate     string
	Probability, Unknown            float64
	Samples                         int
}

func (d *bankDecision) decide(expected string, scores []bankScore) {
	d.Candidate = ""
	d.Verdict = "拒判：低置信度或库外样本"
	if len(scores) != 4 {
		return
	}
	agg := scores[0]
	d.Probability, d.Unknown = agg.Probability, agg.Unknown
	var reasons []string
	if agg.Accepted == "" {
		reasons = append(reasons, "严格分类器未接受")
	}
	if agg.Probability < .60 || agg.Probability > 1 {
		reasons = append(reasons, "首位未达 60%")
	}
	if agg.Probability < 3.5*agg.Runner {
		reasons = append(reasons, "首位不足次位 3.5 倍")
	}
	if agg.Probability < 2*agg.Unknown {
		reasons = append(reasons, "首位不足库外 2 倍")
	}
	if len(reasons) > 0 {
		d.Verdict = "拒判：低置信度或库外 · " + strings.Join(reasons, "、")
		return
	}
	for _, s := range scores[1:] {
		if s.Accepted != "" && s.Accepted != agg.Accepted {
			d.Verdict = "拒判：单题与合并评分冲突"
			return
		}
	}
	d.Candidate = agg.Accepted
	d.Verdict = "与本地参考相符"
	if agg.Accepted != expected {
		d.Verdict = "与请求型号不符，需复核"
	}
}
