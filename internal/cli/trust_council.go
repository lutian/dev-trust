package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/council"
	"github.com/lutian/dev-trust/internal/trust"
)

const councilUsage = "usage: dev-trust council <on|off|status|run> --cwd <project-root> [--spec <file>] [--feature <name>] [--base-ref <ref>] | dev-trust council pr <github-pr-url> [--spec FILE] [--comment]"

const councilReviewHelp = `Four specialists (security, performance, architecture, business) and a judge
review the supplied evidence, including when business criteria are missing.
needs_review means insufficient evidence, not approval; blocked means confirmed
blocking problems. Both exit 1 and prevent the enabled local PR gate from creating
a PR. Reports disclose coverage, limitations and available findings; Council does
not run tests or invent test results or scores. --comment explicitly publishes one
informational report to the same PR, including non-approval; without it no comment
is posted. See README for evidence limits and provider/data policy.`

type councilState struct {
	Enabled bool `json:"enabled"`
}

func councilStatePath(root string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "dev-trust", "council", fmt.Sprintf("%x.json", sha256.Sum256([]byte(root)))), nil
}

// Only our canonical, complete encoding is accepted: missing, extra, repeated or
// ambiguous fields cannot turn an enabled gate into a disabled one.
func loadCouncilState(root string) (councilState, error) {
	p, err := councilStatePath(root)
	if err != nil {
		return councilState{}, err
	}
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return councilState{}, nil
	}
	if err != nil {
		return councilState{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return councilState{}, fmt.Errorf("council: malformed local settings")
	}
	f, err := os.Open(p)
	if err != nil {
		return councilState{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return councilState{}, err
	}
	var s councilState
	if len(b) > 65536 || json.Unmarshal(b, &s) != nil {
		return s, fmt.Errorf("council: malformed local settings")
	}
	canonical, _ := json.Marshal(s)
	if !bytes.Equal(b, canonical) {
		// Accept only the old canonical shape, without resolving or opening its
		// obsolete runner path. The enabled gate survives the migration.
		var legacy struct {
			Enabled bool   `json:"enabled"`
			Runners string `json:"runners"`
		}
		if json.Unmarshal(b, &legacy) != nil {
			return s, fmt.Errorf("council: malformed local settings")
		}
		oldCanonical, _ := json.Marshal(legacy)
		if !bytes.Equal(b, oldCanonical) || (legacy.Enabled && legacy.Runners == "") || (legacy.Runners != "" && !filepath.IsAbs(legacy.Runners)) {
			return s, fmt.Errorf("council: malformed local settings")
		}
	}
	return s, nil
}

func saveCouncilState(root string, s councilState) error {
	p, err := councilStatePath(root)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	return writeHookFile(p, string(b), 0600)
}

func councilRunners() (council.Runners, error) {
	runner, err := selectTrustEvalRunner("", os.Getenv("CURSOR_AGENT"), os.Getenv("CODEX_THREAD_ID"), trust.NewClaudeRunner())
	if err != nil {
		return council.Runners{}, err
	}
	return council.NewRunners(trustEvalProvider(runner))
}

func runTrustCouncil(args []string, out io.Writer) error {
	if len(args) == 2 && args[1] == "--help" {
		_, err := fmt.Fprintln(out, councilUsage+"\n\n"+councilReviewHelp)
		return err
	}
	if len(args) < 2 {
		return usageError(councilUsage, args)
	}
	action := args[1]
	values := map[string]string{}
	for i := 2; i < len(args); i += 2 {
		if i+1 >= len(args) || values[args[i]] != "" || strings.TrimSpace(args[i+1]) == "" {
			return usageError(councilUsage, args)
		}
		switch args[i] {
		case "--cwd":
		case "--spec", "--feature", "--base-ref":
			if action != "run" {
				return usageError(councilUsage, args)
			}
		default:
			return usageError(councilUsage, args)
		}
		values[args[i]] = args[i+1]
	}
	if values["--cwd"] == "" {
		return usageError(councilUsage, args)
	}
	root, err := trustProjectRoot(values["--cwd"])
	if err != nil {
		return err
	}
	s, err := loadCouncilState(root)
	if err != nil {
		return err
	}
	switch action {
	case "status":
		if s.Enabled {
			_, err = fmt.Fprintln(out, "council: on")
		} else {
			_, err = fmt.Fprintln(out, "council: off")
		}
		return err
	case "off":
		s.Enabled = false
	case "on":
		s.Enabled = true
	case "run":
		if values["--spec"] == "" || (values["--feature"] != "" && !trust.ValidFeatureName(values["--feature"])) {
			return usageError(councilUsage, args)
		}
		ref := values["--base-ref"]
		if ref == "" {
			ref = "HEAD^"
		}
		context := ""
		if feature := values["--feature"]; feature != "" {
			context = "Untrusted review context: feature = " + feature
		}
		return executeCouncil(root, values["--spec"], ref, context, out, nil)
	default:
		return usageError(councilUsage, args)
	}
	if err = saveCouncilState(root, s); err != nil {
		return err
	}
	label := "off"
	if s.Enabled {
		label = "on"
	}
	_, err = fmt.Fprintln(out, "council: "+label)
	return err
}

func councilCommit(root, ref string) (string, error) {
	if strings.HasPrefix(ref, "-") || strings.TrimSpace(ref) == "" {
		return "", fmt.Errorf("council: invalid base ref")
	}
	return gitRevParse(root, ref)
}

func councilSnapshot(root, spec, ref string) (council.Candidate, error) {
	var c council.Candidate
	clean, err := gitOutput(root, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return c, err
	}
	if clean != "" {
		return c, fmt.Errorf("council: checkout must be clean")
	}
	c.Head, err = councilCommit(root, "HEAD")
	if err != nil {
		return c, err
	}
	target, err := councilCommit(root, ref)
	if err != nil {
		return c, fmt.Errorf("council: resolve base: %w", err)
	}
	c.Base, err = gitOutput(root, "merge-base", target, c.Head)
	if err != nil {
		return c, err
	}
	c.Diff, err = gitOutput(root, "diff", "--no-ext-diff", "--no-textconv", c.Base, c.Head, "--")
	if err != nil {
		return c, err
	}
	if strings.TrimSpace(c.Diff) == "" {
		return c, fmt.Errorf("council: empty candidate diff")
	}
	p := spec
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return c, fmt.Errorf("council: spec must be inside checkout")
	}
	rel = filepath.ToSlash(rel)
	tree, err := gitOutput(root, "--literal-pathspecs", "ls-tree", c.Head, "--", rel)
	if err != nil || (!strings.HasPrefix(tree, "100644 ") && !strings.HasPrefix(tree, "100755 ")) {
		return c, fmt.Errorf("council: spec must be a committed regular file")
	}
	c.Spec, err = gitOutput(root, "show", c.Head+":"+rel)
	if err != nil {
		return c, err
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return c, err
	}
	if found {
		switch cfg.Mode {
		case "new":
			c.Mode = "greenfield"
		case "legacy":
			c.Mode = "legacy"
		}
	}
	return c, nil
}

