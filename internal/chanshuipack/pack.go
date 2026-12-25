// Package chanshuipack contains only pins and the one-shot IPC contract. No datasets.
package chanshuipack

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

const Commit = "38d76e9e3034daadc5bfce7d0fad6c7bb63d7492"
const Version = "0.1.92"

var Files = [...]string{"fingerprint/bank.generated.json", "fingerprint/local.references.json", "tokenizer/tokenizer_bank.json", "iq/fonts/bold.ttf", "iq/fonts/reg.ttf"}
var Digests = [...]string{
	"eefe243abbb5da1d2239d900f5f94d375f6bcd075daa2965fdbd654401c831e4",
	"2c849af7ef78d7de0064832402cfb5e7058720686d5897deceb099f2be6d2452",
	"6dbf15a693deabfc36c4dfab9da64e9cdeee518f54eecf9cc69567ff5af26723",
	"53b7ecd74186fad722b9108971d7498c5eb8371a96fb2b003c6d9b6b8fd6b66e",
	"ddbcaec1f17cea713feb6b9608542437982982106eda30579d3c699b6a2c41f4",
}

type Pack struct {
	Revision string
	Data     [5][]byte
}

func (p *Pack) Valid() bool {
	if p.Revision != Commit {
		return false
	}
	for i, d := range p.Data {
		if fmt.Sprintf("%x", sha256.Sum256(d)) != Digests[i] {
			return false
		}
	}
	return true
}

type Input struct {
	Pack                                      Pack
	Base, Capability, Model, Protocol, Preset string
	Limit, Parallel                           int
	Enhanced, Pelican                         bool
}
type Output struct {
	Revision string
	Report   json.RawMessage
	Artwork  string
	Blocked  bool
	Sent     int
}
