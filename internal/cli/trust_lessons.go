package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustLesson is one failing trust run of this branch and what the branch
// did about it: the test and skill files its own commits added or changed
// after the failure.
type trustLesson struct {
	Run, Feature, Commit string
	Bugs, Tests, Skills  []string
}

// Learned reports whether the bug has both halves of its lesson.
func (l trustLesson) Learned() bool { return len(l.Tests) > 0 && len(l.Skills) > 0 }

// trustLessonGaps lists the bugs that trust runs of any feature found on this
// branch and that still lack their lesson: since the failing commit, a test
// that reproduces the bug and a skill so it does not happen again (the skill
// eval itself is enforced by trust check). feature names the rerun command.
func trustLessonGaps(root string, cfg trust.Config, feature, baseRef string) ([]string, error) {
	lessons, err := trustLessons(root, cfg, baseRef)
	if err != nil {
		return nil, err
	}
	return trustLessonGapLines(root, feature, lessons), nil
}

func trustLessonGapLines(root, feature string, lessons []trustLesson) []string {
	runCommand := fmt.Sprintf("'dev-trust run --cwd %s --feature %s --changed'", root, feature)
	var gaps []string
	for _, l := range lessons {
		var todo []string
		if len(l.Tests) == 0 {
			todo = append(todo, "add or change a test that reproduces it")
		}
		if len(l.Skills) == 0 {
			todo = append(todo, fmt.Sprintf("create or update a skill so it does not happen again, add it to skill_evals in %s and run 'dev-trust eval --cwd %s --skill <skill-folder> --task <task-file>'", trust.ConfigRelPath, root))
		}
		if len(todo) > 0 {
			gaps = append(gaps, fmt.Sprintf("bug found by trust run %s of feature %s (commit %s): %s; learn from it before delivery: %s; commit and rerun %s", l.Run, l.Feature, shortCommit(l.Commit), strings.Join(l.Bugs, "; "), strings.Join(todo, "; "), runCommand))
		}
	}
	return gaps
}

// trustLessons lists the bugs trust runs of any feature found on this branch,
// oldest first. A failure the driver marks as environment, or the driver an
// interrupt cut, needs only a passing rerun and is not listed; drivers that
// failed before the interrupt are. Runs of
// other branches are ignored.
func trustLessons(root string, cfg trust.Config, baseRef string) ([]trustLesson, error) {
	state, err := trustStateDir(root)
	if err != nil {
		return nil, err
	}
	features, err := os.ReadDir(filepath.Join(state, "runs"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	base := baseRef
	if base == "" {
		base = trustDefaultBase(root)
	}
	if base != "" {
		if resolved, err := gitRevParse(root, base); err == nil {
			base = resolved
		}
	}
	branch, _ := gitOutput(root, "symbolic-ref", "--short", "-q", "HEAD")
	branch = strings.TrimSpace(branch)
	var names []string
	for _, f := range features {
		if !f.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(state, "runs", f.Name()))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if _, err := time.Parse(trustRunTimeLayout, entry.Name()); entry.IsDir() && err == nil {
				names = append(names, f.Name()+"/"+entry.Name())
			}
		}
	}
	// Oldest first across features, by run time.
	sort.Slice(names, func(i, j int) bool { return path.Base(names[i]) < path.Base(names[j]) })
	runs := map[string]trustRunReport{}
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join(state, "runs", filepath.FromSlash(name), "report.json"))
		if err != nil {
			continue
		}
		var run trustRunReport
		if json.Unmarshal(content, &run) == nil {
			runs[name] = run
		}
	}
	var lessons []trustLesson
	for i, name := range names {
		run, ok := runs[name]
		if !ok || run.Passed || run.Commit == "" {
			continue
		}
		var bugs []string
		for _, r := range run.Results {
			if !r.Passed && !r.Environment && !r.Interrupted && !trustFailurePassedLater(root, cfg, run, r.Name, names[i+1:], runs) {
				bugs = append(bugs, fmt.Sprintf("%s failed: %s", r.Name, firstLine(r.Detail)))
			}
		}
		if len(bugs) == 0 || trustRunInBase(root, run, base) {
			continue
		}
		var tests, skills []string
		if trustRunOnBranch(root, run, branch) {
			tests, skills = trustLessonSince(root, cfg, "HEAD", run.Commit, base, time.Time{})
		} else {
			// A bug of other work in this clone, not delivered to the base:
			// it blocks every delivery here until the branch that found it,
			// or the branch being delivered after the failure, learns from it.
			at, _ := time.Parse(trustRunTimeLayout, path.Base(name))
			if run.Branch != "" && run.Branch != branch && trustBranchExists(root, run.Branch) {
				t, sk := trustLessonSince(root, cfg, "refs/heads/"+run.Branch, run.Commit, base, time.Time{})
				if len(t) > 0 && len(sk) > 0 {
					continue
				}
			}
			// Learned and delivered already, as a squash merge leaves it.
			if base != "" {
				if t, sk := trustLessonSince(root, cfg, base, "", "", at); len(t) > 0 && len(sk) > 0 {
					continue
				}
			}
			tests, skills = trustLessonSince(root, cfg, "HEAD", "", base, at)
		}
		lessons = append(lessons, trustLesson{Run: path.Base(name), Feature: path.Dir(name), Commit: run.Commit, Bugs: bugs, Tests: tests, Skills: skills})
	}
	return lessons, nil
}

