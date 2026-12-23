package core

import (
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// textOf returns a func that takes a handler's results and gives the text of
// its single content item and whether it is an error result.
func textOf(t *testing.T) func(*mcp.CallToolResult, error) (string, bool) {
	return func(res *mcp.CallToolResult, err error) (string, bool) {
		t.Helper()
		return resultText(t, res, err)
	}
}

func resultText(t *testing.T, res *mcp.CallToolResult, err error) (string, bool) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("got %d content items", len(res.Content))
	}
	tc, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", res.Content[0])
	}
	return tc.Text, res.IsError
}

func TestJSONResult(t *testing.T) {
	text, isErr := textOf(t)(JSONResult(map[string]int{"a": 1}))
	if isErr || text != `{"a":1}` {
		t.Errorf("got %q (error %v)", text, isErr)
	}
	if _, isErr := textOf(t)(JSONResult(make(chan int))); !isErr {
		t.Error("an unmarshalable value should give an error result")
	}
}

func TestRawJSONResult(t *testing.T) {
	text, isErr := textOf(t)(RawJSONResult(`{"a":1}` + "\n"))
	if isErr || text != `{"a":1}` {
		t.Errorf("valid JSON should pass through trimmed, got %q (error %v)", text, isErr)
	}
	text, isErr = textOf(t)(RawJSONResult("not json"))
	if isErr || text != `{"raw":"not json"}` {
		t.Errorf("non-JSON should be wrapped, got %q (error %v)", text, isErr)
	}
	if text, _ := textOf(t)(RawJSONResult("")); text != `{"raw":""}` {
		t.Errorf("empty output: got %q", text)
	}
}

func TestUniqueNames(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a,b,c", "a,b,c"},
		{"id,id,id", "id,id_2,id_3"},
		{"id,id,id_2", "id,id_3,id_2"},
		{"id_2,id,id", "id_2,id,id_3"},
		{",x,", "column_1,x,column_3"},
		{",column_1", "column_2,column_1"},
		{",", "column_1,column_2"},
	} {
		if got := strings.Join(UniqueNames(strings.Split(tc.in, ",")), ","); got != tc.want {
			t.Errorf("UniqueNames(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStringMapArg(t *testing.T) {
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"env":   map[string]any{"A": "1", "B": 2, "C": "3"},
		"empty": map[string]any{"B": 2},
		"text":  "not an object",
	}
	got := StringMapArg(req, "env")
	if len(got) != 2 || got["A"] != "1" || got["C"] != "3" {
		t.Fatalf("got %+v, want the two string values", got)
	}
	for _, name := range []string{"empty", "text", "missing"} {
		if got := StringMapArg(req, name); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}
