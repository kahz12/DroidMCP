package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/logger"
	"github.com/kahz12/droidmcp/internal/phone"
	"github.com/mark3labs/mcp-go/mcp"
)

func writeFile(path, body string, mode os.FileMode) error {
	return os.WriteFile(path, []byte(body), mode)
}

func pathEnv() string { return os.Getenv("PATH") }

func callRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}}
}

func resultText(t *testing.T, res *mcp.CallToolResult) (string, bool) {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatal("expected at least one content block")
	}
	tc, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	return tc.Text, res.IsError
}

func TestHandleRunCommandJSON(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{
		"command": "/bin/sh",
		"args":    []any{"-c", "echo hi"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if isErr {
		t.Fatalf("unexpected error result: %s", text)
	}
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	if strings.TrimSpace(got.Stdout) != "hi" {
		t.Errorf("stdout: %q", got.Stdout)
	}
	if got.ExitCode != 0 {
		t.Errorf("exit_code: %d", got.ExitCode)
	}
}

func TestHandleRunCommandNonZeroIsErrorResult(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{
		"command": "/bin/sh",
		"args":    []any{"-c", "exit 5"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if !isErr {
		t.Fatalf("expected error result, got success: %s", text)
	}
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if got.ExitCode != 5 {
		t.Errorf("exit_code: %d", got.ExitCode)
	}
}

func TestHandleRunCommandMissingCommand(t *testing.T) {
	t.Setenv(allowlistEnv, allowAll)
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	_, isErr := resultText(t, res)
	if !isErr {
		t.Fatal("expected error for missing command")
	}
}

func TestHandleRunCommandEnvExtraAndCwd(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	dir := t.TempDir()
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{
		"command": "/bin/sh",
		"args":    []any{"-c", "echo $X"},
		"env_extra": map[string]any{
			"X": "from-env",
		},
		"cwd": dir,
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if isErr {
		t.Fatalf("unexpected error: %s", text)
	}
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if strings.TrimSpace(got.Stdout) != "from-env" {
		t.Errorf("env_extra didn't propagate: %q", got.Stdout)
	}
}

func TestHandleRunCommandTimeoutCap(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{
		"command":         "/bin/sh",
		"args":            []any{"-c", "sleep 30"},
		"timeout_seconds": float64(1),
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := resultText(t, res)
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if !got.TimedOut {
		t.Errorf("expected timed_out, got %+v", got)
	}
}

func TestHandleRunCommandAllowlistBlocks(t *testing.T) {
	t.Setenv(allowlistEnv, "ls,echo")
	res, err := handleRunCommand(context.Background(), callRequest(map[string]any{
		"command": "/bin/sh",
		"args":    []any{"-c", "echo nope"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if !isErr {
		t.Fatal("expected allowlist block to surface as error result")
	}
	if !strings.Contains(text, allowlistEnv) {
		t.Errorf("expected %s in error, got %q", allowlistEnv, text)
	}
}

func TestHandleInstallPkg(t *testing.T) {
	t.Setenv(allowlistEnv, allowAll)
	// The real `pkg` is not available here, so a shim earlier on PATH stands
	// in for it and echoes the args it receives.
	dir := t.TempDir()
	fake := dir + "/pkg"
	if err := writeFile(fake, "#!/bin/sh\necho \"$@\"\n", 0o755); err != nil {
		t.Fatalf("shim: %v", err)
	}
	t.Setenv("PATH", dir+":"+pathEnv())
	install := func(name string) (string, bool) {
		t.Helper()
		res, err := handleInstallPkg(context.Background(), callRequest(map[string]any{"package": name}))
		if err != nil {
			t.Fatal(err)
		}
		return resultText(t, res)
	}

	for _, name := range []string{"openssh", "libc++", "python3.12", "x11-repo", "7zip"} {
		text, isErr := install(name)
		var got execResult
		if err := json.Unmarshal([]byte(text), &got); err != nil || isErr {
			t.Fatalf("%s: %v\n%s", name, err, text)
		}
		if got.Stdout != "install -y -- "+name+"\n" {
			t.Errorf("%s: pkg got %q", name, got.Stdout)
		}
	}

	for _, name := range []string{
		"/sdcard/Download/x.deb", "./x.deb", "x.deb", "openssh-", "openssh=1.0", "openssh/stable",
		"-evil-flag", "--reinstall", "a b", "openssh\n", "~nssh", "?all", "lib*", "", "x",
	} {
		if text, isErr := install(name); !isErr || strings.Contains(text, "install -y") {
			t.Errorf("%q was passed to pkg: %s", name, text)
		}
	}
}

func TestHandleListPkgsTrusted(t *testing.T) {
	t.Setenv(allowlistEnv, "ls") // "pkg" is not allowlisted
	dir := t.TempDir()
	fake := dir + "/pkg"
	if err := writeFile(fake, "#!/bin/sh\necho list-installed-output\n", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+pathEnv())
	res, err := handleListPkgs(context.Background(), callRequest(nil))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if isErr {
		t.Fatalf("trusted handler should bypass allowlist, got error: %s", text)
	}
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if !strings.Contains(got.Stdout, "list-installed-output") {
		t.Errorf("unexpected stdout: %q", got.Stdout)
	}
}

func TestHandleReadEnvSingle(t *testing.T) {
	t.Setenv("DROIDMCP_TEST_RE", "yes")
	res, err := handleReadEnv(context.Background(), callRequest(map[string]any{
		"name": "DROIDMCP_TEST_RE",
	}))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := resultText(t, res)
	var got envResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	if got.Name != "DROIDMCP_TEST_RE" || got.Value != "yes" {
		t.Errorf("unexpected: %+v", got)
	}
}

func TestHandleReadEnvAll(t *testing.T) {
	t.Setenv("DROIDMCP_TEST_RE_DUMP", "found")
	res, err := handleReadEnv(context.Background(), callRequest(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := resultText(t, res)
	var got envResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if got.Vars["DROIDMCP_TEST_RE_DUMP"] != "found" {
		t.Errorf("expected env dump to include the test var, got %d entries", len(got.Vars))
	}
}

func TestHandleReadEnvRedactsCredentials(t *testing.T) {
	t.Setenv("DROIDMCP_TERMUX_KEY", "hunter2")
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("DROIDMCP_TEST_PLAIN", "visible")

	res, err := handleReadEnv(context.Background(), callRequest(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	text, _ := resultText(t, res)
	if strings.Contains(text, "hunter2") || strings.Contains(text, "ghp_secret") {
		t.Fatalf("credential leaked in the env dump: %s", text)
	}
	var got envResult
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if got.Vars["GITHUB_TOKEN"] != logger.RedactedMarker || got.Vars["DROIDMCP_TEST_PLAIN"] != "visible" {
		t.Errorf("unexpected values: GITHUB_TOKEN=%q DROIDMCP_TEST_PLAIN=%q", got.Vars["GITHUB_TOKEN"], got.Vars["DROIDMCP_TEST_PLAIN"])
	}
	for _, name := range []string{"DROIDMCP_TERMUX_KEY", "GITHUB_TOKEN"} {
		found := false
		for _, r := range got.Redacted {
			found = found || r == name
		}
		if !found {
			t.Errorf("%s missing from redacted list %q", name, got.Redacted)
		}
	}

	// Asking for one by name is redacted too.
	res, err = handleReadEnv(context.Background(), callRequest(map[string]any{"name": "GITHUB_TOKEN"}))
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := resultText(t, res); strings.Contains(text, "ghp_secret") {
		t.Errorf("single lookup leaked the token: %s", text)
	}
}

func TestTimeoutFromReqClamps(t *testing.T) {
	d := timeoutFromReq(callRequest(map[string]any{
		"timeout_seconds": float64(99999),
	}))
	if d != maxExecTimeout {
		t.Errorf("expected clamp to %v, got %v", maxExecTimeout, d)
	}
	d = timeoutFromReq(callRequest(map[string]any{}))
	if d != 0 {
		t.Errorf("expected 0 (default), got %v", d)
	}
}

// termuxShims puts stand-ins for the named Termux:API commands first on PATH.
// Each prints one "arg:" line per argument and then its stdin as a "stdin:"
// line, so a test sees exactly what the handler passed and through which
// channel. exitCode lets a test simulate a failing command.
func termuxShims(t *testing.T, exitCode string, names ...string) {
	t.Helper()
	requireSh(t)
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf 'arg:%s\\n' \"$a\"; done\n" +
		"printf 'stdin:%s\\n' \"$(cat)\"\n" +
		"exit " + exitCode + "\n"
	for _, name := range names {
		if err := writeFile(filepath.Join(dir, name), script, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+pathEnv())
}

type termuxHandler = func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)

func TestTermuxAPIHandlersArgv(t *testing.T) {
	// The Termux:API handlers are trusted: they must run even when the
	// run_command allowlist does not list their binaries.
	t.Setenv(allowlistEnv, "ls")
	termuxShims(t, "0", "termux-battery-status", "termux-location", "termux-notification",
		"termux-toast", "termux-sms-send", "termux-tts-speak")

	cases := []struct {
		name    string
		handler termuxHandler
		args    map[string]any
		want    []string
	}{
		{"battery", handleBatteryStatus, nil, []string{"stdin:"}},
		// termux-location's own defaults, made explicit.
		{"location defaults", handleLocation, nil, []string{"arg:-p", "arg:gps", "arg:-r", "arg:once", "stdin:"}},
		{"location", handleLocation, map[string]any{"provider": "gps", "request": "last"},
			[]string{"arg:-p", "arg:gps", "arg:-r", "arg:last", "stdin:"}},
		{"notification without fields", handleNotification, nil, []string{"stdin:"}},
		{"notification", handleNotification, map[string]any{"title": "T", "content": "C", "id": "7"},
			[]string{"arg:--title", "arg:T", "arg:--content", "arg:C", "arg:--id", "arg:7", "stdin:"}},
		// Toast and TTS text travels on stdin, so text that looks like a flag
		// stays text.
		{"toast", handleToast, map[string]any{"text": "-s hello"}, []string{"stdin:-s hello"}},
		{"tts defaults", handleTTSSpeak, map[string]any{"text": "hola"}, []string{"stdin:hola"}},
		{"tts", handleTTSSpeak, map[string]any{"text": "-l xx", "language": "es-ES", "rate": 1.5, "pitch": 1.0},
			[]string{"arg:-l", "arg:es-ES", "arg:-r", "arg:1.5", "arg:-p", "arg:1", "stdin:-l xx"}},
		// The message body travels on stdin, as in mcp-sms, so a body that
		// looks like a flag is still the body; recipients come back cleaned.
		{"sms", handleSMSSend, map[string]any{"number": " +34600000000, 600111222", "text": "--help me"},
			[]string{"arg:-n", "arg:+34600000000,600111222", "stdin:--help me"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tc.handler(context.Background(), callRequest(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			text, isErr := resultText(t, res)
			if isErr {
				t.Fatalf("unexpected error result: %s", text)
			}
			var got execResult
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, text)
			}
			lines := strings.Split(strings.TrimSuffix(got.Stdout, "\n"), "\n")
			if strings.Join(lines, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("command saw:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestTermuxAPIHandlersRequireArgs(t *testing.T) {
	termuxShims(t, "0", "termux-toast", "termux-sms-send", "termux-tts-speak")
	for name, tc := range map[string]struct {
		handler termuxHandler
		args    map[string]any
	}{
		"toast without text":  {handleToast, nil},
		"sms without number":  {handleSMSSend, map[string]any{"text": "hi"}},
		"sms without text":    {handleSMSSend, map[string]any{"number": "123"}},
		"sms with blank text": {handleSMSSend, map[string]any{"number": "123", "text": "  "}},
		// Recipients get the same validation as mcp-sms: an option-like or
		// space-split "number" never reaches termux-sms-send.
		"sms with option-like number": {handleSMSSend, map[string]any{"number": "-s", "text": "hi"}},
		"sms with spaced number":      {handleSMSSend, map[string]any{"number": "600 111 222", "text": "hi"}},
		"sms with a name":             {handleSMSSend, map[string]any{"number": "mom", "text": "hi"}},
		"tts without text":            {handleTTSSpeak, map[string]any{"language": "es-ES"}},
	} {
		res, err := tc.handler(context.Background(), callRequest(tc.args))
		if err != nil {
			t.Fatal(err)
		}
		if text, isErr := resultText(t, res); !isErr || strings.Contains(text, "stdin:") {
			t.Errorf("%s: got %q (error=%v), want an argument error before running the command", name, text, isErr)
		}
	}
}

// A Termux:API command that fails (e.g. a missing permission) must surface as
// an error result that keeps the exit code.
func TestTermuxAPIHandlerFailureIsErrorResult(t *testing.T) {
	termuxShims(t, "3", "termux-sms-send")
	res, err := handleSMSSend(context.Background(), callRequest(map[string]any{"number": "123", "text": "hi"}))
	if err != nil {
		t.Fatal(err)
	}
	text, isErr := resultText(t, res)
	if !isErr {
		t.Fatalf("expected an error result, got: %s", text)
	}
	var got execResult
	if err := json.Unmarshal([]byte(text), &got); err != nil || got.ExitCode != 3 {
		t.Fatalf("exit code not reported: %+v %v", got, err)
	}
}

// SMS sending is rate limited out of the box. The limit must name a tool this
// server registers — core refuses to start on a built-in limit for a missing
// tool, so a rename would otherwise surface only at startup — and use the
// shared SMS policy.
func TestDefaultRateLimitsCoverSMSSending(t *testing.T) {
	s := core.NewDroidServer("mcp-termux", "test")
	registerTools(s)
	limit, ok := defaultRateLimits["termux_sms_send"]
	if !ok {
		t.Fatal("termux_sms_send must have a built-in rate limit")
	}
	if limit != phone.SendLimit {
		t.Errorf("termux_sms_send limit %v, want the shared %v", limit, phone.SendLimit)
	}
	for name := range defaultRateLimits {
		if s.MCPServer.GetTool(name) == nil {
			t.Errorf("built-in rate limit for unregistered tool %q", name)
		}
	}
}

// errorDocShim installs a command that prints a Termux:API error document and
// exits 0, as the real wrappers do when Termux:API refuses.
func errorDocShim(t *testing.T, name, doc string) {
	t.Helper()
	requireSh(t)
	dir := t.TempDir()
	script := "#!/bin/sh\ncat > /dev/null\necho '" + doc + "'\n"
	if err := writeFile(filepath.Join(dir, name), script, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+pathEnv())
}

// termux_sms_send must not look like it sent a message Termux:API refused.
func TestTermuxAPIHandlersReportErrorDocuments(t *testing.T) {
	errorDocShim(t, "termux-sms-send", `{"error":"Please grant the following permission to use this command: android.permission.SEND_SMS"}`)
	text, isErr := resultText(t, must(handleSMSSend(context.Background(), callRequest(map[string]any{"number": "123", "text": "hi"}))))
	if !isErr || !strings.Contains(text, "SEND_SMS") || !strings.Contains(text, "Termux:API → Permissions") {
		t.Fatalf("got isErr=%v %q, want the permission error", isErr, text)
	}

	errorDocShim(t, "termux-location", `{"API_ERROR":"Failed to get location"}`)
	text, isErr = resultText(t, must(handleLocation(context.Background(), callRequest(nil))))
	if !isErr || !strings.Contains(text, "termux-location: Failed to get location") {
		t.Fatalf("got isErr=%v %q, want the API error", isErr, text)
	}
}

// run_command runs arbitrary programs, whose output may well be JSON with an
// "error" field; that is their output, not a Termux:API refusal.
func TestRunCommandLeavesErrorShapedOutputAlone(t *testing.T) {
	errorDocShim(t, "printjson", `{"error":"from my own program"}`)
	t.Setenv(allowlistEnv, "printjson")
	text, isErr := resultText(t, must(handleRunCommand(context.Background(), callRequest(map[string]any{"command": "printjson"}))))
	if isErr || !strings.Contains(text, "from my own program") {
		t.Fatalf("got isErr=%v %q, want the program's output as a success", isErr, text)
	}
}

func must(res *mcp.CallToolResult, err error) *mcp.CallToolResult {
	if err != nil {
		panic(err)
	}
	return res
}

// "updates" never exits, so it is refused instead of always timing out, and
// so is a provider termux-location does not know.
func TestLocationRejectsUnsupportedArgs(t *testing.T) {
	for _, args := range []map[string]any{{"request": "updates"}, {"provider": "satellite"}} {
		res, err := handleLocation(context.Background(), callRequest(args))
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Errorf("%v was accepted", args)
		}
	}
}

func TestSMSSendRejectsOversizeText(t *testing.T) {
	res, err := handleSMSSend(context.Background(), callRequest(map[string]any{
		"number": "+15551234567", "text": strings.Repeat("a", phone.MaxBodyRunes+1),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("oversize text was accepted")
	}
}
