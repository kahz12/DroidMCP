package proc

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func requireSh(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
}

func run(t *testing.T, script string, timeout time.Duration) *Result {
	t.Helper()
	requireSh(t)
	return Run(context.Background(), Options{
		Name: "sh", Args: []string{"-c", script}, Timeout: timeout, MaxBytes: 1 << 20,
	})
}

func TestRunCapturesStreamsAndExitCode(t *testing.T) {
	res := run(t, "printf out; printf err >&2; exit 3", 10*time.Second)
	if res.Stdout != "out" || res.Stderr != "err" || res.ExitCode != 3 || !res.Failed() {
		t.Fatalf("got %+v", res)
	}
	if string(res.RawStdout) != "out" {
		t.Errorf("RawStdout = %q", res.RawStdout)
	}
}

func TestRunStdin(t *testing.T) {
	requireSh(t)
	res := Run(context.Background(), Options{
		Name: "sh", Args: []string{"-c", "cat"}, Stdin: strings.NewReader("hola"),
		Timeout: 10 * time.Second, MaxBytes: 1 << 20,
	})
	if res.Stdout != "hola" || res.Failed() {
		t.Fatalf("got %+v", res)
	}
}

func TestRunTimeout(t *testing.T) {
	start := time.Now()
	res := run(t, "sleep 30", time.Second)
	if !res.TimedOut || res.Cancelled || !res.Failed() {
		t.Fatalf("got %+v, want a timed-out run", res)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("timeout not enforced: %s", elapsed)
	}
}

// A child that leaves a background process holding stdout, as the Termux:API
// scripts do with their termux-api helper, must not hold the call past its
// timeout.
func TestRunTimeoutWithOrphanHoldingStdout(t *testing.T) {
	start := time.Now()
	res := run(t, "printf hola; sleep 30 & exit 0", time.Second)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("a background child held the call for %s", elapsed)
	}
	if res.Stdout != "hola" {
		t.Errorf("stdout = %q", res.Stdout)
	}
}

// A program that starts a daemon and ends well has succeeded, although the
// daemon still holds its stdout.
func TestRunSucceedsWithADaemonLeftRunning(t *testing.T) {
	for name, tc := range map[string]struct {
		script  string
		timeout time.Duration
		code    int
	}{
		"ends well":                      {"printf hola; sleep 20 & exit 0", time.Minute, 0},
		"timeout passes while it drains": {"printf hola; sleep 20 & exit 0", 500 * time.Millisecond, 0},
		"ends with an error":             {"printf hola; sleep 20 & exit 4", time.Minute, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			res := run(t, tc.script, tc.timeout)
			if res.ExitCode != tc.code || res.TimedOut || res.Stdout != "hola" || res.Stderr != "" {
				t.Errorf("got %+v, want exit code %d", res, tc.code)
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("the daemon held the call for %s", elapsed)
			}
		})
	}
}

// Timeout or cancellation reaches the whole process group, so helpers the
// child started are stopped too.
func TestRunStopsTheProcessGroup(t *testing.T) {
	marker := t.TempDir() + "/alive"
	res := run(t, "(sleep 3; touch "+marker+") & wait", 500*time.Millisecond)
	if !res.TimedOut {
		t.Fatalf("got %+v", res)
	}
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a helper in the child's process group survived the timeout")
	}
}

func TestRunCancelled(t *testing.T) {
	requireSh(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	res := Run(ctx, Options{Name: "sh", Args: []string{"-c", "sleep 30"}, Timeout: time.Minute, MaxBytes: 1024})
	if !res.Cancelled || res.TimedOut {
		t.Fatalf("got %+v, want a cancelled run", res)
	}
}

func TestRunMissingProgram(t *testing.T) {
	res := Run(context.Background(), Options{Name: "/nonexistent/droidmcp-proc-test", Timeout: time.Second, MaxBytes: 1024})
	if res.ExitCode != -1 || res.Stderr == "" {
		t.Fatalf("got %+v, want exit -1 with the reason in stderr", res)
	}
}

func TestRunCapsOutput(t *testing.T) {
	requireSh(t)
	res := Run(context.Background(), Options{
		Name: "sh", Args: []string{"-c", "printf 123456"}, Timeout: 10 * time.Second, MaxBytes: 4,
	})
	if res.Stdout != "1234" || !res.Truncated {
		t.Fatalf("got %+v", res)
	}
}

func TestCappedBuffer(t *testing.T) {
	c := NewCappedBuffer(4)
	if n, _ := c.Write([]byte("abcdef")); n != 6 {
		t.Errorf("Write should report every byte as accepted, got %d", n)
	}
	if string(c.Bytes()) != "abcd" || !c.Truncated() {
		t.Errorf("got %q truncated=%v", c.Bytes(), c.Truncated())
	}
	if NewCappedBuffer(10).Truncated() {
		t.Error("an untouched buffer reports truncation")
	}
}

func TestSafeUTF8(t *testing.T) {
	if got := SafeUTF8([]byte("hola")); got != "hola" {
		t.Errorf("valid input changed: %q", got)
	}
	if got := SafeUTF8([]byte{'h', 0xff, 0xfe, 'i'}); got != "h��i" {
		t.Errorf("got %q, want one replacement per invalid byte", got)
	}
}
