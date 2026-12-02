package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kahz12/droidmcp/internal/proc"
)

// execOptions carries everything runCommand needs. Trusted=true skips the
// allowlist (used by the dedicated termux-* tool wrappers; the operator
// already opted into those by registering this server).
type execOptions struct {
	Command  string
	Args     []string
	Cwd      string
	EnvExtra map[string]string
	Stdin    string
	Timeout  time.Duration
	MaxBytes int64
	Trusted  bool
}

// execResult is the JSON wire format every tool returns: the command and its
// arguments, then the run (stdout and stderr kept separate so callers can grep
// one without the other).
type execResult struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	*proc.Result
}

const (
	defaultExecTimeout = 30 * time.Second
	maxExecTimeout     = 5 * time.Minute
	defaultMaxBytes    = 1 << 20 // 1 MiB per stream
	allowlistEnv       = "DROIDMCP_TERMUX_ALLOWLIST"
)

// runCommand is the single execution path used by every handler in this
// server. It enforces the allowlist (unless opts.Trusted), checks the working
// directory, and runs the program through proc.Run: per-call timeout, capped
// stdout/stderr, and SIGTERM to the child's process group on timeout or
// cancellation. The error return is for a call refused before anything ran.
func runCommand(ctx context.Context, opts execOptions) (*execResult, error) {
	if strings.TrimSpace(opts.Command) == "" {
		return nil, errors.New("command is empty")
	}
	if !opts.Trusted {
		if err := allowlistCheck(opts.Command); err != nil {
			return nil, err
		}
		// A caller-supplied dynamic-linker override (LD_PRELOAD, LD_LIBRARY_PATH,
		// …) could turn an allowlisted, benign binary into arbitrary code
		// execution, so refuse those keys in env_extra. Operators that genuinely
		// need them can set them in the server's own environment, which the
		// child still inherits.
		if err := checkEnvExtra(opts.EnvExtra); err != nil {
			return nil, err
		}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultExecTimeout
	}
	if opts.Timeout > maxExecTimeout {
		opts.Timeout = maxExecTimeout
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.Cwd != "" {
		info, err := os.Stat(opts.Cwd)
		if err != nil {
			return nil, fmt.Errorf("cwd %q: %w", opts.Cwd, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("cwd %q is not a directory", opts.Cwd)
		}
	}
	var env []string
	if len(opts.EnvExtra) > 0 {
		env = os.Environ()
		for k, v := range opts.EnvExtra {
			env = append(env, k+"="+v)
		}
	}
	var stdin io.Reader
	if opts.Stdin != "" {
		stdin = strings.NewReader(opts.Stdin)
	}
	res := proc.Run(ctx, proc.Options{
		Name:     opts.Command,
		Args:     opts.Args,
		Dir:      opts.Cwd,
		Env:      env,
		Stdin:    stdin,
		Timeout:  opts.Timeout,
		MaxBytes: opts.MaxBytes,
	})
	return &execResult{Command: opts.Command, Args: opts.Args, Result: res}, nil
}

// allowAll is the DROIDMCP_TERMUX_ALLOWLIST value that explicitly lets
// run_command start any program.
const allowAll = "*"

// checkAllowlistConfig validates DROIDMCP_TERMUX_ALLOWLIST at startup and
// reports whether it opts into an unrestricted run_command. There is no
// allow-all default: the variable must list commands, or be exactly "*". An
// entry is a command name or an absolute path; a relative path such as
// "bin/tool" would name a different file in every cwd a caller picks, so it is
// refused.
func checkAllowlistConfig(raw string) (unrestricted bool, err error) {
	entries := parseAllowlist(raw)
	if len(entries) == 0 {
		return false, fmt.Errorf("%s is not set: list the commands run_command may start (e.g. \"ls,cat,git\"), set it to %q to allow any command, or disable run_command with DROIDMCP_TERMUX_DISABLED_TOOLS=run_command", allowlistEnv, allowAll)
	}
	if _, ok := entries[allowAll]; ok {
		if len(entries) > 1 {
			return false, fmt.Errorf("%s: %q allows every command, so it must be the only entry", allowlistEnv, allowAll)
		}
		return true, nil
	}
	for entry := range entries {
		if strings.Contains(entry, "/") && !filepath.IsAbs(entry) {
			return false, fmt.Errorf("%s entry %q must be a command name or an absolute path", allowlistEnv, entry)
		}
	}
	return false, nil
}

// allowlistCheck returns nil if the command is permitted under
// DROIDMCP_TERMUX_ALLOWLIST, or the list is "*". A command name must be listed
// as such; exec then resolves it through the server's PATH. A path must be
// absolute and is permitted when it is listed itself, or when its name is
// listed and it is the very file that name resolves to in the server's PATH
// ("/data/data/com.termux/files/usr/bin/ls" for "ls"): another file that
// happens to be called ls is a different program. An empty list permits
// nothing; main refuses to start that way while run_command is enabled, and
// the check stays closed regardless.
func allowlistCheck(command string) error {
	allowed := parseAllowlist(os.Getenv(allowlistEnv))
	if _, ok := allowed[allowAll]; ok {
		return nil
	}
	refused := fmt.Errorf("command %q not in %s", command, allowlistEnv)
	if !strings.Contains(command, "/") {
		if _, ok := allowed[command]; ok {
			return nil
		}
		return refused
	}
	if !filepath.IsAbs(command) {
		return fmt.Errorf("command %q: give a command name or an absolute path; a relative path is not checked against %s", command, allowlistEnv)
	}
	path := filepath.Clean(command)
	if _, ok := allowed[path]; ok {
		return nil
	}
	name := filepath.Base(path)
	if _, ok := allowed[name]; !ok {
		return refused
	}
	resolved, err := exec.LookPath(name)
	if err != nil || !sameFile(resolved, path) {
		return fmt.Errorf("command %q is not the %q that %s allows (that one is %s in the server's PATH)", command, name, allowlistEnv, describePath(resolved, err))
	}
	return nil
}

// sameFile reports whether a and b name the same existing file, following
// symlinks: in Termux, ls, uname and the other coreutils programs are links to
// one coreutils binary, and a path may also go through a linked directory.
func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// describePath names where an allowlisted command resolves, for the refusal
// message.
func describePath(resolved string, err error) string {
	if err != nil {
		return "not found"
	}
	return resolved
}

// dangerousEnvPrefixes name environment variables that steer the dynamic
// linker (LD_PRELOAD, LD_LIBRARY_PATH, LD_AUDIT, bionic's LD_CONFIG_FILE, and
// the DYLD_* family). Allowing an untrusted caller to set them would let an
// allowlisted binary load and run arbitrary code, so they are rejected in
// caller-supplied env_extra.
var dangerousEnvPrefixes = []string{"LD_", "DYLD_"}

// checkEnvExtra rejects any env_extra key that matches a dynamic-linker prefix.
// Comparison is case-insensitive so a differently-cased key cannot slip a
// linker override through (the linker itself only honours the canonical case,
// but refusing is harmless and defensive).
func checkEnvExtra(env map[string]string) error {
	for k := range env {
		up := strings.ToUpper(strings.TrimSpace(k))
		for _, p := range dangerousEnvPrefixes {
			if strings.HasPrefix(up, p) {
				return fmt.Errorf("environment variable %q is not allowed: dynamic-linker overrides can bypass the command allowlist", k)
			}
		}
	}
	return nil
}

// parseAllowlist splits DROIDMCP_TERMUX_ALLOWLIST into its entries, trimmed,
// with absolute paths cleaned so "/usr//bin/ls" matches "/usr/bin/ls".
func parseAllowlist(raw string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) {
			p = filepath.Clean(p)
		}
		out[p] = struct{}{}
	}
	return out
}
