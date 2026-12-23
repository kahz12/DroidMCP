package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/kahz12/droidmcp/internal/phone"
	"github.com/kahz12/droidmcp/internal/termuxapi"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	defaultListLimit   = 10
	defaultSearchLimit = 100
	maxLimit           = 500
	maxOffset          = 1_000_000
	maxSimSlot         = 32
)

// validSMSTypes mirrors the message boxes termux-sms-list accepts for -t.
var validSMSTypes = map[string]bool{
	"all": true, "inbox": true, "sent": true, "draft": true,
	"outbox": true, "failed": true, "queued": true,
}

func handleListSMS(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	smsType := strings.ToLower(strings.TrimSpace(req.GetString("type", "all")))
	if smsType == "" {
		smsType = "all"
	}
	if !validSMSTypes[smsType] {
		return mcp.NewToolResultError(fmt.Sprintf("unknown type %q (want all, inbox, sent, draft, outbox, failed or queued)", smsType)), nil
	}
	limit := clampLimit(req.GetInt("limit", defaultListLimit), defaultListLimit)
	offset := clampOffset(req.GetInt("offset", 0))

	if err := ensureBinaries(binSMSList); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	res := runCmd(ctx, binSMSList, listArgs(smsType, limit, offset), "", reqTimeout(req, defaultExecTimeout))
	if res.Failed() {
		body, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(body)), nil
	}
	if msg, failed := termuxapi.Failure(binSMSList, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	return core.RawJSONResult(res.Stdout)
}

type searchResult struct {
	Count    int              `json:"count"`
	Messages []map[string]any `json:"messages"`
}

func handleSearchSMS(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	query := strings.TrimSpace(req.GetString("query", ""))
	number := strings.TrimSpace(req.GetString("number", ""))
	if query == "" && number == "" {
		return mcp.NewToolResultError("provide at least one of `query` or `number`"), nil
	}
	if number != "" && !strings.ContainsFunc(number, isLetterOrDigit) {
		return mcp.NewToolResultError("`number` must contain digits, or letters for a named sender such as \"BBVA\""), nil
	}
	smsType := strings.ToLower(strings.TrimSpace(req.GetString("type", "all")))
	if smsType == "" {
		smsType = "all"
	}
	if !validSMSTypes[smsType] {
		return mcp.NewToolResultError(fmt.Sprintf("unknown type %q (want all, inbox, sent, draft, outbox, failed or queued)", smsType)), nil
	}
	limit := clampLimit(req.GetInt("limit", defaultSearchLimit), defaultSearchLimit)

	if err := ensureBinaries(binSMSList); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	res := runCmd(ctx, binSMSList, listArgs(smsType, limit, 0), "", reqTimeout(req, defaultExecTimeout))
	if res.Failed() {
		body, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(body)), nil
	}
	if msg, failed := termuxapi.Failure(binSMSList, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	msgs, perr := parseMessages(res.Stdout)
	if perr != nil {
		return mcp.NewToolResultError(perr.Error()), nil
	}
	matched := filterMessages(msgs, query, number)
	return core.JSONResult(searchResult{Count: len(matched), Messages: matched})
}

type sendResult struct {
	Sent       bool     `json:"sent"`
	Recipients []string `json:"recipients"`
	SimSlot    *int     `json:"sim_slot,omitempty"`
}