// trustFailurePassedLater reports whether driver failed in run and a later
// run, oldest first in later, passed it on the same code: run's commit, or
// one whose change from it cannot change what the driver does (see
// trustInertFile). Reruns that fail again on that same code do not count
// against it. Such a failure was the host (slow, a device not ready) and
// needs only the rerun; a failure the code had to change to pass is a bug.
func trustFailurePassedLater(root string, cfg trust.Config, run trustRunReport, driver string, later []string, runs map[string]trustRunReport) bool {
	if run.Dirty {
		return false
	}
	for _, name := range later {
		next, ok := runs[name]
		if !ok || next.Commit == "" || next.Dirty {
			continue
		}
		for _, r := range next.Results {
			if r.Name != driver || r.Interrupted || r.Environment {
				continue
			}
			// A reused pass proves the commit it first ran on.
			tested := next.Commit
			if r.ReusedCommit != "" {
				tested = r.ReusedCommit
			}
			if !trustSameCode(root, cfg, run.Commit, tested) {
				return false
			}
			if r.Passed {
				return true
			}
		}
	}
	return false
}

// trustSameCode reports whether tested is commit, or a later commit whose
// change from it touches only inert files.
func trustSameCode(root string, cfg trust.Config, commit, tested string) bool {
	if tested == commit {
		return true
	}
	if exec.Command("git", "-C", root, "merge-base", "--is-ancestor", commit, tested).Run() != nil {
		return false
	}
	changed, err := gitOutput(root, "diff", "--name-only", "--no-renames", commit, tested)
	if err != nil {
		return false
	}
	for _, file := range strings.Split(strings.TrimSpace(changed), "\n") {
		if file != "" && !trustInertFile(cfg, file) {
			return false
		}
	}
	return true
}

// trustRunInBase reports whether run tested work the base already holds: a
// commit of the base, except the branch point with uncommitted changes (work
// before the first branch commit).
func trustRunInBase(root string, run trustRunReport, base string) bool {
	if base == "" || exec.Command("git", "-C", root, "merge-base", "--is-ancestor", run.Commit, base).Run() != nil {
		return false
	}
	return !(run.Commit == base && run.Dirty)
}

// trustRunOnBranch reports whether run belongs to this branch's work: a
// commit HEAD contains (whatever the branch is called now), a commit the
// current branch pointed at (its reflog keeps it through a new name and a
// rewrite), or a run recorded on this branch whose commit an amend or rebase
// rewrote.
func trustRunOnBranch(root string, run trustRunReport, branch string) bool {
	if exec.Command("git", "-C", root, "merge-base", "--is-ancestor", run.Commit, "HEAD").Run() == nil {
		return true
	}
	return (run.Branch != "" && run.Branch == branch) || trustBranchReflogHas(root, branch, run.Commit)
}

func trustBranchExists(root, branch string) bool {
	return exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", "refs/heads/"+branch).Run() == nil
}

// trustLessonSince lists the test files and project skills that tip's own
// commits after commit added or changed. Commits the base holds never count,
// so a rebase or merge cannot bring the lesson from other work; when commit
// is empty or not in tip's history (rewritten), every own commit counts,
// limited to commits authored at or after after when it is set. The author
// date survives an amend or rebase, unlike the committer date.
func trustLessonSince(root string, cfg trust.Config, tip, commit, base string, after time.Time) (tests, skills []string) {
	args := []string{"log", "--no-merges", "--no-renames", "--name-only", "--format=%x01%at", "--diff-filter=AM", tip}
	if commit != "" && exec.Command("git", "-C", root, "merge-base", "--is-ancestor", commit, tip).Run() == nil {
		args = append(args, "^"+commit)
	}
	if base != "" {
		args = append(args, "^"+base)
	}
	out, err := gitOutput(root, args...)
	if err != nil {
		return nil, nil
	}
	seen := map[string]bool{}
	include := true
	for _, file := range strings.Split(out, "\n") {
		file = strings.TrimSpace(file)
		if stamp, ok := strings.CutPrefix(file, "\x01"); ok {
			authored, err := strconv.ParseInt(stamp, 10, 64)
			include = after.IsZero() || (err == nil && authored >= after.Unix())
			continue
		}
		if file == "" || !include || seen[file] {
			continue
		}
		seen[file] = true
		if trust.IsTestPath(file) || trust.MatchesAnyGlob(file, cfg.E2EPatterns()) {
			tests = append(tests, file)
		}
		if trust.IsSkillFile(file) {
			content, err := gitOutput(root, "show", tip+":"+file)
			if err == nil && !shippedSkill(path.Base(path.Dir(file)), []byte(content)) {
				skills = append(skills, file)
			}
		}
	}
	sort.Strings(tests)
	sort.Strings(skills)
	return tests, skills
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 200 {
		line = line[:200] + "..."
	}
	return line
}

// trustBranchReflogHas reports whether branch ever pointed at commit.
func trustBranchReflogHas(root, branch, commit string) bool {
	if branch == "" {
		return false
	}
	out, err := gitOutput(root, "reflog", "show", "--format=%H", "refs/heads/"+branch, "--")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == commit {
			return true
		}
	}
	return false
}
