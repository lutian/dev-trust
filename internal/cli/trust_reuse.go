package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustReusable is a passing result of an earlier run that still proves the
// current tree: nothing the driver depends on changed since Commit.
type trustReusable struct {
	Result trust.DriverResult
	RunDir string
	Commit string
}

// trustReusableResults returns, by driver name, the earlier passing results
// of feature that run can reuse instead of running the driver again. Only
// the newest earlier result of each driver counts, so a newer failure is
// never hidden by an older pass. A result is reusable when its run tested a
// commit of HEAD's history without uncommitted changes, its artifacts still
// match its manifest, and the change from that commit to the current tree
// does not affect the driver by the rule --changed uses.
func trustReusableResults(root string, cfg trust.Config, feature string, drivers []trust.DriverSpec) map[string]trustReusable {
	reusable := map[string]trustReusable{}
	state, err := trustStateDir(root)
	if err != nil {
		return reusable
	}
	runsDir := filepath.Join(state, "runs", feature)
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return reusable
	}
	var names []string
	for _, e := range entries {
		if _, err := time.Parse(trustRunTimeLayout, e.Name()); e.IsDir() && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	pending := map[string]trust.DriverSpec{}
	for _, spec := range drivers {
		pending[spec.Name] = spec
	}
	affectedSince := map[string]map[string]bool{}
	for _, name := range names {
		if len(pending) == 0 {
			break
		}
		dir := filepath.Join(runsDir, name)
		content, err := os.ReadFile(filepath.Join(dir, "report.json"))
		if err != nil {
			continue
		}
		var run trustRunReport
		if err := json.Unmarshal(content, &run); err != nil {
			continue
		}
		var candidates []trust.DriverResult
		for _, r := range run.Results {
			if _, wanted := pending[r.Name]; wanted {
				candidates = append(candidates, r)
			}
		}
		if len(candidates) == 0 {
			continue
		}
		// A run against an environment its images were not checked for may
		// have tested old images, so it proves nothing about its commit.
		envChecked := !cfg.Environment.Defined() || run.EnvBuild != "" || !trustEnvBuilds(root, cfg)
		reliable := run.Commit != "" && !run.Dirty && envChecked && run.Manifest != nil && len(trustManifestGaps(run, dir, "")) == 0 &&
			exec.Command("git", "-C", root, "merge-base", "--is-ancestor", run.Commit, "HEAD").Run() == nil
		var affected map[string]bool
		if reliable {
			cached, seen := affectedSince[run.Commit]
			if !seen {
				cached = trustAffectedSince(root, cfg, run.Commit)
				affectedSince[run.Commit] = cached
			}
			affected = cached
		}
		for _, r := range candidates {
			// A run that proves no commit (dirty, or killed before it
			// recorded a manifest) cannot vouch for a pass, so its passes
			// leave the driver to an older reliable run. Its failures still
			// hide every older pass.
			if !reliable && r.Passed && !r.Interrupted {
				continue
			}
			spec := pending[r.Name]
			delete(pending, r.Name)
			if !reliable || affected == nil || affected[r.Name] || !r.Passed || r.Interrupted || r.Kind != spec.Kind {
				continue
			}
			reusable[r.Name] = trustReusable{Result: r, RunDir: dir, Commit: run.Commit}
		}
	}
	return reusable
}

// trustAffectedSince names the drivers the change from commit to the
// current tree affects, or returns nil when every driver must run again: the
// change cannot be measured, or it touches a file that can change any
// driver's behavior (see trustChangeIsMapped).
func trustAffectedSince(root string, cfg trust.Config, commit string) map[string]bool {
	scope, err := trustChangeScope(root, cfg, commit)
	if err != nil || !scope.Scoped || !trustChangeIsMapped(root, cfg, commit, scope) {
		return nil
	}
	affected := map[string]bool{}
	for _, spec := range scope.Drivers {
		affected[spec.Name] = true
	}
	return affected
}

