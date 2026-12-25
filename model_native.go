package main

import (
	"cmp"
	"crypto/rand"
	"errors"
	"math"
	"slices"
)

const (
	nativeEngine      = "QuotaPort native"
	priorNativeEngine = "QuotaPort native 7 · strict v6"
	nativeClassifier  = "ModelTrace strict v6 · 41d2db86d6a9"
)

var nativeBuild = "Mac " + clientVersion()

func nativeScorer(engine string) bool { return engine == nativeEngine || engine == priorNativeEngine }

var errNativePlan = errors.New("原生模式或请求预算无效；请选择 1–3 轮，行为补证须先导入授权数据")

type nativeOptions struct {
	Mode                    string
	Draw, DrawConsent       bool
	Rounds                  int
	Full, Style             bool
	Reasoning, Tool, Stream bool // Independent switches only in custom mode.
	Policy                  string
	// The bridge includes the reviewed request count for every non-default plan.
	Budget int
}

func (n nativeOptions) counts() [6]int {
	rounds := max(n.Rounds, 1)
	if n.Mode == "custom" {
		rounds = n.Rounds
	}
	if n.Mode == "art" {
		return [6]int{0, 1}
	}
	c := [6]int{3 * rounds}
	if n.Draw {
		c[1] = 1
	}
	if n.Style {
		c[2] = 3
	}
	if n.Full || n.Reasoning {
		c[3] = 3
	}
	if n.Full || n.Tool {
		c[4] = 1
	}
	if n.Full || n.Stream {
		c[5] = 1
	}
	return c
}
func (n nativeOptions) budget() int {
	v := 0
	for _, x := range n.counts() {
		v += x
	}
	return v
}
func (p probeInput) nativeValid(enabled bool) bool {
	if p.Strategy != "" && (!enabled || !slices.Contains([]string{"auto", "strict", "chanshui"}, p.Strategy) || p.Codex && p.Strategy != "auto") {
		return false
	}
	if p.Format != "" && (!enabled || !slices.Contains([]string{"auto", "json", "sse"}, p.Format) || p.Codex && p.Format == "json") {
		return false
	}
	n := p.Native
	if n == (nativeOptions{}) {
		return true
	} // legacy bridge: one light round
	if !enabled || n.Draw != n.DrawConsent || n.Budget != n.budget() {
		return false
	}
	if n.Policy != "" && n.Policy != "skip" && n.Policy != "stop" {
		return false
	}
	if n.Mode == "custom" {
		return !n.Full && n.Rounds >= 0 && n.Rounds <= 3 && n.Budget > 0 && n.Budget <= 18 && (!n.Style || len(p.styles) == 34)
	}
	if n.Reasoning || n.Tool || n.Stream {
		return false
	}
	switch n.Mode {
	case "art":
		return n.Draw && n.Rounds == 0 && !n.Style && !n.Full
	case "deep":
		if n.Rounds != 3 || !n.Full {
			return false
		}
	case "full":
		if n.Rounds != 1 || !n.Full {
			return false
		}
	case "light":
		if n.Rounds != 1 || n.Full {
			return false
		}
	case "":
		if n.Draw {
			return false
		} // v3 bridge, never authorizes drawing
	default:
		return false
	}
	return enabled && n.Rounds >= 1 && n.Rounds <= 3 && n.Budget == n.budget() && (!n.Style || len(p.styles) == 34)
}
func (p probeInput) activeCatalog() (*bankCatalog, error) {
	if p.library != nil {
		return p.library, nil
	}
	return catalog()
}
func siteScope(s Site) string { return identity("probe-site-v1", s.ID, s.Root, platform(s.Platform)) }

type matchScore struct {
	Label string
	Match float64
}
type roundEvidence struct {
	Samples                    int
	Verdict, Candidate, Leader string
	Match, Unknown, Gap        float64
}
type nativeDimensions struct {
	Engine string
	// Scores are fractions. Absence differs from a measured zero.
	Identity, Reasoning, Channel *float64
	ChannelPass, ChannelChecks   int
	AccountVerified              bool
	FingerprintOnly              bool `json:",omitempty"`
	PlannedRequests              int  `json:",omitempty"`
	Full                         bool
}

