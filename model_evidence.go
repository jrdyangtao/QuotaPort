package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// The payload following a newline is a single pre-token in cl100k and
// o200k (only lowercase letters or uncased letters). No general text is read.
var tokenWords = [3]string{"a", strings.Repeat("潮汐穿过海湾", 8), strings.Repeat("げんごしょり", 8)}
var errVocabulary = errors.New("词表不可读或 SHA-256 不匹配。仅支持官方 cl100k_base / o200k_base 原始文件")

func loadVocabulary(path string) (string, [2]int, error) {
	var counts [2]int
	if path == "" {
		return "", counts, nil
	}
	if !filepath.IsAbs(path) {
		return "", counts, errVocabulary
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", counts, errVocabulary
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 5<<20 {
		return "", counts, errVocabulary
	}
	raw, err := io.ReadAll(io.LimitReader(f, 5<<20))
	if err != nil {
		return "", counts, errVocabulary
	}
	var name string
	switch fmt.Sprintf("%x", sha256.Sum256(raw)) {
	case "223921b76ee99bde995b7ff738513eef100fb51d18c93597a113bcffe865b2a7":
		name = "cl100k_base"
	case "446a9538cb6c348e3516120d7c08b09f57c36495e2acfffe59a5bf8b0cfb1a2d":
		name = "o200k_base"
	default:
		return "", counts, errVocabulary
	}
	ranks := map[string]int{}
	for line := range bytes.Lines(raw) {
		a, b, ok := bytes.Cut(bytes.TrimSpace(line), []byte(" "))
		v, e := base64.StdEncoding.DecodeString(string(a))
		n, ne := strconv.Atoi(string(b))
		if !ok || e != nil || ne != nil {
			return "", counts, errVocabulary
		}
		ranks[string(v)] = n
	}
	for i := range counts {
		counts[i] = bpeCount(tokenWords[i+1], ranks) - bpeCount(tokenWords[0], ranks)
	}
	return name, counts, nil
}
func bpeCount(piece string, ranks map[string]int) int {
	parts := make([]string, len(piece))
	for i := range parts {
		parts[i] = piece[i : i+1]
	}
	for {
		best, pos := math.MaxInt, -1
		for i := 1; i < len(parts); i++ {
			if rank, ok := ranks[parts[i-1]+parts[i]]; ok && rank < best {
				best, pos = rank, i
			}
		}
		if pos < 0 {
			return len(parts)
		}
		parts[pos-1] += parts[pos]
		parts = append(parts[:pos], parts[pos+1:]...)
	}
}

type challenge struct{ prompt, answer string }

func challenges() [3]challenge {
	// Independently generated parameters; never send the answer or an old transcript.
	a, b, c := rand.IntN(70)+23, rand.IntN(41)+13, rand.IntN(20)+3
	order := rand.Perm(4)
	letters := "ABCD"
	var names string
	for _, i := range order {
		names += letters[i : i+1]
	}
	d, e, g, h, k := rand.IntN(15)+1, rand.IntN(12)+3, rand.IntN(11)+1, rand.IntN(13)+1, rand.IntN(10)+1
	return [3]challenge{
		{fmt.Sprintf("Compute (%d * %d + %d) modulo 97. Output only the decimal integer.", a, b, c), strconv.Itoa((a*b + c) % 97)},
		{fmt.Sprintf("Four distinct runners A,B,C,D finish without ties. %c finishes before %c. %c finishes before %c. %c finishes before %c. Return the full ordering first to last as four letters without spaces.", names[2], names[3], names[0], names[1], names[1], names[2]), names},
		{fmt.Sprintf("Directed graph edges with costs: S->X %d, X->T %d, S->Y %d, Y->T %d, X->Y %d. No other edges. Minimum cost S to T? Output only the integer.", d, e, g, h, k), strconv.Itoa(min(d+e, g+h, d+k+h))},
	}
}

type fingerprint struct {
	Histogram                    [10]int
	Choices                      uint16
	Delta                        [2]int
	Numeric, Behavior, Tokenizer bool
}

func (f *fingerprint) numbers(raw string) {
	var ns []*int
	if json.Unmarshal([]byte(raw), &ns) != nil || len(ns) != 48 {
		return
	}
	var bins [10]int
	for _, n := range ns {
		if n == nil || *n < 0 || *n >= 100 {
			return
		}
		bins[*n/10]++
	}
	f.Histogram = bins
	f.Numeric = true
}
func (f *fingerprint) choices(raw string) {
	if len(raw) != 12 || strings.Trim(raw, "AB") != "" {
		return
	}
	for i, v := range raw {
		if v == 'B' {
			f.Choices |= 1 << i
		}
	}
	f.Behavior = true
}

const (
	unknown       = "未知"
	similar       = "与基线相符"
	changedSignal = "偏离基线"
)

type modelReport struct {
	Quick                       *quickReport        `json:",omitempty"`
	Build, Strategy, Classifier string              `json:",omitempty"`
	FormatMode                  string              `json:",omitempty"`
	Recovery, RecoveryFault     string              `json:",omitempty"`
	NativeCheck                 *nativeVerification `json:",omitempty"`
	proof                       *nativeBinding
	Plan                        *nativePlanReport `json:",omitempty"`
	Steps                       []probeStep       `json:",omitempty"`
	FirstIssue                  string            `json:",omitempty"`
	Art                         *artSummary       `json:",omitempty"`
	artwork                     []byte

	SiteScope                                                             string            `json:",omitempty"`
	Dimensions                                                            *nativeDimensions `json:",omitempty"`
	Audit                                                                 *auditSummary     `json:",omitempty"`
	Engine                                                                string            `json:",omitempty"`
	Platform                                                              string            `json:",omitempty"`
	Target                                                                string            `json:",omitempty"` // Intended row, never substituted for observed Account.
	Binding                                                               string            `json:",omitempty"` // codex: specified only; usage: observed after routing.
	Receipts                                                              []string          `json:",omitempty"` // Opaque site-local row marks, never request IDs.
	Cost                                                                  float64           `json:",omitempty"`
	CostReports                                                           int               `json:",omitempty"`
	Account                                                               string            `json:",omitempty"`
	SelfTest                                                              string            `json:",omitempty"`
	Bank                                                                  *bankDecision     `json:",omitempty"`
	At                                                                    int64
	Channel, Model, Protocol                                              string
	Reasoning, CacheWritten, ReasoningReports, CacheReports, WriteReports int
	Requests, Metered, Input, Output, Cached                              int
	Fault                                                                 string
	Incomplete                                                            bool
	Tool, Stream, Cache, Usage                                            string
	Passed, Answered                                                      int
	Results                                                               [3]string
	Features                                                              fingerprint
	Vocabulary                                                            string
	Expected                                                              [2]int
	Reference                                                             bool
	Baseline                                                              int
	Cohort                                                                string
	Numbers, Behavior, Tokens, Identity, Ability                          string
	ReviewIdentity, ReviewAbility                                         bool
}

func (r modelReport) issue() bool {
	if r.Quick != nil && r.coherent() {
		return r.Quick.Hits < r.Quick.Planned
	}
	return r.RecoveryFault != "" || r.Audit != nil && r.Audit.Suspect && r.coherent() || r.Bank != nil && r.Bank.Candidate != "" && r.Bank.Candidate != r.Model || r.Fault != "" && r.Fault != "已取消" && !r.Incomplete || r.Identity == "身份疑点" || r.Ability == "能力下降迹象"
}
func (r modelReport) coherent() bool {
	if q := r.Quick; q != nil && (r.Incomplete || r.Binding != "window" || r.Engine != quickEngine || r.Recovery == "" || q.Planned != r.Requests || len(q.Trials) != q.Planned) {
		return false
	}
	if r.RecoveryFault != "" || r.NativeCheck != nil && (r.NativeCheck.State != "complete" || r.NativeCheck.Passed != r.Requests || r.Recovery != "已撤权并恢复") {
		return false
	}
	if a := r.Audit; a != nil && a.Document != nil && (a.Verification.State != "complete" || a.Verification.Passed != r.Requests || a.Reported != r.Requests) {
		return false
	}
	switch r.Binding {
	case "":
		return true
	case "codex":
		return r.Account != "" && r.Protocol == responsesProtocol && len(r.Receipts) == 0
	case "dedicated", "window":
		if r.Target == "" || r.Target != r.Account || r.Fault != "" {
			return false
		}
		fallthrough
	case "usage":
		if r.Account == "" || r.Requests == 0 || len(r.Receipts) != r.Requests {
			return false
		}
		for _, m := range r.Receipts {
			if m != r.Account {
				return false
			}
		}
		return true
	default:
		return false
	}
}
func (r modelReport) complete() bool {
	return r.coherent() && r.Bank == nil && r.Requests == 12 && r.Fault == "" && r.Features.Numeric && r.Features.Behavior && r.Features.Tokenizer && r.Answered == 3 && r.Metered == r.Requests
}
func (r *modelReport) evaluate(history []modelReport, enroll bool) {
	if r.Quick != nil {
		return
	}
	if len(r.Steps) > 0 {
		state := "仅渠道，未验证账号"
		switch r.Binding {
		case "codex":
			state = "已指定，非独立核验"
		case "usage", "window", "dedicated":
			state = "归属未通过，不计账号分"
			if r.coherent() && r.Fault == "" {
				state = "归属已核验"
			}
		}
		for i := range r.Steps {
			if r.NativeCheck != nil {
				r.Steps[i].Attribution = r.nativeStep(i)
			} else {
				r.Steps[i].Attribution = state
			}
		}
	}
	if r.Dimensions != nil {
		defer r.gradeNative()
	}
	r.ReviewIdentity, r.ReviewAbility, r.Reference = false, false, false
	r.Cohort, r.Baseline = "", 0
	r.Identity, r.Ability, r.Numbers, r.Tokens, r.Behavior = unknown, unknown, unknown, unknown, unknown
	if !r.coherent() {
		if r.Fault == "" {
			r.Fault = errReceipt.Error()
		}
		if r.Bank != nil {
			if !r.independentFingerprint() {
				r.Bank.reject("归属证据不足，未评分")
			}
			// Only channel observations can survive a failed account proof.
			if r.Dimensions != nil {
				return
			}
		}
		if r.Plan != nil {
			return
		}
		if r.Binding == "dedicated" {
			r.Features = fingerprint{}
			r.Tool, r.Stream, r.Cache = unknown, unknown, unknown
		}
		r.Passed, r.Answered = 0, 0
		r.Results = [3]string{unknown, unknown, unknown}
		return
	}
	if r.Plan != nil || r.Art != nil || r.Bank != nil || r.SelfTest != "" || r.Audit != nil {
		return
	}
	var refs []modelReport
	var previous *modelReport
	for i := len(history) - 1; i >= 0; i-- {
		p := &history[i]
		if p.Plan != nil || p.SiteScope != "" && p.SiteScope != r.SiteScope || p.Bank != nil || p.Binding != r.Binding || p.Account != r.Account || p.Channel != r.Channel || p.Model != r.Model || protocolName(p.Protocol) != protocolName(r.Protocol) {
			continue
		}
		if previous == nil {
			previous = p
		}
		if p.Reference && p.complete() && p.Passed == 3 {
			refs = append(refs, *p)
			if len(refs) == 3 {
				break
			}
		}
	}
	r.Baseline = len(refs)
	if enroll {
		r.Reference = r.complete() && r.Passed == 3
		return
	}
	if len(refs) < 3 || r.Fault != "" || r.Binding != "" && !r.complete() {
		return
	}
	r.Cohort = identity(refs[0].At, refs[1].At, refs[2].At)
	if r.Answered == 3 {
		if r.Passed <= 1 {
			r.Ability = "能力下降迹象"
		} else if r.Passed == 3 {
			r.Ability = similar
		}
	}
	// Use one vote per family. A chatty proxy, a returned model label, usage
	// totals and optional local BPE alignment are not additional identity votes.
	f := r.Features
	if f.Numeric {
		var distance, spread float64
		for i, n := range f.Histogram {
			mean := float64(refs[0].Features.Histogram[i]+refs[1].Features.Histogram[i]+refs[2].Features.Histogram[i]) / 3
			distance += math.Abs(float64(n)-mean) / 96
			for _, p := range refs {
				spread += math.Abs(float64(p.Features.Histogram[i])-mean) / 288
			}
		}
		if spread <= .25 {
			if distance > max(.38, 2*spread) {
				r.Numbers = changedSignal
			} else if distance <= .25 {
				r.Numbers = similar
			}
		}
	}
	if f.Behavior {
		stable, different := 0, 0
		for bit := uint16(1); bit < 1<<12; bit <<= 1 {
			v := refs[0].Features.Choices & bit
			if v == refs[1].Features.Choices&bit && v == refs[2].Features.Choices&bit {
				stable++
				if v != f.Choices&bit {
					different++
				}
			}
		}
		if stable >= 8 {
			if different*2 >= stable {
				r.Behavior = changedSignal
			} else if different <= 1 {
				r.Behavior = similar
			}
		}
	}
	if f.Tokenizer {
		a := refs[0].Features.Delta
		if a == refs[1].Features.Delta && a == refs[2].Features.Delta {
			if r.Vocabulary != "" && a != r.Expected {
				// Supplied tokenizer contradicts the historical anchor. Do not resolve this disagreement by voting twice.
				r.Tokens = unknown
			} else if f.Delta == a {
				r.Tokens = similar
			} else if f.Delta[0] != a[0] && f.Delta[1] != a[1] {
				r.Tokens = changedSignal
			}
		}
	}
	if r.complete() {
		// Numerical and style behavior can be correlated. Require an independent
		// tokenizer discrepancy; never combine them alone into an identity alert.
		if r.Tokens == changedSignal && (r.Numbers == changedSignal || r.Behavior == changedSignal) {
			r.Identity = "身份疑点"
		} else if r.Tokens == similar && r.Numbers == similar && r.Behavior == similar {
			r.Identity = similar
		}
	}
	if previous != nil && previous.Cohort == r.Cohort {
		r.ReviewAbility = r.Ability == "能力下降迹象" && previous.Ability == r.Ability
		r.ReviewIdentity = r.Identity == "身份疑点" && previous.Identity == r.Identity
	}
}
