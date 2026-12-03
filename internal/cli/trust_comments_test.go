package cli

import (
	"strings"
	"testing"
)

// L20: dev-trust check fails closed on a project file of a language with no
// known comment syntax and reads it once its syntax is declared.
func TestTrustCheckFailsClosedOnUnknownCommentSyntaxUntilDeclared(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "src/a.xyz", "x = 1 // why\n")
	writeProjectFile(t, root, "main.go", "package main\n\nfunc main() {\n\t// why\n}\n")

	violations := checkJSONViolations(t, root)

	unknown := violationOf(t, violations, "comment-syntax-unknown")
	message, _ := unknown["message"].(string)
	if unknown["path"] != "src/a.xyz" || unknown["next"] != "dev-trust check --cwd "+root || !strings.Contains(message, `comment_syntax: {".xyz": {line: ["//"], block: [["/*", "*/"]]}}`) {
		t.Fatalf("violation = %v; want src/a.xyz naming the comment_syntax fix and the recheck", unknown)
	}
	if comment := violationOf(t, violations, "no-code-comments"); comment["path"] != "main.go" {
		t.Fatalf("no-code-comments = %v; want main.go", comment)
	}

	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  comment_syntax: {\".xyz\": {line: [\"//\"]}}\n")
	writeProjectFile(t, root, "main.go", "package main\n\nfunc main() {}\n")

	violations = checkJSONViolations(t, root)

	for _, v := range violations {
		if v["rule"] == "comment-syntax-unknown" {
			t.Fatalf("declared syntax still unknown: %v", v)
		}
	}
	if comment := violationOf(t, violations, "no-code-comments"); comment["path"] != "src/a.xyz" || comment["line"] != float64(1) {
		t.Fatalf("no-code-comments = %v; want src/a.xyz line 1 read with the declared syntax", comment)
	}
}
