package cli

import (
	"os/exec"
	"regexp"
	"strings"
)

// maxStopHookPayloadBytes bounds the hook payload read from stdin.
const maxStopHookPayloadBytes = 1 << 20

// stopHookSessionIDPattern is the session id shape a hook state file may be
// named after.
var stopHookSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func gitShowTopLevel(path string) (string, error) {
	output, err := exec.Command("git", "-C", path, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

// trustShellPlainPattern is a word the shell reads literally without quotes.
var trustShellPlainPattern = regexp.MustCompile(`^[A-Za-z0-9._/:@%+=,-]+$`)

// shellWord quotes value for a command line a person or agent copies: plain
// words stay bare, anything else goes in double quotes with the characters
// the shell expands there escaped.
func shellWord(value string) string {
	if trustShellPlainPattern.MatchString(value) {
		return value
	}
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(value)
	return `"` + escaped + `"`
}

// shellWords joins values with shellWord.
func shellWords(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = shellWord(value)
	}
	return strings.Join(quoted, " ")
}
