package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptrace"
	"net/url"
	"os"
	"syscall"
	"time"
)

// All offsets share the step's monotonic origin. nil means unobserved; 0 is
// measurable. Neither network error strings nor peer-supplied labels persist.
type hopEvidence struct {
	BeginMS                                                          int64
	WroteMS, NetworkMS, HeadersMS, BodyMS, LastMS, TerminalMS, EOFMS *int64 `json:",omitempty"`
	FaultMS, RemainingMS, TotalLeftMS, HeaderLeftMS                  *int64 `json:",omitempty"`
	Protocol, ErrorLayer, ErrorOp, TerminalSource                    string `json:",omitempty"`
	Reused                                                           *bool  `json:",omitempty"`
}

func (t *wireTrace) hop(i int, fn func(*legEvidence, *hopEvidence, *int64)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	v := &t.timing.Legs[i]
	ms := time.Since(t.start).Milliseconds()
	fn(v, v.Hop, &ms)
}
func (t *wireTrace) connected(i int, info httptrace.GotConnInfo) {
	t.hop(i, func(_ *legEvidence, h *hopEvidence, _ *int64) { reused := info.Reused; h.Reused = &reused })
}

type readBoundary struct {
	end int
	at  int64
}

func (t *wireTrace) bytes(i int, n int, e error) {
	t.hop(i, func(v *legEvidence, h *hopEvidence, ms *int64) {
		if n > 0 {
			h.LastMS = ms
			if i > 0 && v.Layer == "站点上游" && h.TerminalMS == nil {
				v.bytesSeen += n
				if len(v.reads) < 512 {
					v.reads = append(v.reads, readBoundary{v.bytesSeen, *ms})
				} else {
					v.overflow = true
				}
			}
			if h.BodyMS == nil {
				h.BodyMS = ms
			}
		}
		if e == io.EOF {
			h.EOFMS = ms
		}
	})
}

// The relay never changes body bytes. Correlate the exact end offset of the
// local parsed frame with the bounded upstream read log, not an assumed last
// chunk. For verified JSON the EOF is the only known completion boundary.
func (t *wireTrace) parsedTerminal(source string, offset int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished || len(t.timing.Legs) == 0 {
		return
	}
	h := t.timing.Legs[0].Hop
	if h.TerminalMS != nil {
		return
	}
	ms := time.Since(t.start).Milliseconds()
	h.TerminalMS = &ms
	h.TerminalSource = source
	for i := 1; i < len(t.timing.Legs); i++ {
		v := &t.timing.Legs[i]
		if v.Layer != "站点上游" {
			continue
		}
		if offset == 0 && v.Hop.EOFMS != nil {
			v.Hop.TerminalMS = v.Hop.EOFMS
			v.Hop.TerminalSource = "完整正文 EOF 核验"
			return
		}
		if offset <= 0 {
			return
		}
		for _, r := range v.reads {
			if r.end >= offset {
				at := r.at
				v.Hop.TerminalMS = &at
				v.Hop.TerminalSource = "终帧所在读块"
				return
			}
		}
		// scanEvents adds blank lines only after a real EOF.
		if !v.overflow && v.Hop.EOFMS != nil && offset > v.bytesSeen && offset <= v.bytesSeen+2 {
			v.Hop.TerminalMS = v.Hop.EOFMS
			v.Hop.TerminalSource = "末帧 EOF 核验"
		}
	}
}
func errorDetails(e error) (layer, op string) {
	var u *url.Error
	if errors.As(e, &u) {
		e = u.Err
	}
	var n *net.OpError
	var sys *os.SyscallError
	if errors.As(e, &n) {
		switch n.Op {
		case "read", "write", "dial":
			op = n.Op
		}
		layer = "net"
		if n.Net == "tcp" || n.Net == "tcp4" || n.Net == "tcp6" {
			layer = "TCP"
		}
	}
	if errors.As(e, &sys) {
		layer = "OS"
		if n != nil && n.Net == "tcp" {
			layer = "OS/TCP"
		}
	}
	if errors.Is(e, syscall.ETIMEDOUT) {
		return "OS/TCP · ETIMEDOUT", op
	}
	if layer == "" {
		layer = "unknown"
	}
	return
}
func (t *wireTrace) transportFault(i int, raw error, child, parent context.Context, timeout error) {
	t.hop(i, func(v *legEvidence, h *hopEvidence, ms *int64) {
		if h.FaultMS != nil {
			return
		}
		h.ErrorLayer, h.ErrorOp = errorDetails(raw)
		rawClass := networkClass(raw)
		class := rawClass
		var u *url.Error
		leaf := raw
		if errors.As(raw, &u) {
			leaf = u.Err
		}
		switch {
		case errors.Is(raw, syscall.ETIMEDOUT):
			class = "os_timeout"
		// Go's unexported header timeout compares equal to DeadlineExceeded. Pin
		// the exact local sentinel text, never match a provider substring or time.
		case v.Phase == "等待响应头" && rawClass == "network_timeout" && leaf.Error() == "net/http: timeout awaiting response headers":
			class = "go_header_timeout"
			h.ErrorLayer = "Go HTTP"
		case context.Cause(child) == timeout:
			class = "request_deadline"
			h.ErrorLayer = "context"
		case parent.Err() != nil:
			class = deadlineClass(parent)
			h.ErrorLayer = "context"
			if class == "cancelled" && t.cause != nil {
				class = "linked_abort"
			}
		}
		if class != rawClass {
			v.RawClass = rawClass
		}
		v.setFault(t.start.Add(time.Duration(*ms)*time.Millisecond), ms, class)
	})
}
func (v *legEvidence) setFault(now time.Time, ms *int64, class string) {
	if v.Category != "" {
		return
	}
	v.Category = class
	h := v.Hop
	h.FaultMS = ms
	h.RemainingMS = remainingMS(v.end, now)
	h.TotalLeftMS = remainingMS(v.totalEnd, now)
	if !v.Headers {
		h.HeaderLeftMS = remainingMS(v.headerEnd, now)
	}
}
