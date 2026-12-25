package main

// Chanshui v1: internal/api/{public,handlers,run,behavior_fallback}.go.
// Keep the report separate from the account rating. No arbitrary server text,
// HTML, headers, URLs, nested DTOs, or dynamic map keys cross this boundary.
import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

type auditCandidate struct {
	Model       string   `json:"model"`
	Probability *float64 `json:"probability,omitempty"`
	Similarity  *float64 `json:"similarity,omitempty"`
}
type auditFingerprint struct {
	Family     string           `json:"family"`
	Basis      string           `json:"basis"`
	Top        string           `json:"top_model"`
	Prob       *float64         `json:"top_prob,omitempty"`
	Similarity *float64         `json:"top_similarity,omitempty"`
	Low        *bool            `json:"low_confidence,omitempty"`
	Samples    *int             `json:"used_outputs,omitempty"`
	Minimum    *int             `json:"sample_min,omitempty"`
	Requests   *int             `json:"requests,omitempty"`
	Results    []auditCandidate `json:"results,omitempty"`
	Reference  struct {
		Samples *int `json:"training_samples,omitempty"`
	} `json:"reference"`
	Evidence []struct {
		Usable   *bool `json:"usable,omitempty"`
		Parsed   *int  `json:"parsed_count,omitempty"`
		Expected *int  `json:"expected_count,omitempty"`
	} `json:"evidence,omitempty"`
}
type auditScorePart struct {
	Key                       string
	Applicable, Known         *bool
	Points                    *int
	Max                       *int `json:"max_points"`
	Contribution, Coefficient *int
}
type auditScore struct {
	IQ            *int  `json:"iq_score,omitempty"`
	Vision        *int  `json:"vision_score,omitempty"`
	VisionRead    *int  `json:"vision_read,omitempty"`
	VisionReadMax *int  `json:"vision_read_max,omitempty"`
	LowAlert      *bool `json:"low_alert,omitempty"`
	Mode          string
	Score, Max    *int
	Parts         []auditScorePart
}
type auditDocument struct {
	Status, Scoring, Created                       string
	Expires, Received                              int64
	Fingerprint                                    auditFingerprint
	Total, Capability                              auditScore
	Selected, Skipped                              []string
	Input, Output, CacheRead, CacheWrite, Requests *int
}
type auditVerification struct {
	State                                           string
	TokenRows, Input, Output, CacheRead, CacheWrite int
	Found, Checked, Passed                          int
	Listed                                          bool
	RetryUntil                                      int64
	Plain                                           bool
}

var scoreVersion = regexp.MustCompile(`^(?:[0-9]{4}-[0-9]{2}-[0-9]{2}-)?v?[0-9]{1,4}(?:[.-][a-z0-9]{1,12}){0,5}$`)
var candidateName = regexp.MustCompile(`(?i)^(?:(?:openai|anthropic|google|deepseek|x-ai|moonshotai|meta-llama|qwen|z-ai)/)?(?:gpt|chatgpt|codex|o[134]|claude|gemini|deepseek|grok|glm|qwen|kimi|llama|mistral|gemma|doubao|minimax|mimo|ernie|gptoss|model)(?:[-_.:][a-z0-9]{1,16}){0,9}$`)

func auditModel(s string) string {
	if safeSlug(s) == "" || !candidateName.MatchString(s) || strings.ContainsAny(s, "\r\n") {
		return ""
	}
	for _, word := range []string{"token", "password", "secret", "oauth", "authorization", "private", "jwt", "cookie", "email"} {
		if strings.Contains(strings.ToLower(s), word) {
			return ""
		}
	}
	return s
}

