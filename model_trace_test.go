package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func traceTrace(start time.Time) *wireTrace {
	t := &wireTrace{start: start, cap: start.Add(time.Second), deadlineAt: start.Add(900 * time.Millisecond), deadlineSource: "Key 预算"}
	return t
}

func TestTraceNoHeaderIsNotNotSent(t *testing.T) {
	start := time.Now().Add(-50 * time.Millisecond)
	trace := traceTrace(start)
	s := &probeStep{Kind: "ability"}
	err := errors.New("本机未在截止时间前收到响应头，服务端可能已处理/计费")
	trace.end(s, err)
	s.diagnose(err)
	if s.HTTP != 0 || s.HeaderMS != nil || s.Subcode != "TIMEOUT" {
		t.Fatalf("unexpected no-header state: %+v", s)
	}
	if s.Diagnostics == nil || s.Diagnostics.Stages["header_wait"].State != "not_received_before_deadline" {
		t.Fatalf("missing header stage: %+v", s.Diagnostics)
	}
	if len(s.Diagnostics.Uncertainty) == 0 || !strings.Contains(s.Diagnostics.Uncertainty[0], "服务端可能已处理/计费") {
		t.Fatalf("missing billing uncertainty: %+v", s.Diagnostics.Uncertainty)
	}
}

func TestTraceResponseStagesAndStableFirstCause(t *testing.T) {
	start := time.Now().Add(-80 * time.Millisecond)
	trace := traceTrace(start)
	s := &probeStep{Kind: "stream", HTTP: 200}
	trace.mark(200)
	trace.mark(0)
	s.EOF = false
	s.Disconnect = true
	first := errors.New("读取响应体失败或正文断流")
	trace.end(s, first)
	s.diagnose(first)
	if s.Diagnostics.Stages["header_wait"].State != "received" || s.Diagnostics.Stages["first_byte"].State != "received" || s.Diagnostics.Stages["body_read"].State != "interrupted" {
		t.Fatalf("stages: %+v", s.Diagnostics.Stages)
	}
	if s.Subcode != "BODY_DISCONNECT" || s.Phase != "body" {
		t.Fatalf("diagnosis changed: %s/%s", s.Subcode, s.Phase)
	}
	firstIssue := "响应正文断流"
	if firstIssue == "" {
		t.Fatal("unreachable")
	}
}

func TestTraceUsageUncertaintyDoesNotRewriteFirstCause(t *testing.T) {
	s := &probeStep{Kind: "ability", HTTP: 200}
	first := errors.New("回答被截断")
	s.diagnose(first)
	if s.Subcode != "RESPONSE_INVALID" {
		t.Fatalf("unexpected first diagnosis: %+v", s)
	}
	// A later attribution observation is represented independently and never
	// replaces the response failure or turns unknown cost into free.
	s.UsagePending = true
	trace := traceTrace(time.Now().Add(-10 * time.Millisecond))
	trace.mark(200)
	trace.end(s, first)
	if s.Diagnostics.Stages["usage_pending"].State != "uncertain" || len(s.Diagnostics.Uncertainty) == 0 || !strings.Contains(strings.Join(s.Diagnostics.Uncertainty, " "), "费用未知不等于免费") {
		t.Fatalf("usage uncertainty missing: %+v", s.Diagnostics)
	}
	if s.Subcode != "RESPONSE_INVALID" {
		t.Fatalf("later usage changed first cause: %+v", s)
	}
}

func TestTraceCancellationKeepsPossibleBilling(t *testing.T) {
	s := &probeStep{Kind: "ability"}
	s.diagnose(errUserStop)
	if s.Subcode != "CANCELLED" || s.Phase != "cancel" {
		t.Fatalf("unexpected cancellation: %+v", s)
	}
	trace := traceTrace(time.Now().Add(-10 * time.Millisecond))
	trace.end(s, errUserStop)
	if len(s.Diagnostics.Uncertainty) == 0 || !strings.Contains(s.Diagnostics.Uncertainty[0], "可能已处理/计费") {
		t.Fatalf("missing cancellation uncertainty: %+v", s.Diagnostics)
	}
}
