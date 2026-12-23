package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Guard 0.1.7, ModelTrace c7faf6b. The exact files and license are documented
// in MODEL-MONITOR-NOTICES. Never load executable code or weights from a URL.
const (
	bankVersion     = "ModelTrace v6 · 2026-12-21 · c7faf6b"
	bankDigest      = "bd068528a2495887a119335e6c2c30be0a2260a6f99a738ca85b84e4e742b56b"
	scorerDigest    = "41d2db86d6a9cf6b1e8a4b6e57bf334279babcd2cecfd9c4800fe3e7a8bf72f8"
	challengeDigest = "97d6426e892daa544296abe64e91d399c7421dff21ef94c0a20f2913aa3ba200"
	bankOutputLimit = 2048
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
	IDs       []string
	Questions []bankQuestion
}

var errBank = errors.New("内置指纹库或本地评分引擎不可用，拒判")
var catalog = sync.OnceValues(func() (*bankCatalog, error) {
	for hash, raw := range map[string]string{bankDigest: bankJSON, scorerDigest: scorerJS, challengeDigest: bankChallenges} {
		if fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) != hash {
			return nil, errBank
		}
	}
	var bank struct {
		Schema string
		Models []struct {
			ID    string
			Count int `json:"response_count"`
		}
		Portable struct {
			Sources []string `json:"present_sources"`
		} `json:"v6_portable"`
	}
	c := new(bankCatalog)
	if json.Unmarshal([]byte(bankJSON), &bank) != nil || bank.Schema != "absolute-dominance-v6-bank" || len(bank.Models) != 23 || json.Unmarshal([]byte(bankChallenges), &c.Questions) != nil || len(c.Questions) != 3 {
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
	return c, nil
})

// Only plain integer arrays are re-encoded for the JS context. Do not salvage
// numbers from prose, a partial array, a copied pattern or a repeated answer.
func bankSample(raw string, n int) []int {
	var v []int
	if len(raw) > 5000 || json.Unmarshal([]byte(raw), &v) != nil || len(v)*5 < n*4 || len(v)*5 > n*6 {
		return nil
	}
	var seen [356]bool
	distinct, run := 0, 0
	for i, x := range v {
		if x < 1 || x > 355 {
			return nil
		}
		if !seen[x] {
			seen[x] = true
			distinct++
		}
		if i >= 2 && x-v[i-1] == v[i-1]-v[i-2] {
			run++
			if run >= 8 {
				return nil
			}
		} else {
			run = 0
		}
	}
	if distinct < 32 {
		return nil
	}
	for k := 1; k <= len(v)/2; k++ {
		if slices.Equal(v[k:], v[:len(v)-k]) {
			return nil
		}
	}
	return v
}

type bankScore struct {
	Accepted    string  `json:"accepted_model"`
	Probability float64 `json:"probability"`
	Unknown     float64 `json:"unknown_probability"`
	Runner      float64 `json:"runner_up_probability"`
}
type bankDecision struct {
	Version, Verdict, Candidate string
	Probability, Unknown        float64
	Samples                     int
}

func (d *bankDecision) decide(expected string, scores []bankScore) {
	d.Verdict = "拒判：低置信度或库外样本"
	if len(scores) != 4 {
		return
	}
	agg := scores[0]
	d.Probability, d.Unknown = agg.Probability, agg.Unknown
	if agg.Accepted == "" || agg.Probability < .60 || agg.Probability > 1 || agg.Probability < 3.5*agg.Runner || agg.Probability < 2*agg.Unknown {
		return
	}
	for _, s := range scores[1:] {
		if s.Accepted != "" && s.Accepted != agg.Accepted {
			d.Verdict = "拒判：单题与合并评分冲突"
			return
		}
	}
	d.Candidate = agg.Accepted
	d.Verdict = "与内置参考相符"
	if agg.Accepted != expected {
		d.Verdict = "与请求型号不符，需复核"
	}
}

func (r *modelReport) compareBank(c *bankCatalog, call func(string, string) (string, *probeUsage)) {
	d := &bankDecision{Version: bankVersion, Verdict: "拒判：未取得三份有效样本"}
	r.Bank = d
	var inputs [][]int
	for _, q := range c.Questions {
		answer, _ := call("bank", q.Prompt)
		if r.Fault != "" {
			return
		}
		v := bankSample(answer, q.Count)
		if v == nil {
			d.Verdict = "拒判：格式、数量或数字模式无效"
			return
		}
		for _, prior := range inputs {
			if slices.Equal(v, prior) {
				d.Verdict = "拒判：重复样本"
				return
			}
		}
		inputs = append(inputs, v)
		d.Samples++
	}
	scores, err := scoreBank(inputs)
	if err != nil {
		d.Verdict = errBank.Error()
		return
	}
	d.decide(r.Model, scores)
}
