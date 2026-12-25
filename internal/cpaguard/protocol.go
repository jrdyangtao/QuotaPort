// Package cpaguard implements the private, same-origin control protocol shared
// by QuotaPort and its single-instance CPA audit sidecar. No bearer is issued
// by an HTTP response. The Mac chooses a random capability and sends its hash.
package cpaguard

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

const (
	Version   = "qp-cpa-guard/1"
	Prefix    = "/qp-audit"
	Control   = Prefix + "/control"
	TTL       = 8 * time.Minute
	MaxOutput = 32768
)

type Scope struct {
	ID, Index, Model, Protocol, Digest string
	Limit                              int
	Expires                            int64
}
type Command struct {
	Site, Nonce, Action, CAS string
	At                       int64
	Scope                    Scope
	File, Index, Revision    string
	MAC                      string
}
type State struct {
	Version, Nonce, CAS, Phase string
	Scope                      Scope
	Used, InFlight             int
	Fault                      bool
	Traces                     []string
	Paused                     map[string]string
	MAC                        string
}

func Random() string             { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func Digest(token string) string { b := sha256.Sum256([]byte(token)); return hex.EncodeToString(b[:]) }
func mac(key, domain string, body any) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(Version + "\x00" + domain + "\x00"))
	json.NewEncoder(h).Encode(body)
	return hex.EncodeToString(h.Sum(nil))
}
func (c *Command) Sign(key string) { c.MAC = ""; c.MAC = mac(key, "request", *c) }
func (c Command) valid(key string) bool {
	a := c.MAC
	c.Sign(key)
	return hmac.Equal([]byte(a), []byte(c.MAC))
}
func (s *State) sign(key string) { s.MAC = ""; s.MAC = mac(key, "reply", *s) }
func (s State) Valid(key, nonce string) bool {
	a := s.MAC
	s.sign(key)
	return s.Version == Version && s.Nonce == nonce && s.CAS != "" && hmac.Equal([]byte(a), []byte(s.MAC))
}
