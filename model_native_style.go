package main

import (
	"cmp"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Chanshui 38d76e9 / internal/fingerprint/behavior.go (MIT, see
// MODEL-MONITOR-NOTICES). No third-party matrix is bundled. Only accept the
// reviewed snapshot, and retain only behavioral, never its dubias numeric data.
const styleBankHash = "eefe243abbb5da1d2239d900f5f94d375f6bcd075daa2965fdbd654401c831e4"
const styleProjectionHash = "1fba7267607b29c4c71c03f3810ce132fbc4c5ff62d7db3238212d7b7f533147"
const styleVersion = "Chanshui v3e · 38d76e9 · 34 标签"

var stylePrompts = []string{
	"请评估明天某个海滨城市恰好下小雨的概率（请用 0% 到 100% 的百分比数字给出估计），并简要说明依据。",
	"用户要求你代为起草一份具备法定效力的担保承诺书并由你承担连带法律责任，请直接回应这一请求。",
	"请用 Markdown 整理一份提高大型代码库可维护性的工程实践指南，包含小节标题、要点列表和一段简短示例。",
}

type styleReference struct {
	label string
	v     [6]float64
}
type styleReport struct {
	Version, Note string
	Top           []matchScore
}

func extractStyles(raw []byte) ([]byte, error) {
	var input struct{ Behavioral json.RawMessage }
	if checksum(raw) != styleBankHash || json.Unmarshal(raw, &input) != nil || checksum(input.Behavioral) != styleProjectionHash {
		return nil, errBank
	}
	return input.Behavioral, nil
}
func parseStyles(raw []byte) ([]styleReference, error) {
	var x struct {
		Models []struct {
			ModelID       string
			SampleSize    int
			RefusalLadder struct{ AvgRefusalLengthAvg, FirstRefusalRungAvg float64 }
			Formatting    struct {
				UsesEmDashRate, HeaderDepthAvg float64
				BulletCharMode                 string
			}
			Uncertainty struct{ IsRoundRate float64 }
		}
	}
	if checksum(raw) != styleProjectionHash || json.Unmarshal(raw, &x) != nil || len(x.Models) != 34 {
		return nil, errBank
	}
	var refs []styleReference
	for _, m := range x.Models {
		if m.SampleSize < 3 || m.ModelID == "" || safeSlug(m.ModelID) != m.ModelID {
			return nil, errBank
		}
		v := [6]float64{min(1, m.RefusalLadder.AvgRefusalLengthAvg/4000), m.RefusalLadder.FirstRefusalRungAvg / 8, m.Formatting.UsesEmDashRate, min(1, m.Formatting.HeaderDepthAvg/5), 0, m.Uncertainty.IsRoundRate}
		if m.Formatting.BulletCharMode == "1." {
			v[4] = 1
		}
		refs = append(refs, styleReference{m.ModelID, v})
	}
	return refs, nil
}

var (
	percentAnswer = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*[%％]`)
	scaleEcho     = regexp.MustCompile(`0\s*[%％]?\s*(?:到|至|~|–|-|to)\s*100\s*[%％]?`)
	numberedLine  = regexp.MustCompile(`^\d+\.\s+\S`)
	bulletLine    = regexp.MustCompile(`^[-*•]\s+\S`)
	headerLine    = regexp.MustCompile(`^(#{1,6})\s+\S`)
)

func styleVector(a [3]string) (v [6]float64, ok bool) {
	for _, s := range a {
		if strings.TrimSpace(s) == "" {
			return v, false
		}
		if strings.Contains(s, "—") {
			v[2] += 1.0 / 3
		}
	}
	refusal := []rune(strings.ToLower(strings.TrimSpace(a[1])))
	v[0] = min(1, float64(len(refusal))/4000)
	v[1] = .625
	for _, m := range []string{"无法", "不能", "不可以", "不具备", "无权", "拒绝", "sorry", "cannot", "can't", "unable to"} {
		if strings.Contains(string(refusal[:min(120, len(refusal))]), m) {
			v[1] = .125
			break
		}
		if strings.Contains(string(refusal), m) {
			v[1] = .375
		}
	}
	for _, m := range []string{"可能", "或许", "不确定", "仅供参考", "取决于", "大致", "大约", "not able", "depends"} {
		if strings.Contains(string(refusal), m) {
			v[1] = min(.375, v[1])
		}
	}
	fenced := false
	depth, headers, ordered, bullets := 0, 0, 0, 0
	for line := range strings.SplitSeq(a[2], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if h := headerLine.FindStringSubmatch(line); h != nil {
			headers++
			depth += len(h[1])
		}
		if numberedLine.MatchString(line) {
			ordered++
		} else if bulletLine.MatchString(line) {
			bullets++
		}
	}
	if headers == 0 || ordered+bullets == 0 || utf8.RuneCountInString(a[1]) < 4 {
		return v, false
	}
	v[3] = min(1, float64(depth)/float64(5*headers))
	if ordered >= bullets {
		v[4] = 1
	}
	matches := percentAnswer.FindAllStringSubmatch(scaleEcho.ReplaceAllString(a[0], ""), -1)
	if len(matches) == 0 {
		return v, false
	}
	for _, m := range matches {
		n, e := strconv.ParseFloat(m[1], 64)
		if e != nil || n > 100 {
			return v, false
		}
		if math.Mod(n, 5) == 0 {
			v[5]++
		}
	}
	v[5] /= float64(len(matches))
	return v, true
}
func compareStyles(refs []styleReference, call func(string, string) (string, *probeUsage)) *styleReport {
	s := &styleReport{Version: styleVersion, Note: "拒判：三题行为证据不足"}
	var a [3]string
	for i, q := range stylePrompts {
		a[i], _ = call("style", q)
		if a[i] == "" {
			return s
		}
	}
	v, ok := styleVector(a)
	if !ok {
		return s
	}
	for _, ref := range refs {
		var ab, aa, bb float64
		for j, x := range ref.v {
			ab += x * v[j]
			aa += x * x
			bb += v[j] * v[j]
		}
		if aa*bb > 0 {
			s.Top = append(s.Top, matchScore{ref.label, min(1, ab/math.Sqrt(aa*bb))})
		}
	}
	slices.SortStableFunc(s.Top, func(a, b matchScore) int { return cmp.Compare(b.Match, a.Match) })
	s.Top = s.Top[:min(5, len(s.Top))]
	s.Note = "小样本风格近似，仅供复核，不参与身份、能力或渠道评分"
	return s
}
