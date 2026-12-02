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
