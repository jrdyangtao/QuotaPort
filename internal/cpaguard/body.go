package cpaguard

import (
	"encoding/json"
	"strings"

	"github.com/jrdyangtao/QuotaPort/internal/strictjson"
)

// Parse and re-encode exactly the supported subset, never proxy arbitrary
// wire bytes. No remote files/images, hosted tools, background jobs or state.
func inferenceBody(b []byte, v Scope) []byte {
	var m map[string]any
	if !strictjson.Unique(b) || json.Unmarshal(b, &m) != nil || m["model"] != v.Model {
		return nil
	}
	input, budget := "input", "max_output_tokens"
	if v.Protocol == "chat" {
		input, budget = "messages", "max_tokens"
	}
	n, ok := m[budget].(float64)
	if !ok || n < 1 || n > MaxOutput || n != float64(int(n)) || m[input] == nil {
		return nil
	}
	for k, x := range m {
		switch k {
		case "model", budget, "stream", "temperature", "stream_options", "reasoning_effort", "reasoning", "prompt_cache_key":
		case "tool_choice":
			switch choice := x.(type) {
			case string:
				if choice != "none" && choice != "auto" && choice != "required" {
					return nil
				}
			case map[string]any:
				if choice["type"] != "function" {
					return nil
				}
			default:
				return nil
			}
		case input:
			if !safeInput(x) {
				return nil
			}
		case "tools":
			defs, ok := x.([]any)
			if !ok {
				return nil
			}
			for _, d := range defs {
				obj, _ := d.(map[string]any)
				if obj["type"] != "function" {
					return nil
				}
			}
		case "store":
			if x != false {
				return nil
			}
		case "n":
			if x != float64(1) {
				return nil
			}
		default:
			return nil
		}
	}
	if v.Protocol == "responses" {
		m["store"] = false
	}
	out, _ := json.Marshal(m)
	return out
}
func safeInput(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, a := range x {
			switch strings.ToLower(k) {
			case "file_id", "file_url", "input_file", "url", "image_url", "audio_url", "video_url", "server_url", "container_id":
				return false
			case "type":
				switch a {
				case "message", "input_text", "output_text", "text", "function_call", "function_call_output", "function":
				default:
					return false
				}
			}
			if !safeInput(a) {
				return false
			}
		}
	case []any:
		for _, a := range x {
			if !safeInput(a) {
				return false
			}
		}
	}
	return true
}
