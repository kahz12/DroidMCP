// Package proc runs the external programs the servers wrap (the termux-*
// Termux:API scripts, pkg, ffmpeg, tracepath, run_command's allowlisted
// programs) with the same safeguards everywhere: a per-call timeout, stdout and
// stderr captured separately into capped buffers, and a shutdown sequence that
// actually ends the call on time.
//
// That sequence matters because the Termux:API scripts do not exec their
// helper: termux-clipboard-get and friends start $PREFIX/libexec/termux-api as
// a child, which inherits stdout. Killing only the script leaves the helper
// holding the pipe, and Wait blocks until it exits — minutes, or never, when
// Termux:API is waiting on a permission. So every child gets its own process
// group, a timeout or cancellation sends SIGTERM to the whole group, and
// WaitDelay stops waiting for the pipes two seconds later.
package proc

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// waitDelay is how long Run keeps waiting for the child's pipes after the
// timeout or cancellation, before closing them and returning.
const waitDelay = 2 * time.Second

// Options describes one run.
type Options struct {
	Name string
	Args []string
	// Dir is the working directory; empty means the server's.
	Dir string
	// Env is the child's environment; nil means Environ(), the server's without
	// its credentials.
	Env []string
	// Stdin feeds the child's standard input; nil means none.
	Stdin io.Reader
	// Timeout bounds the run. It must be positive.
	Timeout time.Duration
	// MaxBytes caps what is kept of each of stdout and stderr.
	MaxBytes int64
}

// Result is the outcome of a run. Stdout and Stderr are valid UTF-8 (invalid
// bytes become U+FFFD) so they can go into JSON as they are; RawStdout keeps
// the bytes as the program wrote them, for callers that parse machine output
// or must return binary content intact.
type Result struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	RawStdout  []byte `json:"-"`
}

// Failed reports whether the run did not complete with exit status 0.
func (r *Result) Failed() bool {
	return r.ExitCode != 0 || r.TimedOut || r.Cancelled
}

// Run starts the program and waits for it, or for the timeout or ctx to end
// it. A program that cannot be started is a Result with ExitCode -1 and the
// reason in Stderr, so every outcome reaches the caller the same way.
func Run(ctx context.Context, o Options) *Result {
	cctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, o.Name, o.Args...)
	cmd.Dir = o.Dir
	cmd.Env = o.Env
	if cmd.Env == nil {
		cmd.Env = Environ()
	}
	cmd.Stdin = o.Stdin
	stdout := NewCappedBuffer(o.MaxBytes)
	stderr := NewCappedBuffer(o.MaxBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = waitDelay

	start := time.Now()
	waitErr := cmd.Run()
	raw := stdout.Bytes()
	res := &Result{
		DurationMs: time.Since(start).Milliseconds(),
		Stdout:     SafeUTF8(raw),
		Stderr:     SafeUTF8(stderr.Bytes()),
		Truncated:  stdout.Truncated() || stderr.Truncated(),
		RawStdout:  raw,
	}
	// Both the timeout and the caller going away end cctx. Only the caller's own
	// context tells them apart: it is still live when the run just timed out.
	if errors.Is(cctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		res.TimedOut = true
	} else if ctx.Err() != nil {
		res.Cancelled = true
	}
	if waitErr != nil {
		var ee *exec.ExitError
		switch {
		case errors.As(waitErr, &ee):
			res.ExitCode = ee.ExitCode()
		case errors.Is(waitErr, exec.ErrWaitDelay):
			// The program itself ended with status 0, before any timeout. Something
			// it left running, such as a daemon, still held its output, and Wait
			// gave up on that after WaitDelay.
			res.ExitCode = cmd.ProcessState.ExitCode()
			res.TimedOut, res.Cancelled = false, false
		default:
			res.ExitCode = -1
			if res.Stderr != "" {
				res.Stderr += "\n"
			}
			res.Stderr += waitErr.Error()
		}
	}
	return res
}

// CappedBuffer is an io.Writer that keeps at most max bytes and records that
// more were written, so a runaway child cannot exhaust memory. It is safe for
// concurrent writers (a shell pipeline writes from several goroutines).
type CappedBuffer struct {
	mu        sync.Mutex
	buf       []byte
	max       int64
	truncated bool
}

// NewCappedBuffer returns a buffer that keeps at most max bytes.
func NewCappedBuffer(max int64) *CappedBuffer {
	return &CappedBuffer{max: max}
}

// Write keeps what still fits and always reports the whole of p as written, so
// the child never sees a short write.
func (c *CappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	remaining := c.max - int64(len(c.buf))
	if remaining <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		c.buf = append(c.buf, p[:remaining]...)
		c.truncated = true
		return len(p), nil
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

// Bytes returns a copy of what was kept.
func (c *CappedBuffer) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf...)
}

// Truncated reports whether anything was dropped.
func (c *CappedBuffer) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

// SafeUTF8 returns b as a string, with every invalid byte replaced by U+FFFD,
// so it is safe to embed in JSON.
func SafeUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b))
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			sb.WriteRune(utf8.RuneError)
			i++
			continue
		}
		sb.WriteRune(r)
		i += size
	}
	return sb.String()
}
