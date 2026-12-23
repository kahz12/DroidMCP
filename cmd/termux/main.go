// Command termux provides an MCP server for native Android/Termux interaction.
// Every tool that starts a program goes through runCommand (exec.go), which
// enforces the run_command allowlist (DROIDMCP_TERMUX_ALLOWLIST, mandatory),
// per-call timeouts, byte caps on stdout/stderr, and SIGTERM-on-cancel.
// read_env and get_storage start nothing: they read the server's own
// environment and statfs(2).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kahz12/droidmcp/internal/buildinfo"
	"github.com/kahz12/droidmcp/internal/config"
	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/logger"
	"github.com/kahz12/droidmcp/internal/phone"
	"github.com/kahz12/droidmcp/internal/termuxapi"
	"github.com/mark3labs/mcp-go/mcp"
)

var cfg *config.Config

func main() {
	var err error
	cfg, err = config.LoadConfig("termux")
	if err != nil {
		logger.Fatal("Failed to load config", err)
	}

	// Even with the allowlist, mcp-termux exposes process-level access to
	// the host. Refuse to start without an API key so anything else on
	// localhost (other apps, adb) cannot just connect.
	apiKey := config.ResolveAPIKey("termux")
	// Over stdio there is no listener, so only the launching process can reach it.
	if apiKey == "" && !cfg.Stdio() {
		logger.Log.Error("mcp-termux requires DROIDMCP_TERMUX_KEY or DROIDMCP_API_KEY to be set. Refusing to start.")
		os.Exit(1)
	}

	// run_command is a shell, so there is no allow-all default: the operator
	// lists the programs it may start, or opts into all of them with "*".
	// Nothing to check when run_command is switched off.
	if !cfg.ToolDisabled("run_command") {
		unrestricted, err := checkAllowlistConfig(os.Getenv(allowlistEnv))
		if err != nil {
			logger.Log.Error("mcp-termux: " + err.Error() + ". Refusing to start.")
			os.Exit(1)
		}
		if unrestricted {
			logger.Log.Warn("mcp-termux: " + allowlistEnv + "=* lets run_command start any program")
		}
	}

	server := core.NewDroidServer("mcp-termux", buildinfo.Version)
	server.APIKey = apiKey
	server.DefaultRateLimits = defaultRateLimits
	registerTools(server)

	if err := server.Serve(cfg); err != nil {
		logger.Fatal("Server failed", err)
	}
}

// defaultRateLimits caps termux_sms_send like mcp-sms's send_sms, unless
// DROIDMCP_TERMUX_RATE_LIMITS says otherwise.
var defaultRateLimits = map[string]config.RateLimit{"termux_sms_send": phone.SendLimit}

