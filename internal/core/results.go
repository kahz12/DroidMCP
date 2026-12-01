package core

import (
	"encoding/json"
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
