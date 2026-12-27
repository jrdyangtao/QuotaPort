package main

import (
	"context"
	"strings"
)

// Never store wire bodies, IDs, prompts, credentials, or provider error text.
// Diagnostic fields below contain only whitelisted event names, numeric indexes,
// and local failure codes so a report can explain a malformed stream without
// retaining provider content.
type responseStage struct {
	State       string `json:",omitempty"`
	ElapsedMS   *int64 `json:",omitempty"`
	EffectiveMS *int64 `json:",omitempty"`
	Source      string `json:",omitempty"`
}

type responseDiagnostics struct {
	Stages         map[string]responseStage `json:",omitempty"`
	DeadlineSource string                   `json:",omitempty"`
	ActualMS       int64                    `json:",omitempty"`
	Uncertainty    []string                 `json:",omitempty"`
}

type probeStep struct {
	InputShape, CapField                                     string               `json:",omitempty"`
	Diagnostics                                              *responseDiagnostics `json:",omitempty"`
	Timing                                                   *limitEvidence       `json:",omitempty"`
	Quarantine                                               []isolatedFrame      `json:",omitempty"`
	localFailure                                             bool
	Requested                                                string `json:",omitempty"`
	HeaderMS, BodyMS                                         *int64 `json:",omitempty"`
	Kind, State, Meter, Format, Sample, Problem, Attribution string
	Subcode, Phase, Terminal, StreamError                    string         `json:",omitempty"`
	Events                                                   map[string]int `json:",omitempty"`
	Indexes                                                  []string       `json:",omitempty"`
	EOF, Disconnect                                          bool           `json:",omitempty"`
	UsagePending, UsageUnmatched                             bool           `json:",omitempty"`
	HTTP, Limit, Input, Output                               int
	Reasoning                                                *int `json:",omitempty"`
	Millis                                                   int64
}

func outputLimit(kind string, native bool) int {
	switch kind {
	case quickEngine:
		return quickCap
	case "art":
		return artOutputLimit
	case "bank", "style":
		return bankOutputLimit
	}
	if native {
		return fullOutputLimit
	}
	return 384
}
func (r *modelReport) step() *probeStep {
	if len(r.Steps) == 0 {
		return nil
	}
	return &r.Steps[len(r.Steps)-1]
}
func (r *modelReport) rememberIssue(s string) {
	if r.FirstIssue == "" {
		r.FirstIssue = s
	}
}
func (r *modelReport) sample(detail string, ok bool) {
	if s := r.step(); s != nil {
		s.Sample = detail
		if !ok && s.Subcode == "" {
			s.Subcode = "SAMPLE_INVALID"
			s.Phase = "sample"
		}
		if !ok {
			r.rememberIssue(detail)
		}
	}
}

func (s *probeStep) diagnose(err error) {
	if err == nil {
		if s.Phase == "" {
			s.Phase = "validated"
		}
		return
	}
	if s.Kind == "stream" && err == errTideAnswer {
		s.Phase = "answer"
		s.Subcode = "TIDE_ANSWER"
		return
	}
	switch {
	case err == errBudget || err == errSessionTime || err == errKeyTime:
		s.Subcode = "BUDGET"
		s.Phase = "deadline"
	case err == errAccountTime || err == errBatchTime:
		s.Subcode = "TIMEOUT"
		s.Phase = "deadline"
	case err == errAdmission:
		s.Subcode = "TIMEOUT"
		s.Phase = "admission"
	case strings.Contains(err.Error(), "取消") || err == context.Canceled:
		s.Subcode = "CANCELLED"
		s.Phase = "cancel"
		if s.HTTP > 0 || s.HeaderMS != nil {
			s.Disconnect = true
		}
	case s.HTTP == 408 || s.HTTP == 504:
		s.Subcode = "HTTP_TIMEOUT"
		s.Phase = "headers"
	case strings.Contains(err.Error(), "未在截止时间前收到响应头"):
		s.Subcode = "TIMEOUT"
		s.Phase = "headers"
	case s.EOF && strings.Contains(err.Error(), "用量核对超时"):
		s.Subcode = "TIMEOUT"
		s.Phase = "usage"
		s.UsagePending = true
	case strings.Contains(err.Error(), "用量尚未入库") || strings.Contains(err.Error(), "用量核对超时"):
		// A later usage lookup is an attribution result, never the original
		// response cause. Keep this flag separate so the first failure stays
		// stable and cost remains explicitly unknown.
		s.UsagePending = true
		s.Subcode = "USAGE_PENDING"
		s.Phase = "usage"
	case strings.Contains(err.Error(), "归属未知") || strings.Contains(err.Error(), "归属记录") || strings.Contains(err.Error(), "实际账号") || strings.Contains(err.Error(), "用量分组") || strings.Contains(err.Error(), "用量模型"):
		s.UsageUnmatched = true
		s.Subcode = "USAGE_UNMATCHED"
		s.Phase = "usage"
	case strings.Contains(err.Error(), "超时") && s.HTTP != 0 && s.HTTP != 200:
		s.Subcode = "HTTP_STATUS"
		s.Phase = "headers"
	case strings.Contains(err.Error(), "超时"):
		s.Subcode = "TIMEOUT"
		s.Phase = "headers"
		if s.HTTP > 0 {
			s.Phase = "body"
			s.Disconnect = true
			s.EOF = false
		}
	case strings.Contains(err.Error(), "断流"):
		s.Subcode = "BODY_DISCONNECT"
		s.Phase = "body"
		s.Disconnect = true
		s.EOF = false
	case s.Subcode != "":
		return
	case s.HTTP == 0:
		s.Subcode = "REQUEST_FAILED"
		s.Phase = "request"
	case s.HTTP != 200:
		s.Subcode = "HTTP_STATUS"
		s.Phase = "headers"
	case s.Meter == "字段异常":
		s.Subcode = "USAGE_INVALID"
		s.Phase = "usage"
	case s.Kind == "tool":
		s.Subcode = "TOOL_INVALID"
		s.Phase = "answer"
	default:
		s.Subcode = "RESPONSE_INVALID"
		s.Phase = "validate"
	}
}
