package cli

import (
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustPRUsage = "usage: dev-trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk <summary> [--base <branch>] [--title <title>] [--base-ref <ref>] [--json]"

const trustPRSchema = "dev-trust.pr/v1"

type trustPRReport struct {
	Schema   string `json:"schema"`
	Outcome  string `json:"outcome"`
	URL      string `json:"url"`
	Evidence string `json:"evidence"`
}

// trustPRCommand runs gh; tests replace it.
var trustPRCommand = func(dir string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// runTrustPR opens a pull request whose body is a complete evidence package.
// It never pushes and never merges: both stay with the developer.
func runTrustPR(args []string, stdout io.Writer) error {
	base, title := "main", ""
	var rest []string
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--base" && i+1 < len(args):
			base = args[i+1]
			i++
		case args[i] == "--title" && i+1 < len(args):
			title = args[i+1]
			i++
		default:
			rest = append(rest, args[i])
		}
	}
	opts, ok := parseTrustEvidenceOptions(rest)
	if !ok || !trustCIRefPattern.MatchString(base) || strings.Contains(base, "..") {
		return usageError(trustPRUsage, args)
	}
	if !opts.json {
		_, err := openTrustPR(opts, base, title, stdout)
		return err
	}
	report, err := openTrustPR(opts, base, title, stdout)
	if err != nil {
		return writeTrustJSONFailure(stdout, trustPRSchema, err, report.missing)
	}
	return writeTrustJSON(stdout, trustPRReport{Schema: trustPRSchema, Outcome: trust.OutcomePassed, URL: report.url, Evidence: report.evidence})
}

type trustPROpened struct {
	url, evidence string
	missing       []string
}

func openTrustPR(opts trustEvidenceOptions, base, title string, stdout io.Writer) (trustPROpened, error) {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return trustPROpened{}, err
	}
	rerun := trustPRRerun(root, opts, base, title)
	branchOut, err := gitOutput(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(branchOut)
	if err != nil || branch == "" {
		return trustPROpened{}, fmt.Errorf("trust pr: HEAD in %s is not on a branch; check out the feature branch and rerun '%s'", root, rerun)
	}
	if branch == base {
		return trustPROpened{}, fmt.Errorf("trust pr: %s is the base branch; check out the feature branch, or pass --base with the branch to merge into, and rerun '%s'", branch, trustPRRerun(root, opts, "<branch>", title))
	}
	upstream, err := gitOutput(root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err != nil || strings.TrimSpace(upstream) == "" {
		return trustPROpened{}, fmt.Errorf("trust pr: %s is not pushed; push it with 'git push -u origin %s' and rerun '%s'", branch, branch, rerun)
	}
	upstream = strings.TrimSpace(upstream)
	counts, err := gitOutput(root, "rev-list", "--left-right", "--count", "HEAD...@{u}")
	if err != nil {
		return trustPROpened{}, fmt.Errorf("trust pr: compare %s with %s: %w; rerun '%s'", branch, upstream, err, rerun)
	}
	// The left count is commits only on HEAD (ahead), the right count
	// commits only on the upstream (behind).
	ahead, behind, _ := strings.Cut(strings.TrimSpace(counts), "\t")
	if behind != "0" {
		return trustPROpened{}, fmt.Errorf("trust pr: %s has commits that %s does not; update with 'git pull --rebase', rerun 'dev-trust run --cwd %s --feature %s' and '%s'", upstream, branch, root, opts.feature, rerun)
	}
	if ahead != "0" {
		return trustPROpened{}, fmt.Errorf("trust pr: %s has commits that are not pushed to %s; push them with 'git push' and rerun '%s'", branch, upstream, rerun)
	}
	// The PR head is the branch as pushed, which may differ from the local name.
	head := branch
	if merge, err := gitOutput(root, "config", "--get", "branch."+branch+".merge"); err == nil {
		if name, ok := strings.CutPrefix(strings.TrimSpace(merge), "refs/heads/"); ok && name != "" {
			head = name
		}
	}
	evidence, err := buildTrustEvidence(opts, stdout)
	if err != nil {
		return trustPROpened{missing: evidence.Missing}, err
	}
	if title == "" {
		subject, err := gitOutput(root, "log", "-1", "--format=%s")
		if err != nil {
			return trustPROpened{}, fmt.Errorf("trust pr: read the last commit subject: %w; pass --title and rerun '%s'", err, rerun)
		}
		title = strings.TrimSpace(subject)
	}
	body := filepath.Join(evidence.Dir, "EVIDENCE.md")
	out, err := trustPRCommand(root, "gh", "pr", "create", "--base", base, "--head", head, "--title", title, "--body-file", body)
	if err != nil {
		return trustPROpened{}, fmt.Errorf("trust pr: gh pr create failed: %v: %s; fix what gh reports (for a login problem run 'gh auth login') and rerun '%s'", err, strings.TrimSpace(string(out)), rerun)
	}
	if opts.json {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return trustPROpened{url: strings.TrimSpace(lines[len(lines)-1]), evidence: body}, nil
	}
	_, _ = fmt.Fprintf(stdout, "%s\ntrust pr: opened with the evidence in %s; merging stays with you\n", strings.TrimSpace(string(out)), body)
	return trustPROpened{evidence: body}, nil
}

// trustPRRerun is the full pr command for opts, with base when it is not
// the default.
func trustPRRerun(root string, opts trustEvidenceOptions, base, title string) string {
	words := []string{"dev-trust", "pr", "--cwd", root, "--feature", opts.feature, "--spec", opts.spec}
	if opts.risk != "" {
		words = append(words, "--risk", opts.risk)
	}
	command := shellWords(words)
	switch {
	case base == "<branch>":
		command += " --base <branch>"
	case base != "main":
		command += " --base " + shellWord(base)
	}
	if title != "" {
		command += " --title " + shellWord(title)
	}
	if opts.baseRef != "" {
		command += " --base-ref " + shellWord(opts.baseRef)
	}
	if opts.json {
		command += " --json"
	}
	return command
}
