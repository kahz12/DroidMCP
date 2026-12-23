package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// requireSh skips a test that starts real programs when the host has no
// /bin/sh. Every Android and Linux system the servers target has one.
func requireSh(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("/bin/sh not available: %v", err)
	}
}

func TestRunCommandCapturesStdoutStderr(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "echo out; echo err >&2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Stdout) != "out" {
		t.Errorf("stdout: %q", res.Stdout)
	}
	if strings.TrimSpace(res.Stderr) != "err" {
		t.Errorf("stderr: %q", res.Stderr)
	}
	if res.ExitCode != 0 {
		t.Errorf("exit_code: %d", res.ExitCode)
	}
	if res.TimedOut || res.Cancelled {
		t.Errorf("flags: timed_out=%v cancelled=%v", res.TimedOut, res.Cancelled)
	}
}

func TestRunCommandRejectsCodeEnvExtra(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	for _, key := range []string{
		"LD_PRELOAD", "LD_LIBRARY_PATH", "ld_preload", "DYLD_INSERT_LIBRARIES",
		"BASH_ENV", "ENV", "BASH_FUNC_ls%%", "SHELLOPTS", "BASHOPTS", "PATH",
	} {
		_, err := runCommand(context.Background(), execOptions{
			Command:  "/bin/sh",
			Args:     []string{"-c", "true"},
			EnvExtra: map[string]string{key: "/tmp/evil.so"},
		})
		if err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("env key %q should be rejected, got err=%v", key, err)
		}
	}
}

func TestRunCommandAllowsBenignEnvExtra(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	res, err := runCommand(context.Background(), execOptions{
		Command:  "/bin/sh",
		Args:     []string{"-c", "printf %s \"$MY_VAR\""},
		EnvExtra: map[string]string{"MY_VAR": "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "ok" {
		t.Errorf("benign env_extra should propagate, got %q", res.Stdout)
	}
}

func TestRunCommandWithholdsServerCredentials(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("DROIDMCP_TERMUX_KEY", "key_secret")

	for _, extra := range []map[string]string{nil, {"MY_VAR": "ok"}} {
		res, err := runCommand(context.Background(), execOptions{
			Command:  "/bin/sh",
			Args:     []string{"-c", "env"},
			EnvExtra: extra,
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Stdout, "secret") {
			t.Errorf("env_extra %v: the child sees the server's credentials", extra)
		}
	}
}

func TestRunCommandTrustedSkipsEnvExtraCheck(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	// Trusted internal callers (the termux-* wrappers) are not caller-driven, so
	// the linker-env guard does not apply to them.
	_, err := runCommand(context.Background(), execOptions{
		Command:  "/bin/sh",
		Args:     []string{"-c", "true"},
		EnvExtra: map[string]string{"LD_PRELOAD": "/tmp/x.so"},
		Trusted:  true,
	})
	if err != nil {
		t.Errorf("trusted call should not be blocked by env guard, got %v", err)
	}
}

func TestCheckEnvExtra(t *testing.T) {
	if err := checkEnvExtra(map[string]string{"HOME": "/x", "FOO": "bar"}); err != nil {
		t.Errorf("benign env should pass: %v", err)
	}
	if err := checkEnvExtra(map[string]string{"LD_AUDIT": "x"}); err == nil {
		t.Error("LD_AUDIT should be rejected")
	}
	for _, key := range []string{"BASH_ENV=x", "=", ""} {
		if err := checkEnvExtra(map[string]string{key: "y"}); err == nil {
			t.Errorf("key %q should be rejected", key)
		}
	}
	if err := checkEnvExtra(nil); err != nil {
		t.Errorf("nil env should pass: %v", err)
	}
}

func TestRunCommandPropagatesNonZeroExit(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "exit 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 {
		t.Errorf("expected exit_code 7, got %d", res.ExitCode)
	}
}

func TestRunCommandTimeout(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	start := time.Now()
	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "sleep 30"},
		Timeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Errorf("expected timed_out=true, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("kill-on-timeout took too long: %v", elapsed)
	}
}

func TestRunCommandPanicButtonOnCancel(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	res, err := runCommand(ctx, execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "sleep 30"},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Cancelled {
		t.Errorf("expected cancelled=true, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("SIGTERM-on-cancel did not kill child quickly: %v", elapsed)
	}
}

func TestRunCommandAppliesCwd(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	dir := t.TempDir()

	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "pwd"},
		Cwd:     dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The shell may print the directory with its symlinks resolved (on macOS the
	// temp directory sits behind one), so the same last component is enough.
	got := strings.TrimSpace(res.Stdout)
	if !strings.HasPrefix(got, filepath.Clean(dir)) && !strings.HasSuffix(got, filepath.Base(dir)) {
		t.Errorf("expected pwd to match cwd %q, got %q", dir, got)
	}
}

func TestRunCommandRejectsBadCwd(t *testing.T) {
	t.Setenv(allowlistEnv, allowAll)
	_, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "true"},
		Cwd:     "/nonexistent/definitely/not-here",
	})
	if err == nil {
		t.Fatal("expected error for missing cwd")
	}
}

