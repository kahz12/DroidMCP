package main

import (
	"context"
	"os/exec"
	"time"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/proc"
	"github.com/kahz12/droidmcp/internal/termuxapi"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	defaultExecTimeout  = 15 * time.Second
	locationExecTimeout = 30 * time.Second
	maxExecTimeout      = 120 * time.Second
	maxOutputBytes      = 1 << 20 // 1 MiB per stream

	binBattery  = "termux-battery-status"
	binLocation = "termux-location"
	binWifiInfo = "termux-wifi-connectioninfo"
	binVolume   = "termux-volume"
	binSensor   = "termux-sensor"
	binSettings = "settings"
)

// lookPath is overridable in tests.
var lookPath = exec.LookPath

// ensureBinaries fails with an actionable hint when a termux-api wrapper is
// not installed.
func ensureBinaries(names ...string) error {
	return termuxapi.Ensure(lookPath, names...)
}

// runSensorCmd runs a backend command under the per-call timeout (default when
// not positive).
func runSensorCmd(ctx context.Context, name string, args []string, timeout time.Duration) *proc.Result {
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	return proc.Run(ctx, proc.Options{Name: name, Args: args, Timeout: timeout, MaxBytes: maxOutputBytes})
}

// reqTimeout reads the optional timeout_seconds argument, clamped to
// (0, maxExecTimeout].
func reqTimeout(req mcp.CallToolRequest, def time.Duration) time.Duration {
	return core.TimeoutArg(req, def, maxExecTimeout)
}
