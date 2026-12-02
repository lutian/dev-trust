package cli

import (
	"strings"
	"testing"
)

func TestRunTrustCheckBlocksCommittedCredentials(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, ".env", "API_KEY=1\n")
	writeProjectFile(t, root, "web/config.ts", "export const key = '"+"AKIA"+"ABCDEFGHIJKLMNOP"+"'\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "credential-file") || !strings.Contains(out, "secret") || strings.Contains(out, "ABCDEFGHIJKLMNOP") {
		t.Fatalf("secrets not blocked or leaked: %v\n%s", err, out)
	}
}