func handleSendSMS(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	raw := strings.TrimSpace(req.GetString("number", ""))
	if raw == "" {
		return mcp.NewToolResultError("`number` is required (one or more recipients, comma-separated)"), nil
	}
	joined, nums, err := phone.ParseRecipients(raw)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	body := req.GetString("text", "")
	if err := phone.CheckBody(body); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	// Recipients are validated phone numbers passed as one argv element; the
	// body goes on stdin. Neither ever reaches a shell command line.
	args := []string{"-n", joined}
	var slotPtr *int
	if slot := req.GetInt("sim_slot", -1); slot >= 0 {
		if slot > maxSimSlot {
			return mcp.NewToolResultError(fmt.Sprintf("`sim_slot` out of range: %d (max %d)", slot, maxSimSlot)), nil
		}
		args = append(args, "-s", strconv.Itoa(slot))
		s := slot
		slotPtr = &s
	}

	if err := ensureBinaries(binSMSSend); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	res := runCmd(ctx, binSMSSend, args, body, reqTimeout(req, defaultExecTimeout))
	if res.Failed() {
		errBody, _ := json.Marshal(res)
		return mcp.NewToolResultError(string(errBody)), nil
	}
	// termux-sms-send prints nothing on success, but it also exits 0 when
	// Termux:API refuses (no SEND_SMS permission), printing an error document
	// instead: reporting that as sent would claim a message that never left.
	if msg, failed := termuxapi.Failure(binSMSSend, res.Stdout); failed {
		return mcp.NewToolResultError(msg), nil
	}
	return core.JSONResult(sendResult{Sent: true, Recipients: nums, SimSlot: slotPtr})
}

// listArgs builds the termux-sms-list argument vector. Every value is either a
// validated enum (type) or an integer we formatted ourselves, so nothing here
// is attacker-controlled free text.
func listArgs(smsType string, limit, offset int) []string {
	return []string{"-t", smsType, "-l", strconv.Itoa(limit), "-o", strconv.Itoa(offset)}
}

// parseMessages decodes the termux-sms-list JSON array. Records are kept as
// generic maps so every field the API returns is preserved in the output. An
// empty body means no messages.
func parseMessages(stdout string) ([]map[string]any, error) {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return []map[string]any{}, nil
	}
	var msgs []map[string]any
	if err := json.Unmarshal([]byte(s), &msgs); err != nil {
		return nil, fmt.Errorf("could not parse termux-sms-list output as JSON: %w", err)
	}
	return msgs, nil
}

// filterMessages keeps messages matching every supplied criterion: `query` is a
// case-insensitive substring of the body, `number` a substring of the address
// (see senderMatcher).
func filterMessages(msgs []map[string]any, query, number string) []map[string]any {
	q := strings.ToLower(query)
	fromSender := senderMatcher(number)
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if query != "" && !strings.Contains(strings.ToLower(msgString(m, "body")), q) {
			continue
		}
		if number != "" && !fromSender(msgString(m, "number")) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// senderMatcher returns the test for one `number` argument. Phone numbers are
// compared with the formatting stripped from both sides. Banks and
// verification services send from a name instead ("BBVA", "INFO24"), and
// stripping one leaves few digits or none, which would match other people's
// numbers, so anything with a letter in it is compared as text, ignoring case.
func senderMatcher(number string) func(address string) bool {
	if strings.ContainsFunc(number, unicode.IsLetter) {
		want := strings.ToLower(number)
		return func(address string) bool { return strings.Contains(strings.ToLower(address), want) }
	}
	want := normalizeNumber(number)
	return func(address string) bool { return strings.Contains(normalizeNumber(address), want) }
}

func isLetterOrDigit(r rune) bool { return unicode.IsLetter(r) || (r >= '0' && r <= '9') }

// msgString reads a field from a decoded message as a string, tolerating the
// numeric or boolean types JSON may hand back.
func msgString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// normalizeNumber keeps only the digits of s and any "+", so numbers that differ
// only in formatting (spaces, dashes, dots, parentheses) compare equal.
func normalizeNumber(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+':
			b.WriteRune(r)
		default:
			// drop separators
		}
	}
	return b.String()
}

// clampLimit maps a non-positive limit to the tool's default and caps it at
// maxLimit.
func clampLimit(n, def int) int {
	if n <= 0 {
		return def
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

func clampOffset(n int) int {
	if n < 0 {
		return 0
	}
	if n > maxOffset {
		return maxOffset
	}
	return n
}