func registerTools(s *core.DroidServer) {
	addTool := func(t mcp.Tool, h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)) {
		s.MCPServer.AddTool(t, h)
	}

	// Generic shell access. Subject to DROIDMCP_TERMUX_ALLOWLIST.
	addTool(mcp.NewTool("run_command",
		mcp.WithDescription("Execute a command in Termux shell. Returns JSON {stdout, stderr, exit_code, ...}."),
		mcp.WithString("command", mcp.Required(), mcp.Description("The program to execute (no shell)")),
		mcp.WithArray("args", mcp.WithStringItems(),
			mcp.Description("Arguments, one per element (preserves spaces and metacharacters in each arg)")),
		mcp.WithString("cwd", mcp.Description("Working directory for the child process")),
		mcp.WithObject("env_extra", mcp.Description("Extra environment variables to set on top of the parent env. The server's own credentials are not passed on. PATH and variables that load code (LD_*, DYLD_*, BASH_ENV, ENV, ...) are rejected.")),
		mcp.WithNumber("timeout_seconds", mcp.Description("Per-call timeout. Default 30s, max 300s.")),
	), handleRunCommand)

	addTool(mcp.NewTool("install_pkg",
		mcp.WithDescription("Install a package via pkg install -y"),
		mcp.WithString("package", mcp.Required(), mcp.Description("Name of one package in the configured repositories, e.g. openssh")),
		mcp.WithNumber("timeout_seconds", mcp.Description("Per-call timeout. Default 30s, max 300s.")),
	), handleInstallPkg)

	addTool(mcp.NewTool("list_pkgs",
		mcp.WithDescription("List installed packages"),
	), handleListPkgs)

	addTool(mcp.NewTool("read_env",
		mcp.WithDescription("Read environment variables. Returns JSON {name, value} or {vars: {...}} when no name is given. Values of variables whose names look like credentials (containing TOKEN, SECRET, PASSWORD, API_KEY, or KEY as a word) are replaced with \"[REDACTED]\" and their names listed in `redacted`."),
		mcp.WithString("name", mcp.Description("Name of the environment variable. If empty, lists all")),
	), handleReadEnv)

	addTool(mcp.NewTool("get_storage",
		mcp.WithDescription("Get storage usage (total/used/available bytes) for Termux home, prefix, and shared storage, or a specific path."),
		mcp.WithString("path", mcp.Description("Optional path to inspect instead of the default set")),
	), handleGetStorage)

	// termux-api wrappers. These bypass the allowlist because the operator
	// already opted into them by deploying mcp-termux; the allowlist's job
	// is to limit the *generic* shell, not the dedicated tools. Operators
	// switch individual ones off with DROIDMCP_TERMUX_DISABLED_TOOLS.
	addTool(mcp.NewTool("termux_battery_status",
		mcp.WithDescription("Get battery status (level, plugged, health)"),
		mcp.WithNumber("timeout_seconds", mcp.Description("Per-call timeout")),
	), handleBatteryStatus)

	addTool(mcp.NewTool("termux_location",
		mcp.WithDescription("Get device location"),
		mcp.WithString("provider", mcp.Description("Location provider: gps, network, passive (default: gps)")),
		mcp.WithString("request", mcp.Description("Request type: once or last (default: once)")),
		mcp.WithNumber("timeout_seconds", mcp.Description("Per-call timeout")),
	), handleLocation)

	addTool(mcp.NewTool("termux_notification",
		mcp.WithDescription("Show an Android notification"),
		mcp.WithString("title", mcp.Description("Notification title")),
		mcp.WithString("content", mcp.Description("Notification body")),
		mcp.WithString("id", mcp.Description("Optional notification id (replace previous)")),
	), handleNotification)

	addTool(mcp.NewTool("termux_toast",
		mcp.WithDescription("Show a short on-screen toast"),
		mcp.WithString("text", mcp.Required(), mcp.Description("Text to display")),
	), handleToast)

	addTool(mcp.NewTool("termux_sms_send",
		mcp.WithDescription("Send a real SMS. Requires SMS permission for Termux:API."),
		mcp.WithString("number", mcp.Required(), mcp.Description("Recipient phone number(s): digits with an optional leading +, comma-separated, at most 10")),
		mcp.WithString("text", mcp.Required(), mcp.Description("Message body, at most 4000 characters")),
	), handleSMSSend)

	addTool(mcp.NewTool("termux_tts_speak",
		mcp.WithDescription("Speak text via the device's TTS engine"),
		mcp.WithString("text", mcp.Required(), mcp.Description("Text to speak")),
		mcp.WithString("language", mcp.Description("BCP47 tag, e.g. en-US")),
		mcp.WithNumber("rate", mcp.Description("Speech rate (1.0 = normal)")),
		mcp.WithNumber("pitch", mcp.Description("Speech pitch (1.0 = normal)")),
	), handleTTSSpeak)
}

func handleRunCommand(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	command, err := req.RequireString("command")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	opts := execOptions{
		Command:  command,
		Args:     req.GetStringSlice("args", nil),
		Cwd:      req.GetString("cwd", ""),
		EnvExtra: core.StringMapArg(req, "env_extra"),
		Timeout:  timeoutFromReq(req),
	}
	return runAndRender(ctx, opts)
}

// packageName is Debian's syntax for a package name. It leaves out what apt also
// accepts in place of a name: a path to a local .deb, whose maintainer scripts
// would run outside the allowlist, "name=version", "name/release" and search
// patterns.
var packageName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)

// checkPackageName rejects anything apt would not read as "install this
// package from the repositories". A trailing "-" asks apt to remove the
// package, and pkg's -y would confirm it.
func checkPackageName(name string) error {
	if !packageName.MatchString(name) || strings.HasSuffix(name, "-") || strings.HasSuffix(name, ".deb") {
		return fmt.Errorf("%q is not a package name: use lowercase letters, digits, '+', '.' and '-', starting with a letter or digit and not ending in '-' or '.deb'", name)
	}
	return nil
}

func handleInstallPkg(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	pkgName, err := req.RequireString("package")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := checkPackageName(pkgName); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return runAndRender(ctx, execOptions{
		Command: "pkg",
		Args:    []string{"install", "-y", "--", pkgName},
		Timeout: timeoutFromReq(req),
		Trusted: true,
	})
}

func handleListPkgs(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return runAndRender(ctx, execOptions{
		Command: "pkg",
		Args:    []string{"list-installed"},
		Trusted: true,
	})
}

// envResult is the JSON shape for read_env. Either Name+Value (single
// lookup) or Vars (full dump) is populated; Redacted names the variables whose
// values were withheld.
type envResult struct {
	Name     string            `json:"name,omitempty"`
	Value    string            `json:"value,omitempty"`
	Vars     map[string]string `json:"vars,omitempty"`
	Redacted []string          `json:"redacted,omitempty"`
}