func TestRunCommandPassesEnvExtra(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)

	res, err := runCommand(context.Background(), execOptions{
		Command:  "/bin/sh",
		Args:     []string{"-c", "echo $DROIDMCP_TEST_VAR"},
		EnvExtra: map[string]string{"DROIDMCP_TEST_VAR": "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Stdout) != "hello" {
		t.Errorf("env_extra not applied: %q", res.Stdout)
	}
}

func TestRunCommandAllowlistBlocks(t *testing.T) {
	t.Setenv(allowlistEnv, "ls,echo")
	_, err := runCommand(context.Background(), execOptions{
		Command: "rm",
		Args:    []string{"-rf", "/"},
	})
	if err == nil {
		t.Fatal("expected allowlist block")
	}
	if !strings.Contains(err.Error(), allowlistEnv) {
		t.Errorf("error should mention %s, got %v", allowlistEnv, err)
	}
}

// A path is allowed when its name is listed and it is the binary that name
// resolves to in the server's PATH, so callers can pass either "sh" or its
// full path.
func TestRunCommandAllowlistAcceptsResolvedPath(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not in PATH")
	}
	t.Setenv(allowlistEnv, "sh")
	res, err := runCommand(context.Background(), execOptions{
		Command: sh,
		Args:    []string{"-c", "echo ok"},
	})
	if err != nil {
		t.Fatalf("expected %s to be allowed through the sh entry, got %v", sh, err)
	}
	if strings.TrimSpace(res.Stdout) != "ok" {
		t.Errorf("stdout: %q", res.Stdout)
	}
}

// Another file that happens to share an allowlisted name is a different
// program, and so is a relative path.
func TestAllowlistRefusesOtherFilesWithAListedName(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not in PATH")
	}
	t.Setenv(allowlistEnv, "ls,sh")
	impostor := filepath.Join(t.TempDir(), "ls")
	data, err := os.ReadFile(sh)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(impostor, data, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{impostor, "./ls", "bin/sh"} {
		if err := allowlistCheck(cmd); err == nil {
			t.Errorf("%q was allowed", cmd)
		}
	}
}

func TestAllowlistAbsoluteEntryMatchesExactly(t *testing.T) {
	t.Setenv(allowlistEnv, "/opt/tools//bin/tool")
	if err := allowlistCheck("/opt/tools/bin/tool"); err != nil {
		t.Errorf("listed path refused: %v", err)
	}
	if err := allowlistCheck("/opt/other/bin/tool"); err == nil {
		t.Error("a different path with the listed name was allowed")
	}
	if err := allowlistCheck("tool"); err == nil {
		t.Error("a bare name was allowed by an absolute entry")
	}
}

func TestAllowlistStarPermitsEverything(t *testing.T) {
	t.Setenv(allowlistEnv, " * ")
	if err := allowlistCheck("anything-at-all"); err != nil {
		t.Fatalf("expected %q to permit everything, got %v", allowAll, err)
	}
}

