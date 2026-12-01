package main

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"time"

	"github.com/kahz12/droidmcp/internal/proc"
	"github.com/kahz12/droidmcp/internal/termuxapi"
)

const (
	defaultExecTimeout = 15 * time.Second
	maxOutputBytes     = 1 << 20 // 1 MiB per stream

	binClipboardGet = "termux-clipboard-get"
	binClipboardSet = "termux-clipboard-set"
)

// lookPath is overridable in tests.
var lookPath = exec.LookPath

// ensureBinaries fails with an actionable hint when a termux-api wrapper is
// not installed.
func ensureBinaries(names ...string) error {
	return termuxapi.Ensure(lookPath, names...)
}

// runClipboardCmd runs a termux-clipboard-* command. A non-nil stdin (even
// empty: that is how clear_clipboard empties the clipboard) is written to the
// child's standard input. RawStdout in the result keeps the clipboard bytes
// intact so binary content can be returned as base64.
func runClipboardCmd(ctx context.Context, name string, args []string, stdin []byte) *proc.Result {
	var in io.Reader
	if stdin != nil {
		in = bytes.NewReader(stdin)
	}
	return proc.Run(ctx, proc.Options{Name: name, Args: args, Stdin: in, Timeout: defaultExecTimeout, MaxBytes: maxOutputBytes})
}