// handleReadEnv returns environment variables, withholding the values of those
// whose names look like credentials (the logger's rule). The server's own
// environment typically holds DROIDMCP_*_KEY and tokens such as GITHUB_TOKEN;
// handing them to the calling model would let a prompt injection exfiltrate
// them.
func handleReadEnv(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := req.GetString("name", "")
	if name != "" {
		res := envResult{Name: name, Value: os.Getenv(name)}
		if res.Value != "" && logger.IsSensitiveKey(name) {
			res.Value = logger.RedactedMarker
			res.Redacted = []string{name}
		}
		return core.JSONResult(res)
	}
	res := envResult{Vars: make(map[string]string, len(os.Environ()))}
	for _, e := range os.Environ() {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		if v != "" && logger.IsSensitiveKey(k) {
			v = logger.RedactedMarker
			res.Redacted = append(res.Redacted, k)
		}
		res.Vars[k] = v
	}
	sort.Strings(res.Redacted)
	return core.JSONResult(res)
}

func handleBatteryStatus(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-battery-status",
		Timeout: timeoutFromReq(req),
		Trusted: true,
	})
}

func handleLocation(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, err := termuxapi.LocationArgs(req.GetString("provider", "gps"), req.GetString("request", "once"))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-location",
		Args:    args,
		Timeout: timeoutFromReq(req),
		Trusted: true,
	})
}

func handleNotification(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := []string{}
	if t := req.GetString("title", ""); t != "" {
		args = append(args, "--title", t)
	}
	if c := req.GetString("content", ""); c != "" {
		args = append(args, "--content", c)
	}
	if id := req.GetString("id", ""); id != "" {
		args = append(args, "--id", id)
	}
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-notification",
		Args:    args,
		Trusted: true,
	})
}

func handleToast(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	text, err := req.RequireString("text")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-toast",
		Stdin:   text,
		Trusted: true,
	})
}

func handleSMSSend(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	number, err := req.RequireString("number")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	recipients, _, err := phone.ParseRecipients(number)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	text, err := req.RequireString("text")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := phone.CheckBody(text); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	// Same contract as mcp-sms: the recipients are validated phone numbers in
	// one argv element, and the body goes on stdin, so it never reaches the
	// command line where it could be parsed as an option.
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-sms-send",
		Args:    []string{"-n", recipients},
		Stdin:   text,
		Trusted: true,
	})
}

func handleTTSSpeak(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	text, err := req.RequireString("text")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	args := []string{}
	if l := req.GetString("language", ""); l != "" {
		args = append(args, "-l", l)
	}
	if r := req.GetFloat("rate", 0); r > 0 {
		args = append(args, "-r", formatFloat(r))
	}
	if p := req.GetFloat("pitch", 0); p > 0 {
		args = append(args, "-p", formatFloat(p))
	}
	return runAPIAndRender(ctx, execOptions{
		Command: "termux-tts-speak",
		Args:    args,
		Stdin:   text,
		Trusted: true,
	})
}

// runAndRender is the common tail of run_command, install_pkg and list_pkgs:
// invoke runCommand and turn its result into a JSON tool response, marking
// failures (and non-zero exit codes) as error results so the MCP client can
// short-circuit.
func runAndRender(ctx context.Context, opts execOptions) (*mcp.CallToolResult, error) {
	res, err := runCommand(ctx, opts)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	body, mErr := json.Marshal(res)
	if mErr != nil {
		return mcp.NewToolResultError(mErr.Error()), nil
	}
	if res.Failed() {
		return mcp.NewToolResultError(string(body)), nil
	}
	return mcp.NewToolResultText(string(body)), nil
}

// runAPIAndRender is runAndRender for the dedicated termux-* wrappers. Termux:API
// reports a refusal (a missing permission, a failed endpoint) as an error
// document on stdout with exit 0, so a run that printed one is an error too —
// otherwise termux_sms_send would look like it sent a message that never left.
// run_command does not use it: arbitrary programs may print such JSON.
func runAPIAndRender(ctx context.Context, opts execOptions) (*mcp.CallToolResult, error) {
	res, err := runCommand(ctx, opts)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if !res.Failed() {
		if msg, failed := termuxapi.Failure(opts.Command, res.Stdout); failed {
			return mcp.NewToolResultError(msg), nil
		}
	}
	body, mErr := json.Marshal(res)
	if mErr != nil {
		return mcp.NewToolResultError(mErr.Error()), nil
	}
	if res.Failed() {
		return mcp.NewToolResultError(string(body)), nil
	}
	return mcp.NewToolResultText(string(body)), nil
}

// timeoutFromReq pulls timeout_seconds from the request and clamps to the
// allowed range. 0 means "let runCommand pick the default".
func timeoutFromReq(req mcp.CallToolRequest) time.Duration {
	return core.TimeoutArg(req, 0, maxExecTimeout)
}

// formatFloat renders f in its shortest decimal form, without an exponent.
func formatFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
