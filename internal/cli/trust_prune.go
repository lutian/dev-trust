package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustPruneUsage = "usage: dev-trust prune --cwd <project-root> --feature <name> [--base <branch>]"

// trustPruned is what one prune removed (odd/tasks/run-pruning.md S1-S3).
type trustPruned struct {
	Runs      int   // runs of the feature left with only their report
	Delivered int   // features the base branch contains, removed whole
	Bytes     int64 // bytes freed
}

// trustPruneRuns is a variable so a test can make pruning fail.
var trustPruneRuns = pruneTrustRuns

func runTrustPrune(args []string, stdout io.Writer) error {
	var cwd, feature, base string
	for i := 1; i < len(args); i++ {
		if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
			return usageError(trustPruneUsage, args)
		}
		switch {
		case args[i] == "--cwd" && cwd == "":
			cwd = args[i+1]
		case args[i] == "--feature" && feature == "":
			feature = args[i+1]
		case args[i] == "--base" && base == "":
			base = args[i+1]
		default:
			return usageError(trustPruneUsage, args)
		}
		i++
	}
	if cwd == "" || feature == "" {
		return usageError(trustPruneUsage, args)
	}
	if !trust.ValidFeatureName(feature) {
		return fmt.Errorf("trust prune: invalid feature name %q; use letters, digits, '.', '_' or '-' and rerun '%s'", feature, trustPruneUsage)
	}
	if base == "" {
		base = "main"
	}
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	pruned, err := trustPruneRuns(root, feature, base)
	if err != nil {
		return fmt.Errorf("trust prune: %w; rerun '%s'", err, trustPruneCommand(root, feature, base))
	}
	_, err = fmt.Fprintln(stdout, trustPruneSummary(pruned, feature))
	return err
}

func trustPruneCommand(root, feature, base string) string {
	return fmt.Sprintf("dev-trust prune --cwd %s --feature %s --base %s", root, feature, base)
}

func trustPruneSummary(p trustPruned, feature string) string {
	plural := func(n int, word string) string {
		if n == 1 {
			return fmt.Sprintf("%d %s", n, word)
		}
		return fmt.Sprintf("%d %ss", n, word)
	}
	return fmt.Sprintf("trust prune: freed %.1f MB (%s of %s, %s)", float64(p.Bytes)/(1<<20), plural(p.Runs, "run"), feature, plural(p.Delivered, "delivered feature"))
}

// pruneTrustRuns deletes the local run files nothing reads any more:
//   - every run of feature but the newest keeps only its report.json (lessons read the reports), unless a driver's
//     newest result that run --changed could still reuse is in it, then it stays whole;
//   - only the newest evidence folder of feature stays;
//   - every other feature whose newest run tested a commit base contains is removed with its evidence.
func pruneTrustRuns(root, feature, base string) (trustPruned, error) {
	var pruned trustPruned
	state, err := trustStateDir(root)
	if err != nil {
		return pruned, err
	}
	runsRoot := filepath.Join(state, "runs")
	names := trustRunNames(filepath.Join(runsRoot, feature))
	settled := map[string]bool{}
	for i, name := range names {
		dir := filepath.Join(runsRoot, feature, name)
		run, readable := readTrustRunReport(dir)
		keep := i == 0
		if readable {
			// Reuse stops, per driver, at the newest result of a run that proves its commit; a run that does not
			// leaves the driver to older runs, so those stay too.
			proves := run.Commit != "" && !run.Dirty && !run.Interrupted && run.Manifest != nil
			for _, r := range run.Results {
				if !settled[r.Name] {
					keep = true
					if proves {
						settled[r.Name] = true
					}
				}
			}
		}
		if keep {
			continue
		}
		freed, removed, err := pruneTrustRunArtifacts(dir)
		pruned.Bytes += freed
		if removed {
			pruned.Runs++
		}
		if err != nil {
			return pruned, err
		}
	}
	evidence := trustRunNames(filepath.Join(state, "evidence", feature))
	for _, name := range evidence[min(1, len(evidence)):] {
		freed, err := removeTrustTree(filepath.Join(state, "evidence", feature, name))
		pruned.Bytes += freed
		if err != nil {
			return pruned, err
		}
	}
	baseRef := trustPruneBaseRef(root, base)
	if baseRef == "" {
		return pruned, nil
	}
	entries, _ := os.ReadDir(runsRoot)
	for _, e := range entries {
		other := e.Name()
		if !e.IsDir() || other == feature || !trust.ValidFeatureName(other) {
			continue
		}
		newest := trustRunNames(filepath.Join(runsRoot, other))
		if len(newest) == 0 {
			continue
		}
		run, readable := readTrustRunReport(filepath.Join(runsRoot, other, newest[0]))
		if !readable || run.Commit == "" ||
			exec.Command("git", "-C", root, "merge-base", "--is-ancestor", run.Commit, baseRef).Run() != nil {
			continue
		}
		for _, dir := range []string{filepath.Join(runsRoot, other), filepath.Join(state, "evidence", other)} {
			freed, err := removeTrustTree(dir)
			pruned.Bytes += freed
			if err != nil {
				return pruned, err
			}
		}
		pruned.Delivered++
	}
	return pruned, nil
}

// trustRunNames lists the run or evidence folders in dir, newest first.
func trustRunNames(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if _, err := time.Parse(trustRunTimeLayout, e.Name()); e.IsDir() && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	return names
}

func readTrustRunReport(dir string) (trustRunReport, bool) {
	var run trustRunReport
	content, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil || json.Unmarshal(content, &run) != nil {
		return run, false
	}
	return run, true
}

// trustPruneBaseRef is the base branch as last fetched, else the local branch, else "" when neither exists.
func trustPruneBaseRef(root, base string) string {
	for _, ref := range []string{"refs/remotes/origin/" + base, "refs/heads/" + base} {
		if exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", ref).Run() == nil {
			return ref
		}
	}
	return ""
}

// pruneTrustRunArtifacts deletes every file of a run but its top-level report.json, and the folders left empty.
func pruneTrustRunArtifacts(dir string) (int64, bool, error) {
	var freed int64
	removed := false
	var folders []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		if info.IsDir() {
			folders = append(folders, path)
			return nil
		}
		if path == filepath.Join(dir, "report.json") {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		freed += info.Size()
		removed = true
		return nil
	})
	for i := len(folders) - 1; i >= 0; i-- {
		_ = os.Remove(folders[i]) // only succeeds once empty
	}
	return freed, removed, err
}

func removeTrustTree(dir string) (int64, error) {
	var size int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	return size, os.RemoveAll(dir)
}