// An unset or empty allowlist permits nothing: allow-all has to be asked for.
func TestAllowlistEmptyPermitsNothing(t *testing.T) {
	for _, raw := range []string{"", "  ", ",,"} {
		t.Setenv(allowlistEnv, raw)
		if err := allowlistCheck("ls"); err == nil {
			t.Errorf("allowlist %q should not permit ls", raw)
		}
	}
}

func TestCheckAllowlistConfig(t *testing.T) {
	cases := []struct {
		raw          string
		unrestricted bool
		wantErr      string
	}{
		{"", false, "is not set"},
		{" , ", false, "is not set"},
		{"ls,git", false, ""},
		{"*", true, ""},
		{" * ", true, ""},
		{"*,ls", false, "only entry"},
		{"/usr/bin/ls,git", false, ""},
		{"ls,bin/tool", false, "absolute path"},
	}
	for _, c := range cases {
		unrestricted, err := checkAllowlistConfig(c.raw)
		if c.wantErr == "" {
			if err != nil || unrestricted != c.unrestricted {
				t.Errorf("%q: got (%v, %v), want (%v, nil)", c.raw, unrestricted, err, c.unrestricted)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%q: got %v, want an error containing %q", c.raw, err, c.wantErr)
		}
	}
	// The startup error tells the operator every way out.
	_, err := checkAllowlistConfig("")
	for _, hint := range []string{allowlistEnv, `"*"`, "DROIDMCP_TERMUX_DISABLED_TOOLS=run_command"} {
		if !strings.Contains(err.Error(), hint) {
			t.Errorf("startup error should mention %s: %v", hint, err)
		}
	}
}

func TestRunCommandTrustedBypassesAllowlist(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, "ls")
	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "echo bypass"},
		Trusted: true,
	})
	if err != nil {
		t.Fatalf("Trusted should bypass allowlist, got %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "bypass" {
		t.Errorf("stdout: %q", res.Stdout)
	}
}

func TestRunCommandRejectsEmptyCommand(t *testing.T) {
	_, err := runCommand(context.Background(), execOptions{Command: "   "})
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("expected empty-command error, got %v", err)
	}
}

func TestRunCommandUnknownBinary(t *testing.T) {
	t.Setenv(allowlistEnv, allowAll)
	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/this-binary-does-not-exist-droidmcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != -1 {
		t.Errorf("expected exit_code -1 for missing binary, got %d", res.ExitCode)
	}
	if res.Stderr == "" {
		t.Errorf("expected error text in stderr, got empty")
	}
}

func TestParseAllowlistTrimsAndDedupes(t *testing.T) {
	got := parseAllowlist("a, b ,a,, c")
	want := []string{"a", "b", "c"}
	for _, w := range want {
		if _, ok := got[w]; !ok {
			t.Errorf("missing %q in %v", w, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("expected 3 entries, got %d (%v)", len(got), got)
	}
}

func TestRunCommandTruncatesLargeOutput(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	// Print ~16 KiB of "x" with a 1 KiB cap.
	res, err := runCommand(context.Background(), execOptions{
		Command:  "/bin/sh",
		Args:     []string{"-c", "yes x | head -c 16384"},
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Error("expected truncated=true")
	}
	if int64(len(res.Stdout)) != 1024 {
		t.Errorf("expected stdout capped at 1024, got %d", len(res.Stdout))
	}
}

// A program that ends with a non-zero status did run, so the status comes back
// in the result and not as an error.
func TestExitErrorIsExecExitError(t *testing.T) {
	requireSh(t)
	t.Setenv(allowlistEnv, allowAll)
	res, err := runCommand(context.Background(), execOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "exit 3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 {
		t.Errorf("unexpected exit code: %d", res.ExitCode)
	}
	if !errors.Is(context.Background().Err(), nil) && context.Background().Err() != nil {
		t.Error("background ctx should not be done")
	}
}