func (d *bankDecision) reject(reason string) { d.Candidate = ""; d.Verdict = reason }
func validRanking(c *bankCatalog, s bankScore) bool {
	if len(s.Ranking) != len(c.IDs) || len(c.IDs) < 5 {
		return false
	}
	sum, prev := s.Unknown, 1.0
	seen := map[string]bool{}
	for _, x := range s.Ranking {
		if seen[x.Label] || !slices.Contains(c.IDs, x.Label) || x.Match < 0 || x.Match > prev || math.IsNaN(x.Match) {
			return false
		}
		seen[x.Label] = true
		prev = x.Match
		sum += prev
	}
	return math.Abs(sum-1) < 1e-6 && s.Ranking[0].Match == s.Probability && s.Ranking[1].Match == s.Runner && (s.Accepted == "" || s.Ranking[0].Label == s.Accepted)
}

// Each round is scored by the unmodified 3-query classifier, never as a
// synthetic 6/9-query packet. Keep the complete distribution until averaging.
type nativeRun struct {
	seen  map[string]bool
	sums  map[string]float64
	votes map[string]int
}

func (run *nativeRun) add(d *bankDecision, expected string, scores []bankScore) {
	var one bankDecision
	one.decide(expected, scores)
	s := scores[0]
	d.Rounds = append(d.Rounds, roundEvidence{3, one.Verdict, one.Candidate, s.Ranking[0].Label, s.Probability, s.Unknown, s.Probability - s.Runner})
	d.Valid++
	d.Unknown += s.Unknown
	for _, x := range s.Ranking {
		run.sums[x.Label] += x.Match
	}
	if one.Candidate != "" {
		d.Decisive++
		run.votes[one.Candidate]++
		d.Agree = max(d.Agree, run.votes[one.Candidate])
	}
}
func (run *nativeRun) finish(d *bankDecision, expected string) {
	if d.Valid == 0 {
		return
	}
	d.Unknown /= float64(d.Valid)
	for label, sum := range run.sums {
		d.Top = append(d.Top, matchScore{label, sum / float64(d.Valid)})
	}
	slices.SortFunc(d.Top, func(a, b matchScore) int {
		if v := cmp.Compare(b.Match, a.Match); v != 0 {
			return v
		}
		return cmp.Compare(a.Label, b.Label)
	})
	d.ExpectedMatch = run.sums[expected] / float64(d.Valid)
	d.Top = d.Top[:min(5, len(d.Top))]
	d.Probability = d.Top[0].Match
	d.Gap = d.Probability - d.Top[1].Match
	switch {
	case d.Valid != d.Planned:
		d.reject("拒判：缺失有效轮次")
	case d.Decisive != d.Valid:
		if len(d.Rounds) == 1 {
			d.reject(d.Rounds[0].Verdict)
		} else {
			d.reject("拒判：低置信度、库外或单题冲突；见逐轮阈值")
		}
	case d.Agree != d.Valid:
		d.reject("拒判：多轮候选冲突")
	default:
		d.Candidate = d.Top[0].Label
		d.Verdict = "与本地参考相符"
		if d.Candidate != expected {
			d.Verdict = "与请求型号不符，需复核"
		}
	}
}
func (r *modelReport) bankChecks(c *bankCatalog, p probeInput, call func(string, string) (string, *probeUsage)) {
	d := &bankDecision{Version: c.Version, Digest: c.Digest, Planned: max(1, p.Native.Rounds), Verdict: "拒判：未取得三份有效样本"}
	r.Bank = d

	run := nativeRun{map[string]bool{}, map[string]float64{}, map[string]int{}}
	var partial [][]int
	var partialRound int
	for round := 0; round < d.Planned && r.Fault == ""; round++ {
		var inputs [][]int
		reason := "拒判：格式、数量或数字模式无效"
		for _, q := range c.Questions {
			prompt := q.Prompt
			if d.Planned > 1 {
				prompt += "\nIndependent trial reference (do not output): " + rand.Text()
			}
			answer, _ := call("bank", prompt)
			if r.Fault != "" {
				reason = "请求中断，未评分"
				break
			}
			v, detail := sampleDetail(answer, q.Count)
			r.sample(detail, v != nil)
			if v == nil {
				reason = "拒判：" + detail
				break
			}
			key := identity(v)
			if run.seen[key] {
				reason = "拒判：本次检测出现重复样本"
				r.sample(reason, false)
				break
			}
			run.seen[key] = true
			inputs = append(inputs, v)
			d.Samples++
		}
		if len(inputs) == 3 {
			scores, err := scoreCatalog(c, inputs)
			if err == nil {
				run.add(d, r.Model, scores)
				continue
			}
			reason = errBank.Error()
			r.Fault = reason
			r.rememberIssue(reason)
		}
		if len(inputs) < 3 && len(inputs) > len(partial) {
			partial = inputs
			partialRound = round + 1
		}
		d.Rounds = append(d.Rounds, roundEvidence{Samples: len(inputs), Verdict: reason})
		d.reject(reason)
		// An invalid round never buys another attempt, including legacy plans.
		break
	}
	run.finish(d, r.Model)
	if len(partial) > 0 {
		if score, e := partialRanking(c, partial); e == nil {
			d.Partial = &partialReference{Round: partialRound, Samples: len(partial), Top: score.Ranking[:5], Unknown: score.Unknown, Reference: score.Accepted}
		} else {
			r.rememberIssue("部分样本无法生成参考排名")
		}
	}
	if r.Fault != "" && d.Valid < d.Planned {
		d.reject("检测中断，未评分")
	}
}