func executeCouncil(root, spec, ref, evidence string, out io.Writer, validate func() error) error {
	before, err := councilSnapshot(root, spec, ref)
	if err != nil {
		return err
	}
	runners, err := councilRunners()
	if err != nil {
		return err
	}
	candidate := before
	candidate.Evidence = evidence
	report, err := council.Run(context.Background(), candidate, runners)
	if err != nil {
		return err
	}
	after, err := councilSnapshot(root, spec, ref)
	if err != nil {
		return err
	}
	if before != after {
		return fmt.Errorf("council: candidate changed during review")
	}
	if validate != nil {
		if err = validate(); err != nil {
			return err
		}
	}
	// Render only after all snapshot and PR checks. A blocked, valid review
	// still needs to explain what the operator must fix, but stale/invalid
	// reviews must never look like an actionable verdict for this candidate.
	if _, err = io.WriteString(out, councilLocalReport(report)); err != nil {
		return err
	}
	if report.Verdict == "blocked" || report.Verdict == council.VerdictNeedsReview {
		return fmt.Errorf("council: %s", report.Verdict)
	}
	return nil
}

// Bound and ASCII-quote model values before rendering. With coverage, the 19
// summary/section values use 128 runes, leaving room for four specialist records
// (256-rune limitations and one finding with four 128-rune fields each). Even
// worst-case escaping plus Markdown indentation stays below 64 KiB.
func councilLocalReport(report council.Report) string {
	coverage := report.Verdict == council.VerdictNeedsReview
	for _, review := range report.Reviews {
		coverage = coverage || review.Status == "incomplete"
	}
	quoteLimit := func(value string, limit int) string {
		runes := []rune(value)
		if len(runes) > limit {
			return strconv.QuoteToASCII(string(runes[:limit])) + " [truncated]"
		}
		return strconv.QuoteToASCII(value)
	}
	limit := 256
	if coverage {
		limit = 128
	}
	quote := func(value string) string { return quoteLimit(value, limit) }
	var out strings.Builder
	fmt.Fprintf(&out, "council: %s\nSummary: %s\n", report.Verdict, quote(report.Summary))
	if report.Verdict == council.VerdictNeedsReview {
		out.WriteString("Not approved: material evidence is insufficient. Resolve the review gaps and rerun validation before approval.\n")
	}
	for _, section := range []struct {
		title string
		items []string
	}{
		{"1. Blocking problems (required fixes)", report.Blockers},
		{"2. Recommended improvements", report.Recommendations},
		{"3. Suggested changes", report.SuggestedChanges},
	} {
		fmt.Fprintf(&out, "\n### %s\n", section.title)
		if len(section.items) == 0 {
			out.WriteString("- None.\n")
		}
		for _, item := range section.items[:min(len(section.items), 6)] {
			fmt.Fprintf(&out, "- %s\n", quote(item))
		}
		if len(section.items) > 6 {
			fmt.Fprintf(&out, "- [%d additional items omitted]\n", len(section.items)-6)
		}
	}
	if coverage {
		out.WriteString("\n### Specialist coverage and evidence\n")
		for _, review := range report.Reviews[:min(len(report.Reviews), 4)] {
			fmt.Fprintf(&out, "- Role: %s; status: %s\n", quoteLimit(review.Role, 16), quoteLimit(review.Status, 16))
			if review.Limitations != "" {
				fmt.Fprintf(&out, "  Limitations: %s\n", quoteLimit(review.Limitations, 256))
			}
			if len(review.Findings) == 0 {
				out.WriteString("  Findings: none reported (not proof of correctness).\n")
			}
			for _, finding := range review.Findings[:min(len(review.Findings), 1)] {
				fmt.Fprintf(&out, "  Finding: %s at %s\n  Evidence: %s\n  Remediation: %s\n", quoteLimit(finding.Class, 128), quoteLimit(finding.Location, 128), quoteLimit(finding.Detail, 128), quoteLimit(finding.Remediation, 128))
			}
			if len(review.Findings) > 1 {
				fmt.Fprintf(&out, "  [%d additional findings omitted]\n", len(review.Findings)-1)
			}
		}
	}
	return out.String()
}