// trustReuseResult copies the reused result's artifacts into runDir, so the
// new run holds every file its manifest records, and marks where the result
// came from. A result reused before keeps the run and commit it first ran in.
func trustReuseResult(reuse trustReusable, runDir string) (trust.DriverResult, error) {
	result := reuse.Result
	result.Artifacts = nil
	for _, artifact := range reuse.Result.Artifacts {
		rel, err := filepath.Rel(reuse.RunDir, artifact)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			result.Artifacts = append(result.Artifacts, artifact)
			continue
		}
		target := filepath.Join(runDir, rel)
		if err := copyTrustArtifact(artifact, target); err != nil {
			return trust.DriverResult{}, fmt.Errorf("copy %s: %w", artifact, err)
		}
		result.Artifacts = append(result.Artifacts, target)
	}
	if result.Artifacts == nil {
		result.Artifacts = []string{}
	}
	if result.ReusedFrom == "" {
		result.ReusedFrom, result.ReusedCommit = filepath.Base(reuse.RunDir), reuse.Commit
	}
	return result, nil
}

func copyTrustArtifact(source, target string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return filepath.Walk(source, func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return err
			}
			rel, err := filepath.Rel(source, p)
			if err != nil {
				return err
			}
			return copyTrustArtifact(p, filepath.Join(target, rel))
		})
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// trustChangeIsMapped reports whether every file changed since commit either
// lies in a feature path of the map now or at commit, which AffectedDrivers
// measures per driver, or cannot change what a driver does: a Markdown file
// (docs, specs, skills), dev-trust's bookkeeping files, or trust.yaml when
// only sections that do not run drivers changed. Any other file (shared code
// outside the map, go.mod, a lockfile, a Dockerfile, a stub recording) may
// change any driver, so reuse stops.
func trustChangeIsMapped(root string, cfg trust.Config, commit string, scope trustScope) bool {
	for _, file := range scope.Changed {
		switch {
		case scope.FeatureMap.CoversFile(file) || scope.BaseFeatureMap.CoversFile(file):
		case trustInertFile(cfg, file):
		case trustDriverFlowFile(cfg, file):
			// A driver's own flow file affects only that driver; the scope
			// already lists it, as --changed does.
		case file == trust.ConfigRelPath:
			content, err := gitOutput(root, "show", commit+":"+trust.ConfigRelPath)
			if err != nil {
				return false
			}
			before, err := trust.ParseConfig([]byte(content))
			if err != nil || !trust.RunSettingsEqual(before, cfg) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// trustInertFile reports whether a change to file cannot change what any
// driver does: dev-trust's own records and maps, eval records, and Markdown.
func trustInertFile(cfg trust.Config, file string) bool {
	inert := map[string]bool{
		trust.BaselineRelPath:      true,
		trust.UnprovenSpecsRelPath: true,
		trust.TestChangesRelPath:   true,
		trust.EvalResumeRelPath:    true,
	}
	for _, rel := range []string{cfg.FeatureMap, cfg.Architecture} {
		if rel != "" {
			inert[path.Clean(rel)] = true
		}
	}
	return inert[file] || strings.HasPrefix(file, trust.EvalRecordsRelPath+"/") ||
		strings.EqualFold(path.Ext(file), ".md") || strings.EqualFold(path.Ext(file), ".mdx")
}

// trustDriverFlowFile reports whether file is the flow file of a configured
// driver. Files a flow includes are not, so a shared subflow still makes
// every driver run again.
func trustDriverFlowFile(cfg trust.Config, file string) bool {
	for _, d := range cfg.Drivers {
		if d.Flow != "" && path.Clean(d.Flow) == file {
			return true
		}
	}
	return false
}

// trustEnvBuilds reports whether the configured environment builds an image
// from the project, so its runs must record the build they tested.
func trustEnvBuilds(root string, cfg trust.Config) bool {
	if cfg.Environment.Compose == "" {
		return false
	}
	return len(trustBuildContexts([]string{filepath.Join(root, filepath.FromSlash(cfg.Environment.Compose))})) > 0
}
