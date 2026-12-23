package proc

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEnvironLeavesOutCredentials(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_x")
	t.Setenv("DROIDMCP_API_KEY", "k")
	t.Setenv("DROIDMCP_SMS_KEY", "k")
	t.Setenv("PROC_TEST_PLAIN", "a=b")
	env := Environ()
	for _, e := range env {
		for _, name := range []string{"GITHUB_TOKEN", "DROIDMCP_API_KEY", "DROIDMCP_SMS_KEY"} {
			if strings.HasPrefix(e, name+"=") {
				t.Errorf("%s is in the environment", name)
			}
		}
	}
	if !slices.Contains(env, "PROC_TEST_PLAIN=a=b") {
		t.Error("an ordinary variable is missing")
	}
}

func TestRunDoesNotPassCredentialsByDefault(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_x")
	t.Setenv("PROC_TEST_PLAIN", "visible")
	res := run(t, `printf '%s|%s' "$GITHUB_TOKEN" "$PROC_TEST_PLAIN"`, 10*time.Second)
	if res.Stdout != "|visible" {
		t.Fatalf("got %q", res.Stdout)
	}
}

func TestIsCodeVar(t *testing.T) {
	for _, name := range []string{
		"LD_PRELOAD", "ld_library_path", "DYLD_INSERT_LIBRARIES", "BASH_ENV", " BASH_ENV ",
		"ENV", "SHELLOPTS", "BASHOPTS", "PATH", "BASH_FUNC_ls%%",
	} {
		if !IsCodeVar(name) {
			t.Errorf("%q should be refused", name)
		}
	}
	for _, name := range []string{"HOME", "LANG", "MY_ENV", "PATHS", "ENVIRONMENT", "GOLD_X", ""} {
		if IsCodeVar(name) {
			t.Errorf("%q should be allowed", name)
		}
	}
}
