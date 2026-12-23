package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// JSONResult marshals v as the text of a successful tool result. Marshalling
// only fails for a value no handler should build (a channel, a cycle), and then
// the call fails with the reason instead of returning an empty payload.
func JSONResult(v any) (*mcp.CallToolResult, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(string(body)), nil
}

// RawJSONResult returns s (trimmed) as the tool result when it already is a
// JSON document, as the Termux:API commands print, and wraps it as
// {"raw": …} otherwise so the caller still gets something inspectable.
func RawJSONResult(s string) (*mcp.CallToolResult, error) {
	s = strings.TrimSpace(s)
	if s != "" && json.Valid([]byte(s)) {
		return mcp.NewToolResultText(s), nil
	}
	return JSONResult(map[string]string{"raw": s})
}

// UniqueNames returns names with every one made different from the others, for
// results whose rows are objects keyed by column: two columns under one key
// would leave only the last value. The first "id" keeps its name and the next
// ones become "id_2", "id_3"; an empty name becomes "column_N", N being its
// position from 1. A made-up name never takes one that another column has.
func UniqueNames(names []string) []string {
	taken := make(map[string]bool, len(names))
	for _, n := range names {
		taken[n] = true
	}
	used := make(map[string]bool, len(names))
	out := make([]string, len(names))
	for i, name := range names {
		if name != "" && !used[name] {
			out[i], used[name] = name, true
			continue
		}
		base, n := name, 2
		if name == "" {
			base, n = "column", i+1
		}
		for {
			candidate := fmt.Sprintf("%s_%d", base, n)
			if !taken[candidate] && !used[candidate] {
				out[i], used[candidate] = candidate, true
				break
			}
			n++
		}
	}
	return out
}

// StringMapArg reads an object argument as a string-to-string map, dropping
// values that are not strings. It returns nil when the argument is absent, not
// an object, or holds no string values. mcp-go has no typed getter for
// WithObject arguments.
func StringMapArg(req mcp.CallToolRequest, name string) map[string]string {
	raw, ok := req.GetArguments()[name].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
