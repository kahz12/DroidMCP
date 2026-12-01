package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kahz12/droidmcp/internal/proc"
)

// Timeouts and byte caps for external media tools. Video work can be slow, so
// the default is generous; the ceiling still protects against a hung child.
const (
	defaultToolTimeout = 120 * time.Second
	maxToolTimeout     = 10 * time.Minute
	maxOutputBytes     = 1 << 20 // 1 MiB per stream

	// Env overrides for the external binaries, so operators can pin an exact
	// path instead of relying on PATH lookup.
	envFFmpeg   = "DROIDMCP_MEDIA_FFMPEG"
	envExiftool = "DROIDMCP_MEDIA_EXIFTOOL"

	installFFmpegHint   = "ffmpeg not found; install it with `pkg install ffmpeg` (or set DROIDMCP_MEDIA_FFMPEG to its path)"
	installExiftoolHint = "exiftool not found; install it with `pkg install exiftool` (or set DROIDMCP_MEDIA_EXIFTOOL to its path)"
)

// lookPath is overridable in tests so binary-presence checks can be simulated
// without the real tools installed.
var lookPath = exec.LookPath

// ffmpegBin returns the ffmpeg executable to invoke: the DROIDMCP_MEDIA_FFMPEG
// override when set, otherwise the bare name resolved via PATH.
func ffmpegBin() string {
	if v := strings.TrimSpace(os.Getenv(envFFmpeg)); v != "" {
		return v
	}
	return "ffmpeg"
}

// exiftoolBin mirrors ffmpegBin for the optional exiftool dependency.
func exiftoolBin() string {
	if v := strings.TrimSpace(os.Getenv(envExiftool)); v != "" {
		return v
	}
	return "exiftool"
}

// ensureTool returns a friendly, actionable error (hint) when bin is not
// resolvable, instead of the bare "no such file or directory" exec would give.
func ensureTool(bin, hint string) error {
	if _, err := lookPath(bin); err != nil {
		return errors.New(hint)
	}
	return nil
}

// runTool invokes an external binary with the given argv (no shell) under the
// per-call timeout: the default when not positive, capped at maxToolTimeout.
// Argv is passed verbatim, so there is no shell interpolation: callers are
// responsible for validating any dynamic tokens.
func runTool(ctx context.Context, bin string, args []string, timeout time.Duration) *proc.Result {
	if timeout <= 0 {
		timeout = defaultToolTimeout
	}
	if timeout > maxToolTimeout {
		timeout = maxToolTimeout
	}
	return proc.Run(ctx, proc.Options{Name: bin, Args: args, Timeout: timeout, MaxBytes: maxOutputBytes})
}
