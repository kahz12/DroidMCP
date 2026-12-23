// Package phone holds the policy shared by every server that hands messages to
// termux-sms-send (mcp-sms, and mcp-termux's termux_sms_send): recipient
// validation, the message body limits and the default send rate limit, so both
// enforce the same rules, tested in one place.
package phone

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kahz12/droidmcp/internal/config"
)

// SendLimit is the built-in rate limit on the tools that send SMS. Messages are
// billable and cannot be recalled, so a runaway or prompt-injected agent is
// capped even when the operator configured nothing;
// DROIDMCP_<SERVER>_RATE_LIMITS overrides it or switches it off. It counts
// calls, and MaxRecipients bounds what each call can send.
var SendLimit = config.RateLimit{Calls: 10, Per: time.Hour}

// MaxRecipients bounds the recipients of one call. Every recipient is a
// separate billed message, so without a cap a single call could send hundreds
// while counting once against SendLimit.
const MaxRecipients = 10

// numberRe accepts a bare phone number: an optional leading + and at least
// three digits, nothing else. Rejecting spaces and punctuation keeps a
// recipient from being split by termux-sms-send's unquoted expansion and blocks
// any attempt to smuggle option-like tokens into the recipient list.
var numberRe = regexp.MustCompile(`^\+?[0-9]{3,}$`)

// ParseRecipients splits a comma-separated recipient string, validates each as
// a phone number, and returns the cleaned comma-joined form plus the slice. A
// number listed twice is kept once, and more than MaxRecipients are refused.
func ParseRecipients(raw string) (string, []string, error) {
	var nums []string
	for _, p := range strings.Split(raw, ",") {
		n := strings.TrimSpace(p)
		if n == "" {
			continue
		}
		if !numberRe.MatchString(n) {
			return "", nil, fmt.Errorf("invalid recipient number %q: expected digits with an optional leading +, comma-separated", n)
		}
		if !slices.Contains(nums, n) {
			nums = append(nums, n)
		}
		if len(nums) > MaxRecipients {
			return "", nil, fmt.Errorf("too many recipients: at most %d per call", MaxRecipients)
		}
	}
	if len(nums) == 0 {
		return "", nil, errors.New("`number` must contain at least one recipient")
	}
	return strings.Join(nums, ","), nums, nil
}

// MaxBodyRunes bounds a message body. 4000 characters is already dozens of SMS
// segments, each billed separately; nothing a tool call legitimately sends
// comes close.
const MaxBodyRunes = 4000

// CheckBody rejects a blank message body and one longer than MaxBodyRunes.
func CheckBody(body string) error {
	if strings.TrimSpace(body) == "" {
		return errors.New("`text` is required and must not be empty")
	}
	if n := utf8.RuneCountInString(body); n > MaxBodyRunes {
		return fmt.Errorf("`text` is too long: %d characters, max %d", n, MaxBodyRunes)
	}
	return nil
}