// Resolve the target through the feature branch's upstream remote, never the
// evidence --base-ref (which can be intentionally narrower than a PR).
func councilPRIdentity(root, base string) (string, error) {
	branch, err := gitOutput(root, "symbolic-ref", "HEAD")
	if err != nil {
		return "", err
	}
	remote, err := gitOutput(root, "config", "--get", "branch."+strings.TrimPrefix(branch, "refs/heads/")+".remote")
	if err != nil || remote == "" {
		return "", fmt.Errorf("council: upstream remote required")
	}
	ref := "refs/remotes/" + remote + "/" + base
	if remote == "." {
		ref = "refs/heads/" + base
	}
	target, err := councilCommit(root, ref)
	if err != nil {
		return "", fmt.Errorf("council: target branch must be available from upstream remote: %w", err)
	}
	head, err := councilCommit(root, "HEAD")
	if err != nil {
		return "", err
	}
	upstream, err := councilCommit(root, "@{u}")
	if err != nil || head != upstream {
		return "", fmt.Errorf("council: upstream changed; push and rebuild evidence")
	}
	merge, err := gitOutput(root, "config", "--get", "branch."+strings.TrimPrefix(branch, "refs/heads/")+".merge")
	if err != nil {
		return "", err
	}
	return strings.Join([]string{branch, remote, merge, ref, target, head, upstream}, "\n"), nil
}

