package cpaguard

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jrdyangtao/QuotaPort/internal/strictjson"
)

// One process per isolated upstream; all mutable control operations serialize
// here. Every write consumes the current random epoch, even on ambiguity.
// A restart forgets all grants and rotates the epoch. A late issue can never
// revive a grant after revoke, even if the first response was lost.
type Server struct {
	mu                               sync.Mutex
	site, upstream, admin, inference string
	client                           *http.Client
	state                            State
	lease                            context.Context
	cancel                           context.CancelFunc
}

var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var indexPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var modelPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,95}$`)
var tracePattern = regexp.MustCompile(`^[0-9]{14}-[a-zA-Z0-9_-]+-[a-zA-Z0-9._:-]{1,128}$`)

func New(site, upstream, admin, inference string) (*Server, error) {
	u, e := url.Parse(site)
	addr, err := netip.ParseAddrPort(upstream)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(site, "?#%") || strings.HasSuffix(site, "/") || err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 || len(admin) < 16 || len(inference) < 12 || admin == inference || strings.Contains(site, admin) || strings.Contains(site, inference) || strings.ContainsAny(admin+inference, " \r\n\t") {
		return nil, errors.New("invalid guard configuration")
	}
	s := &Server{site: site, upstream: "http://" + addr.String(), admin: admin, inference: inference, client: &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32768}, Timeout: 110 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	s.state = State{Version: Version, Phase: "idle", CAS: Random()}
	return s, nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" || r.URL.RawQuery != "" || r.RequestURI != r.URL.Path || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Origin") != "" {
		w.WriteHeader(403)
		return
	}
	if r.URL.Path == Control {
		s.control(w, r)
		return
	}
	s.infer(w, r)
}
func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	var c Command
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	now := time.Now().Unix()
	if err != nil || !strictjson.Unique(b) || json.Unmarshal(b, &c) != nil || !c.valid(s.admin) || c.Site != s.site || c.At < now-30 || c.At > now+30 || !idPattern.MatchString(c.Nonce) {
		w.WriteHeader(403)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Action != "status" {
		if c.CAS != s.state.CAS || !idPattern.MatchString(c.Scope.ID) {
			w.WriteHeader(409)
			return
		}
		s.state.CAS = Random()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if !s.apply(ctx, c) {
			w.WriteHeader(409)
			return
		}
	}
	st := s.state
	st.Nonce = c.Nonce
	st.sign(s.admin)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(st)
}
func (s *Server) apply(ctx context.Context, c Command) bool {
	st := &s.state
	v := c.Scope
	if st.Phase != "idle" && v != st.Scope {
		return false
	}
	switch c.Action {
	case "reserve":
		left := time.Until(time.Unix(v.Expires, 0))
		if st.Phase != "idle" || left <= 0 || left > TTL || !idPattern.MatchString(v.Digest) || !modelPattern.MatchString(v.Model) || strings.Contains(v.Model, s.admin) || strings.Contains(v.Model, s.inference) || !indexPattern.MatchString(v.Index) || v.Limit < 1 || v.Limit > 100 || v.Protocol != "responses" && v.Protocol != "chat" {
			return false
		}
		st.Scope = v
		st.Phase = "reserved"
		s.lease, s.cancel = context.WithTimeout(context.Background(), left)
	case "activate":
		if st.Phase != "reserved" || !s.live() || !s.quiet(ctx) || !s.exclusive(ctx, v.Index) || !s.live() {
			return false
		}
		st.Phase = "active"
	case "pause", "restore":
		pause := c.Action == "pause"
		if pause && (st.Phase != "reserved" || !s.live()) || !pause && (st.Phase != "revoked" || st.InFlight != 0) || c.Index == v.Index || !s.toggle(ctx, c, pause) {
			return false
		}
	case "revoke":
		// May be the first command after a crash or an ambiguous reserve. Fence
		// any delayed reserve and allow only the journal owner to finish cleanup.
		if s.cancel != nil {
			s.cancel()
		}
		st.Phase = "revoked"
		st.Scope = v
	case "close":
		if st.Phase != "revoked" || st.InFlight != 0 {
			return false
		}
		*st = State{Version: Version, Phase: "idle", CAS: st.CAS}
	default:
		return false
	}
	return true
}
func (s *Server) live() bool {
	return s.lease != nil && s.lease.Err() == nil && time.Now().Unix() < s.state.Scope.Expires
}

const credentials = "/v8/management/credentials"

func (s *Server) management(ctx context.Context, method, path string, body any, out any) bool {
	var b bytes.Buffer
	if body != nil {
		json.NewEncoder(&b).Encode(body)
	}
	req, e := http.NewRequestWithContext(ctx, method, s.upstream+path, &b)
	if e != nil {
		return false
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+s.admin)
	req.Header.Set("Content-Type", "application/json")
	res, e := s.client.Do(req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	return e == nil && len(data) <= 8<<20 && strictjson.Unique(data) && json.Unmarshal(data, out) == nil
}

type member struct {
	Name, Provider, Status, Modtime string
	Disabled                        *bool
	Index                           string `json:"auth_index"`
	Revision                        string `json:"updated_at"`
}

func (s *Server) members(ctx context.Context) []member {
	var a struct {
		Files []member
		Total *int
		More  bool `json:"has_more"`
	}
	if !s.management(ctx, "GET", credentials, nil, &a) || a.More || a.Total != nil && *a.Total != len(a.Files) {
		return nil
	}
	names, indices := map[string]bool{}, map[string]bool{}
	for i, m := range a.Files {
		n := strings.ToLower(m.Name)
		if n == "" || m.Index == "" || names[n] || indices[m.Index] || m.Disabled == nil {
			return nil
		}
		names[n] = true
		indices[m.Index] = true
		if m.Revision == "" {
			a.Files[i].Revision = m.Modtime
		}
	}
	return a.Files
}
func (s *Server) quiet(ctx context.Context) bool {
	var snapshot struct {
		N  *int           `json:"in_flight"`
		By map[string]int `json:"by_provider"`
	}
	if !s.management(ctx, "GET", "/v8/management/observability/requests/in-flight", nil, &snapshot) || snapshot.N == nil || *snapshot.N != 0 || snapshot.By == nil {
		return false
	}
	for _, n := range snapshot.By {
		if n != 0 {
			return false
		}
	}
	return true
}
func (s *Server) exclusive(ctx context.Context, index string) bool {
	found := false
	for _, m := range s.members(ctx) {
		if !*m.Disabled {
			if m.Index != index || m.Status != "active" || m.Provider != "codex" {
				return false
			}
			found = true
		}
	}
	return found
}
func (s *Server) toggle(ctx context.Context, c Command, off bool) bool {
	if rev := s.state.Paused[c.Index]; c.Revision == "" || !off && rev != "" && rev != c.Revision || !s.quiet(ctx) {
		return false
	}
	for _, m := range s.members(ctx) {
		if m.Index == c.Index && m.Name == c.File && m.Revision == c.Revision && *m.Disabled != off && m.Provider == "codex" {
			var a struct {
				Status   string
				Disabled *bool
			}
			if !s.management(ctx, "PATCH", credentials+"/status", map[string]any{"auth_index": m.Index, "name": m.Name, "disabled": off}, &a) || a.Status != "ok" || a.Disabled == nil || *a.Disabled != off {
				return false
			}
			for _, cur := range s.members(ctx) {
				if cur.Name == m.Name && cur.Index == m.Index && *cur.Disabled == off && cur.Revision != "" && cur.Revision != m.Revision {
					if off {
						if s.state.Paused == nil {
							s.state.Paused = map[string]string{}
						}
						s.state.Paused[m.Index] = cur.Revision
					} else {
						delete(s.state.Paused, m.Index)
					}
					return true
				}
			}
			return false
		}
	}
	return false
}
func (s *Server) infer(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer sk-qp-") {
		w.WriteHeader(403)
		return
	}
	digest := Digest(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if e != nil {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	v := s.state.Scope
	path := "/v1/responses"
	if v.Protocol == "chat" {
		path = "/v1/chat/completions"
	}
	if s.state.Phase != "active" || !s.live() || s.state.Fault || s.state.Used >= v.Limit || r.URL.Path != Prefix+path || subtle.ConstantTimeCompare([]byte(v.Digest), []byte(digest)) != 1 {
		s.mu.Unlock()
		w.WriteHeader(403)
		return
	}
	body := inferenceBody(b, v)
	if body == nil {
		s.mu.Unlock()
		w.WriteHeader(400)
		return
	}
	s.state.Used++
	s.state.InFlight++
	ctx, cancel := context.WithTimeout(s.lease, 105*time.Second)
	s.mu.Unlock()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	defer cancel()
	trace := ""
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.state.InFlight--
		if trace == "" {
			s.state.Fault = true
		} else {
			s.state.Traces = append(s.state.Traces, trace)
		}
	}()
	if !s.exclusive(ctx, v.Index) || time.Now().Unix() >= v.Expires {
		w.WriteHeader(409)
		return
	}
	req, e := http.NewRequestWithContext(ctx, "POST", s.upstream+path, bytes.NewReader(body))
	if e != nil {
		w.WriteHeader(502)
		return
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+s.inference)
	req.Header.Set("Content-Type", "application/json")
	res, e := s.client.Do(req)
	if e != nil {
		w.WriteHeader(502)
		return
	}
	defer res.Body.Close()
	ids := res.Header.Values("X-CPA-TRACE-ID")
	if res.StatusCode != 200 || len(ids) != 1 || !tracePattern.MatchString(ids[0]) || !strings.HasPrefix(ids[0][14:], "-"+v.Index+"-") {
		w.WriteHeader(502)
		return
	}
	// Buffer a bounded response. Never forward provider errors, headers, a
	// partial stream or a reflected credential. Chanshui can consume buffered SSE.
	data, e := io.ReadAll(io.LimitReader(res.Body, (12<<20)+1))
	if e != nil || len(data) == 0 || len(data) > 12<<20 || ctx.Err() != nil || bytes.Contains(data, []byte(s.admin)) || bytes.Contains(data, []byte(s.inference)) {
		w.WriteHeader(502)
		return
	}
	mime := "application/json"
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		mime = "text/event-stream"
	}
	w.Header().Set("Content-Type", mime)
	if _, e = w.Write(data); e == nil {
		trace = ids[0]
	}
}
