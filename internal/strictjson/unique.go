package strictjson

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// Reject ambiguous management envelopes (including duplicate JSON keys). Do
// not retain server diagnostics, request identifiers or raw usage documents.
func Unique(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 48 {
			return false
		}
		tok, e := d.Token()
		if e != nil {
			return false
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return true
		}
		seen := map[string]bool{}
		for d.More() {
			if delim == '{' {
				k, e := d.Token()
				if e != nil {
					return false
				}
				key, ok := k.(string)
				if !ok {
					return false
				}
				key = strings.ToLower(key)
				if seen[key] {
					return false
				}
				seen[key] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, e = d.Token()
		return e == nil
	}
	if !value(0) {
		return false
	}
	_, e := d.Token()
	return e == io.EOF
}