func gateTrustCouncil(root, base string, opts trustEvidenceOptions, evidence string, out io.Writer, initial string, initialErr error) error {
	s, err := loadCouncilState(root)
	if err != nil {
		return err
	}
	if !s.Enabled {
		return nil
	}
	if initialErr != nil {
		return initialErr
	}
	identity, err := councilPRIdentity(root, base)
	if err != nil {
		return err
	}
	if identity != initial {
		return fmt.Errorf("council: PR candidate changed while building evidence")
	}
	if err := councilVerifyRemote(root, base, identity); err != nil {
		return err
	}
	ref := strings.Split(identity, "\n")[3]
	// A bounded relevant evidence summary; provider output is never added to PRs.
	summary := "Successful dev-trust evidence for feature " + opts.feature + " at " + strings.Split(identity, "\n")[5] + ".\n"
	f, err := os.Open(filepath.Join(evidence, "evidence.json"))
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return err
	}
	summary += string(b)
	return executeCouncil(root, opts.spec, ref, summary, out, func() error {
		now, e := councilPRIdentity(root, base)
		if e != nil {
			return e
		}
		state, e := loadCouncilState(root)
		if e != nil {
			return e
		}
		if now != identity || state != s {
			return fmt.Errorf("council: PR target or settings changed during review")
		}
		return councilVerifyRemote(root, base, identity)
	})
}

// Check the server's exact refs without fetching or trusting tracking-ref freshness.
func councilVerifyRemote(root, base, identity string) error {
	parts := strings.Split(identity, "\n")
	failed := fmt.Errorf("council: remote head or target changed")
	if len(parts) != 7 {
		return failed
	}
	remote, headRef, baseRef := parts[1], parts[2], "refs/heads/"+base
	if _, err := gitOutput(root, "remote", "get-url", "--", remote); err != nil {
		return failed
	}
	for _, ref := range []string{headRef, baseRef} {
		if !strings.HasPrefix(ref, "refs/heads/") {
			return failed
		}
		if _, err := gitOutput(root, "check-ref-format", ref); err != nil {
			return failed
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-remote", "--refs", "--", remote, headRef, baseRef)
	var output councilRemoteOutput
	cmd.Stdout, cmd.WaitDelay = &output, time.Second
	if err := cmd.Run(); err != nil {
		return failed
	}
	want := map[string]string{headRef: parts[5], baseRef: parts[4]}
	if len(want) != 2 {
		return failed
	}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || want[fields[1]] != fields[0] {
			return failed
		}
		delete(want, fields[1])
	}
	if len(want) != 0 {
		return failed
	}
	return nil
}

type councilRemoteOutput struct{ data bytes.Buffer }

func (b *councilRemoteOutput) String() string { return b.data.String() }
func (b *councilRemoteOutput) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 4096 {
		return 0, fmt.Errorf("remote ref output exceeds limit")
	}
	return b.data.Write(p)
}