var auditFields = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(`
status model created_at expires_at probes verdict ms protocol sections scoring_version usage timing
started_at finished_at last_run_ms runs tools web injection hidden fingerprint thinking claude_deep
force_cache deepseek_official kimi_kvv gpt_official tokenizer identity_signals stealth_session vision
pelican conversation cache knowledge token_inflation integrity anticheat total parts capability iq
iq_score iq_complete vision_score vision_read vision_read_max low_alert cache_force strictness forcecache
deep key applicable known points max_points weight coefficient contribution score max mode basis family
family_prob top_model top_prob top_similarity results probability similarity used_outputs requests
low_confidence sample_min sample_limit confidence_target confidence_reached evidence reference
training_samples calibration dynamic_trap dynamic_trap_exposed behavioral_top3 behavioral_total modelId
expected_count parsed_count usable http_status attempts input_tokens output_tokens cache_read_tokens
cache_write_tokens total_tokens checks pass passed failed ok skipped enabled supported detected confirmed
exposed observed count samples correct answered valid available matched match reliable reason error
abort_error note answer label name id type kind value expected actual duration_ms elapsed_ms start_ms
end_ms first_token_ms ttft_ms latency_ms success failed_count errors softland_detected rate ratio
threshold confidence suspicious anomalies flags tests details items result summary level grade penalty
penalties deduction metrics breakdown raw_score percent accuracy total_ms cases score_max hits misses
warnings dimensions channels signals prompt_tokens completion_tokens numbers_count trap_top_prob
trap_top_model trap_usable reference_samples paper_max complete per_question recognized recognized_score
recognized_max answer_score answer_max half earned question_max question has_svg has_animation html_bytes element_count kline_binding inj slope
r2 max_residual max_score coverage available_weight applicable_weight soft sanitized swallowed output_cap
sig_compact_count short_tokens effort_clamped legacy_total_score hard_passed hard_total cached_tokens
reasoning_tokens sequence_number index target_input target_output input_chars estimated_input
reported_input input_reported input_ratio input_inflation_pct delta_estimated_input delta_reported_input
delta_input_inflation_pct output_chars estimated_output reported_output output_reported thinking_tokens
hidden_reasoning output_ratio output_inflation_pct cache_read cache_write thinking_tokens_reported
has_reasoning_block reasoning_unattributed pool_hop first_byte_ms total_estimated_input
total_reported_input total_estimated_output total_reported_output max_input_inflation_pct
max_output_inflation_pct calibrated_rate fixed_overhead echo_visible_tokens echo_reported_output
echo_thinking_tokens echo_effective_output echo_output_inflation_pct payload_expected_input
payload_reported_delta payload_input_inflation_pct pool_hop_detected confirm_turn_used unsure injected
ack_count deny_count cutoff_mismatch self_introduces unknown_prob compared overhead baseline_drift
bank_classes first_party claim_probability confirmed_count trap anchor_pos anchor_found anchor_got_pos
anchor_after_count splice_gap non_claimed_prob corroborated_by_failed_trap sig_forged replay_confessed
sticky_established negative_token_jump sticky_sig_flip confirmed_static_replay read write input output
hit_rate read_reported write_reported dropped rounds drops
`) {
		m[k] = true
	}
	return m
}()

func auditSection(s string) bool {
	return slices.Contains(auditSections, s) || slices.Contains([]string{"thinking", "deepseek_official", "kimi_kvv", "pelican", "strictness", "deep", "forcecache", "claude_deep", "cache_force", "force_cache", "conversation", "integrity", "anticheat", "capability", "hidden", "stealth_session", "stream"}, s)
}
func auditString(k, s string) string {
	switch k {
	case "top_model", "model", "modelId", "trap_top_model":
		return auditModel(s)
	case "scoring_version":
		if scoreVersion.MatchString(s) {
			return s
		}
	case "created_at", "started_at", "finished_at":
		if t, e := time.Parse(time.RFC3339, s); e == nil {
			return t.UTC().Format(time.RFC3339)
		}
	case "sections", "id", "key":
		if auditSection(s) {
			return s
		}
	case "calibration":
		if s == "inherited_candidate_weights_not_recalibrated" {
			return s
		}
	case "mode", "basis", "status", "family", "protocol", "result", "level", "type", "kind", "grade":
		if slices.Contains(strings.Fields("numeric behavioral channel ability done running queued skipped failed error aborted cancelled canceled unknown complete blocked openai gpt chat claude anthropic google gemini deepseek grok glm kimi qwen pass fail warn low medium high ok partial unsupported"), s) {
			return s
		}
	}
	return ""
}

