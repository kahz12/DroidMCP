// Package termuxapi holds what every server that wraps the termux-* commands
// needs: a clear error when the termux-api package is missing (Ensure), and
// recognising the error documents Termux:API prints on stdout (Failure). The
// termux-* wrappers exit 0 even then, so a server that only checks the exit
// status would report a missing permission as a successful call — or, for
// termux-sms-send, claim it sent a message that never left. Every server that
// passes Termux:API output on checks it here first.
package termuxapi

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MissingHint explains a missing termux-* wrapper: the commands come from the
// termux-api package, and they only work with the Termux:API app installed.
const MissingHint = "termux-api package not installed; run `pkg install termux-api` and ensure the Termux:API app is installed on the device"

// Ensure returns an error naming the first of names that lookPath cannot find,
// with MissingHint, instead of the bare "no such file or directory" exec would
// give. lookPath is a parameter so each server's tests can simulate a device
// without the package.
func Ensure(lookPath func(string) (string, error), names ...string) error {
	for _, n := range names {
		if _, err := lookPath(n); err != nil {
			return fmt.Errorf("%s: %s", n, MissingHint)
		}
	}
	return nil
}

// errorKeys are the fields Termux:API reports a failure in: {"error": "…"}
// for a missing permission (e.g. "Please grant the following permission to use
// this command: android.permission.READ_SMS") and {"API_ERROR": "…"} for an
// endpoint that failed (termux-location's "Failed to get location").
var errorKeys = []string{"error", "API_ERROR"}

// permissionHint says where a missing permission is granted; the API's own
// message names the permission but not that.
const permissionHint = "grant it to the Termux:API app in Android Settings → Apps → Termux:API → Permissions, then retry"

// Failure reports whether stdout is a Termux:API error document — a JSON
// object whose only field is "error" or "API_ERROR", holding a non-empty
// string — and returns the message a tool should fail with: the command, the
// API's message and, for a permission error, where to grant it. A result
// object, an array, an object with other fields or plain text is not an error
// document, so a real result is never mistaken for one.
func Failure(command, stdout string) (string, bool) {
	s := strings.TrimSpace(stdout)
	if !strings.HasPrefix(s, "{") {
		return "", false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &doc) != nil || len(doc) != 1 {
		return "", false
	}
	for _, key := range errorKeys {
		raw, ok := doc[key]
		if !ok {
			continue
		}
		var msg string
		if json.Unmarshal(raw, &msg) != nil || strings.TrimSpace(msg) == "" {
			return "", false
		}
		out := fmt.Sprintf("%s: %s", command, strings.TrimSpace(msg))
		if strings.Contains(strings.ToLower(msg), "permission") {
			out += " (" + permissionHint + ")"
		}
		return out, true
	}
	return "", false
}

// Values termux-location accepts for -p and -r. "updates" is deliberately
// absent: it keeps printing new positions and never exits, so a
// request/response tool would only ever end on its timeout.
var (
	locationProviders = map[string]bool{"gps": true, "network": true, "passive": true}
	locationRequests  = map[string]bool{"once": true, "last": true}
)

// LocationArgs validates a provider and request for termux-location
// (case-insensitively) and returns its argument vector.
func LocationArgs(provider, request string) ([]string, error) {
	provider, request = strings.ToLower(provider), strings.ToLower(request)
	if !locationProviders[provider] {
		return nil, fmt.Errorf("unknown provider %q (want gps, network or passive)", provider)
	}
	if !locationRequests[request] {
		return nil, fmt.Errorf("unknown request %q (want once or last)", request)
	}
	return []string{"-p", provider, "-r", request}, nil
}
