package proc

import (
	"os"
	"strings"

	"github.com/kahz12/droidmcp/internal/logger"
)

// Environ returns the server's environment without the variables whose names
// look like credentials (logger.IsSensitiveKey: DROIDMCP_*_KEY, GITHUB_TOKEN,
// …). Children get this rather than os.Environ because their output goes back
// to the calling model: one `echo "$GITHUB_TOKEN"` or `env` would hand over the
// values that read_env withholds.
func Environ() []string {
	all := os.Environ()
	kept := make([]string, 0, len(all))
	for _, e := range all {
		name, _, _ := strings.Cut(e, "=")
		if !logger.IsSensitiveKey(name) {
			kept = append(kept, e)
		}
	}
	return kept
}

// IsCodeVar reports whether an environment variable can make an otherwise
// harmless program run code of the caller's choosing, which would sidestep a
// command allowlist:
//
//   - LD_* and DYLD_* steer the dynamic linker.
//   - BASH_ENV and ENV name a file a shell reads at startup, and the shell
//     expands command substitutions in the value itself. Many allowlisted
//     commands are shell scripts; Termux's pkg is one.
//   - BASH_FUNC_* defines functions that bash imports and that take precedence
//     over the commands of the same name.
//   - SHELLOPTS and BASHOPTS change the options of any bash script; with xtrace
//     on, bash also expands the substitutions in PS4.
//   - PATH decides which binaries a script's own commands resolve to.
//
// The comparison ignores case and surrounding blanks. Only the canonical
// spelling has an effect, so the wider match refuses nothing useful.
func IsCodeVar(name string) bool {
	up := strings.ToUpper(strings.TrimSpace(name))
	for _, prefix := range []string{"LD_", "DYLD_", "BASH_FUNC_"} {
		if strings.HasPrefix(up, prefix) {
			return true
		}
	}
	switch up {
	case "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "PATH":
		return true
	}
	return false
}
