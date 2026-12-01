package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/termuxapi"
	"github.com/mark3labs/mcp-go/mcp"
)

// notificationAccessHint explains a list_notifications timeout. Without
// Notification Access, termux-notification-list never answers: it neither
// prints an error nor exits, so the timeout is the only signal there is.
//
// Granting that access can itself be refused. Since Android 13, an app
// installed by opening its APK file (a Termux:API APK downloaded from GitHub
// and opened from a file manager or browser, say) may not get Notification
// Access until the user allows restricted settings for it; Android then shows
// "Restricted setting" / "App was denied access" instead of the switch, and
// the hint says how to get past that.
const notificationAccessHint = "%s did not answer within %s. It waits without answering when Termux:API has no Notification Access: grant it in Android Settings → Apps → Special app access → Notification access → Termux:API, then retry. " +
	"If Android refuses with \"Restricted setting\" or \"App was denied access\" (Android 13+ with Termux:API installed from an APK), first open Settings → Apps → Termux:API → ⋮ menu → Allow restricted settings, then grant the access"

// validPriorities is the set termux-notification accepts for --priority.
var validPriorities = map[string]bool{
	"min": true, "low": true, "default": true, "high": true, "max": true,
}

type sendResult struct {
	Sent bool   `json:"sent"`
	ID   string `json:"id,omitempty"`
}

func handleSendNotification(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	content := req.GetString("content", "")
	if strings.TrimSpace(content) == "" {
		return mcp.NewToolResultError("`content` is required and must not be empty"), nil
	}

	args := []string{"--content", content}
	if title := req.GetString("title", ""); title != "" {
		args = append(args, "--title", title)
	}
	id := req.GetString("id", "")
	if id != "" {
		args = append(args, "--id", id)
	}
	if priority := req.GetString("priority", ""); priority != "" {
		p := strings.ToLower(priority)
		if !validPriorities[p] {
			return mcp.NewToolResultError(fmt.Sprintf("unknown priority %q (want min, low, default, high or max)", priority)), nil
		}
		args = append(args, "--priority", p)
	}

	if err := ensureBinaries(binNotify); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	res := runCmd(ctx, binNotify, args, reqTimeout(req, defaultExecTimeout))
	if res.Failed() {
		body, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(body)), nil
	}
	if msg, failed := termuxapi.Failure(binNotify, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	// termux-notification prints nothing on success. We can only echo back the
	// id the caller supplied; a system-assigned id is not reported by the tool.
	return core.JSONResult(sendResult{Sent: true, ID: id})
}

func handleListNotifications(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if err := ensureBinaries(binNotifyList); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	timeout := reqTimeout(req, defaultExecTimeout)
	res := runCmd(ctx, binNotifyList, nil, timeout)
	if res.TimedOut {
		return mcp.NewToolResultError(fmt.Sprintf(notificationAccessHint, binNotifyList, timeout)), nil
	}
	if res.ExitCode != 0 || res.Cancelled {
		body, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(body)), nil
	}
	if msg, failed := termuxapi.Failure(binNotifyList, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	return core.RawJSONResult(res.Stdout)
}

type dismissResult struct {
	Dismissed bool   `json:"dismissed"`
	ID        string `json:"id"`
}

func handleDismissNotification(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := strings.TrimSpace(req.GetString("id", ""))
	if id == "" {
		return mcp.NewToolResultError("`id` is required"), nil
	}
	if err := ensureBinaries(binNotifyRemove); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	// Pass id after a "--" separator so an id beginning with "-" is treated as
	// the positional argument, not parsed as an option by the wrapper's getopts.
	res := runCmd(ctx, binNotifyRemove, []string{"--", id}, reqTimeout(req, defaultExecTimeout))
	if res.Failed() {
		body, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(body)), nil
	}
	if msg, failed := termuxapi.Failure(binNotifyRemove, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	return core.JSONResult(dismissResult{Dismissed: true, ID: id})
}

// zenModeNames maps Android's global zen_mode integer to a readable label.
var zenModeNames = map[int]string{
	0: "off",
	1: "priority_only",
	2: "total_silence",
	3: "alarms_only",
}

type dndResult struct {
	DNDEnabled bool   `json:"dnd_enabled"`
	Mode       string `json:"mode"`
	ZenMode    int    `json:"zen_mode"`
	Source     string `json:"source"`
}

const dndUnavailableHint = "cannot read Do Not Disturb state: the Android settings provider did not return a value (some devices restrict it). Note that Termux:API has no DND getter; this reads global zen_mode from the settings provider."

func handleGetDNDStatus(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if err := ensureBinaries(binSettings); err != nil {
		return mcp.NewToolResultError(dndUnavailableHint + " (`settings` binary not found)"), nil
	}
	res := runCmd(ctx, binSettings, []string{"get", "global", "zen_mode"}, reqTimeout(req, defaultExecTimeout))
	zen, perr := parseSettingsInt(res.Stdout)
	if res.ExitCode != 0 || res.TimedOut || perr != nil {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return mcp.NewToolResultError(fmt.Sprintf("%s (got: %s)", dndUnavailableHint, detail)), nil
	}

	mode, ok := zenModeNames[zen]
	if !ok {
		mode = "unknown"
	}
	return core.JSONResult(dndResult{
		DNDEnabled: zen != 0,
		Mode:       mode,
		ZenMode:    zen,
		Source:     "settings",
	})
}

// parseSettingsInt parses the output of `settings get`, which prints either an
// integer or the literal "null" when the key is unset.
func parseSettingsInt(stdout string) (int, error) {
	s := strings.TrimSpace(stdout)
	if s == "" || s == "null" {
		return 0, fmt.Errorf("no value (got %q)", s)
	}
	return strconv.Atoi(s)
}