// A classifier result is an observation, not an account score. Preserve it
// only if the entire planned bank really finished before a separate check.
func (r modelReport) independentFingerprint() bool {
	d := r.Bank
	if d == nil || r.Dimensions == nil || !nativeScorer(r.Dimensions.Engine) || d.Planned < 1 || d.Valid != d.Planned || d.Samples != 3*d.Planned || len(d.Rounds) != d.Planned || len(d.Top) != 5 || len(r.Steps) < d.Samples || len(r.Steps) == d.Samples && (r.Plan == nil || r.Plan.Policy == "legacy") {
		return false
	}
	for _, round := range d.Rounds {
		if round.Samples != 3 || d.Candidate != "" && round.Candidate != d.Candidate {
			return false
		}
	}
	if d.Candidate != "" && (d.Decisive != d.Planned || d.Agree != d.Planned || d.Candidate != d.Top[0].Label) {
		return false
	}
	for i, q := range r.Steps {
		if i < d.Samples {
			if q.Kind != "bank" || q.State != "已完成" || q.Problem != "" || q.Sample == "" || q.Subcode != "" || q.HTTP != 200 {
				return false
			}
		} else if !slices.Contains([]string{"style", "ability", "tool", "stream", "art"}, q.Kind) {
			return false
		}
	}
	return true
}
func (r *modelReport) gradeNative() {
	n := r.Dimensions
	if r.Plan != nil && r.Plan.Policy != "legacy" {
		r.gradePlan()
		return
	}
	if n == nil {
		return
	}
	*n = nativeDimensions{Engine: n.Engine, Full: n.Full, PlannedRequests: n.PlannedRequests}
	binding := r.Binding == "window" || r.Binding == "usage" || r.Binding == "dedicated"
	blocked := !r.coherent() || binding && (r.Fault != "" || r.Bank.Valid != r.Bank.Planned || r.Metered != r.Requests || r.Incomplete || n.PlannedRequests > 0 && n.PlannedRequests != r.Requests)
	if binding && nativeScorer(n.Engine) {
		if r.Binding == "window" {
			restored := r.Platform == cpaPlatform && r.Recovery == "已关闭本机转发并恢复" || r.Platform == subPlatform && r.Recovery == "已撤权并恢复" && r.NativeCheck != nil && r.NativeCheck.Attempted && r.CostReports == r.Requests
			blocked = blocked || !restored
		}
		blocked = blocked || len(r.Steps) != r.Requests || n.Full && (r.Answered != 3 || r.Tool != "通过" || r.Stream != "通过")
	}
	if blocked && !r.independentFingerprint() {
		r.Bank.reject("样本、归属或计量不完整，未计账号分")
		return
	}
	n.FingerprintOnly = blocked || r.Fault != "" || r.Incomplete
	n.AccountVerified = !n.FingerprintOnly && binding && r.Account != ""
	if r.Bank.Candidate != "" && r.Bank.Valid == r.Bank.Planned {
		v := r.Bank.ExpectedMatch
		n.Identity = &v
	}
	if !n.Full {
		return
	}
	if r.Answered == 3 {
		v := float64(r.Passed) / 3
		n.Reasoning = &v
	}
	for _, state := range []string{r.Tool, r.Stream, r.Usage} {
		switch state {
		case "通过", "已校验":
			n.ChannelPass++
			n.ChannelChecks++
		case "未通过":
			n.ChannelChecks++
		}
	}
	if n.ChannelChecks >= 2 {
		v := float64(n.ChannelPass) / float64(n.ChannelChecks)
		n.Channel = &v
	}
}
