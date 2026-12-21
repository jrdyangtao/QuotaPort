// Package release shares the trusted identity between the client and publisher.
package release

import (
	"bytes"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	Project  = "https://github.com/jrdyangtao/QuotaPort"
	Stable   = Project + "/releases/latest/download/appcast.xml"
	Preview  = Project + "/releases/download/preview/appcast.xml"
	Bundle   = "com.gitlab.yangtao2.quotalens"
	Image    = "QuotaPort-arm64.dmg"
	Marker   = "<!-- sparkle-signatures:\n"
	MaxImage = 128 << 20
)

//go:embed public-key.txt
var encoded string

//go:embed version.json
var metadata []byte

type Version struct {
	Version string `json:"version"`
	Build   int    `json:"build"`
}

var Current Version
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?$`)

func init() {
	if json.Unmarshal(metadata, &Current) != nil || !Current.Valid() {
		panic("invalid release metadata")
	}
}
func (v Version) Valid() bool { return v.Build > 0 && versionPattern.MatchString(v.Version) }
func (v Version) Beta() bool  { return strings.Contains(v.Version, "-beta.") }
func (v Version) URL() string { return Project + "/releases/download/v" + v.Version + "/" + Image }
func (v Version) Feed() string {
	if v.Beta() {
		return Preview
	}
	return Stable
}
func PublicKey() ed25519.PublicKey {
	data, e := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if e != nil || len(data) != ed25519.PublicKeySize {
		panic("invalid signing public key")
	}
	return data
}

type Item struct {
	Version
	Notes     string
	Length    int64
	Signature string
}

func verify(key ed25519.PublicKey, body []byte, signature string) bool {
	sig, e := base64.StdEncoding.Strict().DecodeString(signature)
	return e == nil && ed25519.Verify(key, body, sig)
}
func (i Item) Verify(body []byte) bool {
	return int64(len(body)) == i.Length && verify(PublicKey(), body, i.Signature)
}

var invalid = errors.New("invalid QuotaPort update")

// Verify the Sparkle 2.11 detached signature before parsing any metadata.
func Parse(data []byte, beta bool) (Item, error) { return parse(data, beta, PublicKey()) }
func parse(data []byte, beta bool, key ed25519.PublicKey) (Item, error) {
	body, tail, ok := bytes.Cut(data, []byte(Marker))
	var signature string
	var size int
	if !ok {
		return Item{}, invalid
	}
	if n, e := fmt.Sscanf(string(tail), "edSignature: %s\nlength: %d\n-->", &signature, &size); n != 2 || e != nil || size != len(body) || !verify(key, body, signature) {
		return Item{}, invalid
	}
	var doc struct {
		Bundle string `xml:"channel>bundleIdentifier"`
		Items  []struct {
			Version   string `xml:"shortVersionString"`
			Build     int    `xml:"version"`
			Notes     string `xml:"description"`
			Channel   string `xml:"channel"`
			Enclosure struct {
				URL       string `xml:"url,attr"`
				Length    int64  `xml:"length,attr"`
				Signature string `xml:"edSignature,attr"`
			} `xml:"enclosure"`
		} `xml:"channel>item"`
	}
	if xml.Unmarshal(body, &doc) != nil || doc.Bundle != Bundle || len(doc.Items) != 1 {
		return Item{}, invalid
	}
	x := doc.Items[0]
	v := Version{x.Version, x.Build}
	sig, err := base64.StdEncoding.DecodeString(x.Enclosure.Signature)
	channel := ""
	if beta {
		channel = "beta"
	}
	if !v.Valid() || v.Beta() != beta || x.Channel != channel || x.Enclosure.URL != v.URL() || x.Enclosure.Length < 1 || x.Enclosure.Length > MaxImage || err != nil || len(sig) != ed25519.SignatureSize {
		return Item{}, invalid
	}
	return Item{v, x.Notes, x.Enclosure.Length, x.Enclosure.Signature}, nil
}