// Non-schema content (notably generated answers, images, diagnostics and
// signatures) is represented by null, not scanned for presumed secret formats.
func redactAudit(k string, x any) any {
	switch v := x.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, a := range v {
			if !auditFields[key] {
				out["_redacted"] = true
				continue
			}
			switch key {
			case "answer", "reason", "note", "error", "abort_error", "label", "name":
				out[key] = nil
			default:
				out[key] = redactAudit(key, a)
			}
		}
		return out
	case []any:
		for i, a := range v {
			v[i] = redactAudit(k, a)
		}
		return v
	case string:
		if s := auditString(k, v); s != "" {
			return s
		}
	case bool:
		return v
	case float64:
		if k != "id" && v >= -1e12 && v <= 1e12 {
			return v
		}
	}
	return nil
}
func unitScore(v *float64) *float64 {
	if v == nil || *v < 0 || *v > 1 {
		return nil
	}
	return v
}
func (s auditScore) valid() bool {
	return s.Score != nil && s.Max != nil && *s.Max == 100 && *s.Score >= 0 && *s.Score <= 100 && (s.Mode == "channel" || s.Mode == "ability")
}
func (p auditScorePart) valid() bool {
	return auditSection(p.Key) && p.Applicable != nil && *p.Applicable && p.Known != nil && *p.Known && p.Max != nil && *p.Max > 0 && p.Points != nil && *p.Points >= 0 && *p.Points <= *p.Max
}
func (a *auditSummary) promote() {
	d := a.Document
	if d == nil || !d.Total.valid() {
		return
	}
	v := d.Total
	a.Mode = v.Mode
	a.Score = *v.Score
	a.Max = *v.Max
	a.Parts = nil
	for _, p := range v.Parts {
		if p.valid() {
			a.Parts = append(a.Parts, auditPart{p.Key, true, true, *p.Points, *p.Max})
			f := d.Fingerprint
			if p.Key == "fingerprint" && *p.Points == 0 && f.Basis == "numeric" && f.Top != "" && f.Family != "" && f.Family != "unknown" && f.Samples != nil && *f.Samples >= 3 && f.Low != nil && !*f.Low && f.Prob != nil && *f.Prob >= .999 {
				a.Suspect = true
			}
		}
	}
}
func normalizeAudit(raw json.RawMessage, job, result auditResponse, o windowOptions, r *modelReport) (json.RawMessage, bool) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, false
	}
	v, _ := m["verdict"].(map[string]any)
	abort := v["abort_error"] != nil && v["abort_error"] != ""
	delete(m, "id")
	delete(m, "report_id")
	delete(m, "report_url")
	delete(m, "cert")
	clean := redactAudit("", m).(map[string]any)
	data, _ := json.Marshal(clean)
	verdict, _ := clean["verdict"].(map[string]any)
	d := &auditDocument{Status: auditString("status", result.Status), Created: auditString("created_at", result.Created), Received: time.Now().Unix(), Expires: result.Expires}
	if d.Expires == 0 {
		d.Expires = job.Expires
	}
	if d.Expires < 0 || d.Expires > 253402300799 {
		d.Expires = 0
	}
	d.Scoring, _ = verdict["scoring_version"].(string)
	read := func(k string, dst any) bool { b, _ := json.Marshal(verdict[k]); return json.Unmarshal(b, dst) == nil }
	if !read("fingerprint", &d.Fingerprint) {
		d.Fingerprint = auditFingerprint{}
	}
	if !read("capability", &d.Capability) {
		d.Capability = auditScore{}
	}
	totalOK := read("total", &d.Total)
	if !totalOK {
		d.Total = auditScore{}
	}
	f := &d.Fingerprint
	f.Prob = unitScore(f.Prob)
	f.Similarity = unitScore(f.Similarity)
	if f.Basis != "numeric" {
		f.Prob = nil
	}
	if f.Top == "" {
		f.Prob = nil
		f.Similarity = nil
	}
	if f.Samples != nil && *f.Samples < 0 {
		f.Samples = nil
	}
	for i := range f.Results {
		c := &f.Results[i]
		c.Similarity = unitScore(c.Similarity)
		c.Probability = unitScore(c.Probability)
		if f.Basis != "numeric" {
			c.Probability = nil
		}
		if c.Model == "" {
			c.Probability = nil
			c.Similarity = nil
		}
	}
	if len(f.Results) > 64 {
		f.Results = f.Results[:64]
	}
	if len(f.Evidence) > 32 {
		f.Evidence = f.Evidence[:32]
	}
	if len(d.Total.Parts) > 48 {
		d.Total.Parts = nil
		totalOK = false
	}
	if len(d.Capability.Parts) > 48 {
		d.Capability.Parts = nil
	}
	var selected []string
	read("sections", &selected)
	for _, k := range append(slices.Clone(job.Sections), selected...) {
		if auditSection(k) && !slices.Contains(d.Selected, k) {
			d.Selected = append(d.Selected, k)
		}
	}
	for _, skip := range job.Skipped {
		if auditSection(skip.Section) && !slices.Contains(d.Skipped, skip.Section) {
			d.Skipped = append(d.Skipped, skip.Section)
		}
	}
	a := &auditSummary{API: o.API, Concurrency: o.Concurrency, Pelican: o.Pelican, Document: d, Profile: o.Preset, Public: o.Engine == "public", Total: len(result.Probes), Verification: auditVerification{State: "unverified"}}
	if o.Preset == "custom" {
		for _, k := range o.Sections {
			if auditSection(k) && !slices.Contains(a.Sections, k) {
				a.Sections = append(a.Sections, k)
			}
		}
	}
	r.Audit = a
	for _, pr := range result.Probes {
		if pr.Status == "done" {
			a.Completed++
		}
	}
	u, _ := verdict["usage"].(map[string]any)
	num := func(k string) *int {
		n, ok := u[k].(float64)
		if !ok || n < 0 || n > 1e10 || float64(int(n)) != n {
			return nil
		}
		z := int(n)
		return &z
	}
	d.Requests = num("requests")
	d.Output = num("output_tokens")
	d.CacheRead = num("cache_read_tokens")
	d.CacheWrite = num("cache_write_tokens")
	if d.Requests != nil && *d.Requests <= 10000 {
		a.Reported = *d.Requests
		r.Requests = a.Reported
	}
	if d.Output != nil {
		r.Output = *d.Output
	}
	if d.CacheRead != nil {
		r.Cached = *d.CacheRead
	}
	if d.CacheWrite != nil {
		r.CacheWritten = *d.CacheWrite
	}
	_, hasRead := u["cache_read_tokens"]
	_, hasWrite := u["cache_write_tokens"]
	if in := num("input_tokens"); in != nil && (!hasRead || d.CacheRead != nil) && (!hasWrite || d.CacheWrite != nil) {
		r.Input = *in + r.Cached + r.CacheWritten
		totalInput := r.Input
		d.Input = &totalInput
	}
	good := result.Status == "done" && !abort && a.Completed > 0 && a.Completed == a.Total && totalOK && d.Total.valid()
	counted := false
	seen := map[string]bool{}
	for _, part := range d.Total.Parts {
		if part.Key == "" || seen[part.Key] || part.Applicable == nil || part.Known == nil {
			good = false
		}
		seen[part.Key] = true
		if part.valid() {
			counted = true
		} else if part.Applicable != nil && *part.Applicable && part.Known != nil && *part.Known {
			good = false
		}
	}
	return data, good && counted
}
