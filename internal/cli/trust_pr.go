package cli

import (
	"fmt"
	"io"
	"os"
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
	// Bind review to the candidate checked above, even if evidence generation
	// or a runner changes refs in the meantime. Off retains the existing path.
	councilIdentity, councilIdentityErr := councilPRIdentity(root, base)
	evidence, err := buildTrustEvidence(opts, stdout)
	if err != nil {
		return trustPROpened{missing: evidence.Missing}, err
	}
	councilOut := stdout
	if opts.json {
		councilOut = io.Discard
	}
	if err := gateTrustCouncil(root, base, opts, evidence.Dir, councilOut, councilIdentity, councilIdentityErr); err != nil {
		return trustPROpened{}, err
	}
	if title == "" {
		subject, err := gitOutput(root, "log", "-1", "--format=%s")
		if err != nil {
			return trustPROpened{}, fmt.Errorf("trust pr: read the last commit subject: %w; pass --title and rerun '%s'", err, rerun)
		}
		title = strings.TrimSpace(subject)
	}
	body := filepath.Join(evidence.Dir, "EVIDENCE.md")
	parts, err := trustPRBodyParts(body)
	if err != nil {
		return trustPROpened{}, fmt.Errorf("trust pr: split %s for GitHub: %w; rerun '%s'", body, err, rerun)
	}
	out, err := trustPRCommand(root, "gh", "pr", "create", "--base", base, "--head", head, "--title", title, "--body-file", parts[0])
	if err != nil {
		return trustPROpened{}, fmt.Errorf("trust pr: gh pr create failed: %v: %s; fix what gh reports (for a login problem run 'gh auth login') and rerun '%s'", err, strings.TrimSpace(string(out)), rerun)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	for i, part := range parts[1:] {
		if commentOut, err := trustPRCommand(root, "gh", "pr", "comment", url, "--body-file", part); err != nil {
			return trustPROpened{}, fmt.Errorf("trust pr: opened %s, but posting evidence part %d of %d failed: %v: %s; post the rest by hand with 'gh pr comment %s --body-file <part>' for each of %s", url, i+2, len(parts), err, strings.TrimSpace(string(commentOut)), url, strings.Join(parts[i+1:], " "))
		}
	}
	// The evidence is published, so the local runs it came from can shrink (odd/tasks/run-pruning.md S1, S2); a
	// pruning error never undoes the opened PR.
	pruned, pruneErr := trustPruneRuns(root, opts.feature, base)
	if opts.json {
		return trustPROpened{url: url, evidence: body}, nil
	}
	_, _ = fmt.Fprintf(stdout, "%s\ntrust pr: opened with the evidence in %s; merging stays with you\n", strings.TrimSpace(string(out)), body)
	if pruneErr != nil {
		_, _ = fmt.Fprintf(stdout, "trust prune: could not prune the local runs: %v; run '%s'\n", pruneErr, trustPruneCommand(root, opts.feature, base))
	} else {
		_, _ = fmt.Fprintln(stdout, trustPruneSummary(pruned, opts.feature))
	}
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

// trustPRBodyLimit is the most a GitHub pull request body or comment holds:
// 65536 characters, and a byte is never fewer than a character.
var trustPRBodyLimit = 65536

// trustPRBodyParts returns evidence itself when it fits in one pull request
// body. Otherwise it writes the evidence split at section headings (and at
// lines inside a section too long to fit) into parts next to it: the first
// part is the body and says the rest follows, each later part is a comment.
func trustPRBodyParts(evidence string) ([]string, error) {
	content, err := os.ReadFile(evidence)
	if err != nil {
		return nil, err
	}
	if len(content) <= trustPRBodyLimit {
		return []string{evidence}, nil
	}
	const more = "\n\n_The evidence continues in the comments below._\n"
	const continued = "_Evidence, continued._\n\n"
	room := trustPRBodyLimit - len(more) - len(continued)
	var chunks []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			chunks = append(chunks, current.String())
			current.Reset()
		}
	}
	for _, section := range trustMarkdownSections(string(content)) {
		if current.Len()+len(section) > room {
			flush()
		}
		for len(section) > room {
			cut := strings.LastIndex(section[:room], "\n") + 1
			if cut <= 0 {
				cut = room
			}
			chunks = append(chunks, section[:cut])
			section = section[cut:]
		}
		current.WriteString(section)
	}
	flush()
	parts := make([]string, len(chunks))
	for i, chunk := range chunks {
		if i > 0 {
			chunk = continued + chunk
		}
		if i < len(chunks)-1 {
			chunk = strings.TrimRight(chunk, "\n") + more
		}
		parts[i] = filepath.Join(filepath.Dir(evidence), fmt.Sprintf("pr-part-%d.md", i+1))
		if err := os.WriteFile(parts[i], []byte(chunk), 0o644); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

// trustMarkdownSections splits content before each "## " heading line.
func trustMarkdownSections(content string) []string {
	var sections []string
	start := 0
	for i := 0; i < len(content); {
		next := strings.Index(content[i:], "\n## ")
		if next < 0 {
			break
		}
		at := i + next + 1
		sections = append(sections, content[start:at])
		start, i = at, at
	}
	return append(sections, content[start:])
}
