package main

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/proc"
	"github.com/kahz12/droidmcp/internal/termuxapi"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	defaultExecTimeout = 15 * time.Second
	maxExecTimeout     = 120 * time.Second
	maxOutputBytes     = 1 << 20 // 1 MiB per stream

	binSMSList = "termux-sms-list"
	binSMSSend = "termux-sms-send"
)

// lookPath is overridable in tests.
var lookPath = exec.LookPath

// ensureBinaries fails with an actionable hint when a termux-api wrapper is
// not installed.
func ensureBinaries(names ...string) error {
	return termuxapi.Ensure(lookPath, names...)
}

// runCmd runs a backend command under the per-call timeout (default when not
// positive). When stdin is non-empty it is written to the child's standard
// input — this is how send_sms passes the message body, so caller text is
// never placed on the argument list.
func runCmd(ctx context.Context, name string, args []string, stdin string, timeout time.Duration) *proc.Result {
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	return proc.Run(ctx, proc.Options{Name: name, Args: args, Stdin: in, Timeout: timeout, MaxBytes: maxOutputBytes})
}

// reqTimeout reads the optional timeout_seconds argument, clamped to
// (0, maxExecTimeout].
func reqTimeout(req mcp.CallToolRequest, def time.Duration) time.Duration {
	return core.TimeoutArg(req, def, maxExecTimeout)
}
