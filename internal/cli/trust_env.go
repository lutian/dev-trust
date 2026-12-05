package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustEnvUsage = "usage: dev-trust env up --cwd <project-root> --feature <name> [--json] | dev-trust env down --cwd <project-root> --feature <name>"

// trustEnvReport is what env up --json prints.
type trustEnvReport struct {
	Schema  string            `json:"schema"`
	Outcome string            `json:"outcome"`
	Feature string            `json:"feature"`
	Project string            `json:"project"`
	Ports   map[string]string `json:"ports"`
}

var trustCompose = func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

var projectSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type trustEnvState struct {
	Schema  string `json:"schema"`
	Feature string `json:"feature"`
	Project string `json:"project"`
	Compose string `json:"compose"`
	// Files are every compose file of the project: the app's, then the
	// generated dependencies file. Older states only have Compose.
	Files []string          `json:"files,omitempty"`
	Ports map[string]string `json:"ports"`
	// Build fingerprints the compose build contexts the images were built
	// from; run rebuilds when it no longer matches the working tree.
	Build string `json:"build,omitempty"`
}

func (s trustEnvState) composeFiles() []string {
	if len(s.Files) > 0 {
		return s.Files
	}
	if s.Compose != "" {
		return []string{s.Compose}
	}
	return nil
}

func composeFileArgs(files []string) []string {
	var args []string
	for _, f := range files {
		args = append(args, "-f", f)
	}
	return args
}

func runTrustEnv(args []string, stdout io.Writer) error {
	// env up takes --json in any flag position; the other flags keep their
	// order. Usage errors diagnose the arguments as given.
	given, asJSON := args, false
	if len(args) > 1 && args[1] == "up" {
		kept := []string{args[0], args[1]}
		for i := 2; i < len(args); i++ {
			afterValueFlag := args[i-1] == "--cwd" || args[i-1] == "--feature"
			if args[i] == "--json" && !asJSON && !afterValueFlag {
				asJSON = true
				continue
			}
			kept = append(kept, args[i])
		}
		args = kept
	}
	if len(args) != 6 || (args[1] != "up" && args[1] != "down") || args[2] != "--cwd" || strings.TrimSpace(args[3]) == "" || args[4] != "--feature" || !trust.ValidFeatureName(args[5]) {
		return usageError(trustEnvUsage, given)
	}
	root, err := trustProjectRoot(args[3])
	if err != nil {
		return err
	}
	if args[1] == "up" && asJSON {
		state, err := trustEnvUp(root, args[5], io.Discard)
		if err != nil {
			return writeTrustJSONFailure(stdout, "dev-trust.env/v1", err, nil)
		}
		return writeTrustJSON(stdout, trustEnvReport{Schema: "dev-trust.env/v1", Outcome: trust.OutcomePassed, Feature: state.Feature, Project: state.Project, Ports: state.Ports})
	}
	if args[1] == "up" {
		_, err := trustEnvUp(root, args[5], stdout)
		return err
	}
	return trustEnvDown(root, args[5], stdout)
}

func trustStateDir(root string) (string, error) {
	dir, err := gitOutput(root, "rev-parse", "--git-path", "dev-trust")
	if err != nil {
		return "", fmt.Errorf("trust: resolve git directory: %w; rerun 'dev-trust status --cwd %s'", err, root)
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}

func trustEnvStatePath(root, feature string) (string, error) {
	dir, err := trustStateDir(root)
	return filepath.Join(dir, "env", feature+".json"), err
}

func readTrustEnvState(root, feature string) (trustEnvState, bool, error) {
	path, err := trustEnvStatePath(root, feature)
	if err != nil {
		return trustEnvState{}, false, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return trustEnvState{}, false, nil
	}
	if err != nil {
		return trustEnvState{}, false, fmt.Errorf("trust env: read %s: %w; rerun 'dev-trust env down --cwd %s --feature %s'", path, err, root, feature)
	}
	var state trustEnvState
	if err := json.Unmarshal(content, &state); err != nil {
		return trustEnvState{}, false, fmt.Errorf("trust env: parse %s: %w; remove it and rerun 'dev-trust env up --cwd %s --feature %s'", path, err, root, feature)
	}
	return state, true, nil
}

// trustEnvProject names the Compose project after the repository folder, a
// short hash of its path (two clones with the same folder name never share a
// project), and the feature.
func trustEnvProject(root, feature string) string {
	slug := strings.Trim(projectSlugPattern.ReplaceAllString(strings.ToLower(filepath.Base(root)), "-"), "-")
	if slug == "" {
		slug = "project"
	}
	sum := sha256.Sum256([]byte(root))
	suffix := "-" + hex.EncodeToString(sum[:])[:6] + "-" + feature
	if limit := 63 - len("gtrust-") - len(suffix); len(slug) > limit {
		slug = strings.TrimRight(slug[:limit], "-")
	}
	return "gtrust-" + slug + suffix
}

// freePorts holds every listener until all ports are chosen, so no two
// variables get the same port. Another process can still take a port before
// Compose binds it; then up fails and removes the partial project.
func freePorts(names []string) (map[string]string, error) {
	ports := map[string]string{}
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()
	for _, name := range names {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("allocate a port for %s: %w", name, err)
		}
		listeners = append(listeners, listener)
		ports[name] = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	}
	return ports, nil
}

// composeDown removes the project with its compose file when it still exists,
// so named volumes are removed too. Without the file it removes the project by
// name from an empty directory, so no other compose file is loaded instead.
func composeDown(root string, state trustEnvState) ([]byte, error) {
	files := state.composeFiles()
	usable := len(files) > 0
	for _, f := range files {
		if info, err := os.Stat(f); err != nil || !info.Mode().IsRegular() {
			usable = false
		}
	}
	if usable {
		args := append(append([]string{"compose", "-p", state.Project}, composeFileArgs(files)...), "down", "-v", "--remove-orphans")
		return trustCompose(context.Background(), root, trustEnvVars(state), args...)
	}
	empty, err := os.MkdirTemp("", "gtrust-down-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(empty)
	return trustCompose(context.Background(), empty, trustEnvVars(state), "compose", "-p", state.Project, "down", "-v", "--remove-orphans")
}

func trustEnvVars(state trustEnvState) []string {
	vars := []string{"TRUST_FEATURE=" + state.Feature}
	for _, key := range sortedKeys(state.Ports) {
		vars = append(vars, key+"="+state.Ports[key])
	}
	return vars
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func trustEnvUp(root, feature string, stdout io.Writer) (trustEnvState, error) {
	cfg, found, err := trust.LoadFor(root, fmt.Sprintf("dev-trust env up --cwd %s --feature %s", root, feature))
	if err != nil {
		return trustEnvState{}, err
	}
	if !found || !cfg.Enabled || !cfg.Environment.Defined() {
		return trustEnvState{}, fmt.Errorf("trust env: no environment.compose or environment.dependencies in %s; add them and rerun 'dev-trust env up --cwd %s --feature %s'", trust.ConfigRelPath, root, feature)
	}
	if _, up, err := readTrustEnvState(root, feature); err != nil || up {
		if err != nil {
			return trustEnvState{}, err
		}
		return trustEnvState{}, fmt.Errorf("trust env: %s is already up; run 'dev-trust env down --cwd %s --feature %s' first", feature, root, feature)
	}
	state := trustEnvState{
		Schema:  "dev-trust.env/v1",
		Feature: feature,
		Project: trustEnvProject(root, feature),
	}
	if cfg.Environment.Compose != "" {
		state.Compose = filepath.Join(root, filepath.FromSlash(cfg.Environment.Compose))
		state.Files = append(state.Files, state.Compose)
	}
	deps, err := writeTrustDepsCompose(root, feature, cfg.Environment)
	if err != nil {
		return trustEnvState{}, err
	}
	if deps != "" {
		state.Files = append(state.Files, deps)
	}
	ports, err := freePorts(cfg.Environment.PortVars())
	if err != nil {
		return trustEnvState{}, fmt.Errorf("trust env: %w; rerun 'dev-trust env up --cwd %s --feature %s'", err, root, feature)
	}
	state.Ports = ports
	if state.Build, err = trustBuildFingerprint(root, state.Files); err != nil {
		return trustEnvState{}, fmt.Errorf("trust env: hash the image build contexts: %w; rerun 'dev-trust env up --cwd %s --feature %s'", err, root, feature)
	}
	upArgs := append(append([]string{"compose", "-p", state.Project}, composeFileArgs(state.Files)...), "up", "-d", "--wait", "--build")
	if out, err := trustCompose(context.Background(), root, trustEnvVars(state), upArgs...); err != nil {
		_, _ = composeDown(root, state)
		return trustEnvState{}, fmt.Errorf("trust env: docker compose up failed: %w\n%s\nthe partial environment was removed; fix it and rerun 'dev-trust env up --cwd %s --feature %s'", err, strings.TrimSpace(string(out)), root, feature)
	}
	// Ctrl-C while the stubs start must still reach the composeDown below.
	waitCtx, stopWait := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = waitForTrustStubs(waitCtx, cfg.Environment, state.Ports)
	stopWait()
	if err != nil {
		_, _ = composeDown(root, state)
		return trustEnvState{}, fmt.Errorf("trust env: %w; the environment was removed; check the stub's logs and rerun 'dev-trust env up --cwd %s --feature %s'", err, root, feature)
	}
	if err := writeTrustEnvState(root, state); err != nil {
		if _, downErr := composeDown(root, state); downErr != nil {
			return trustEnvState{}, fmt.Errorf("%w; removing the started project also failed: %v; run 'docker compose -p %s down -v'", err, downErr, state.Project)
		}
		return trustEnvState{}, fmt.Errorf("%w; the started project was removed; fix it and rerun 'dev-trust env up --cwd %s --feature %s'", err, root, state.Feature)
	}
	_, _ = fmt.Fprintf(stdout, "trust env: %s up as %s\n", feature, state.Project)
	for _, key := range sortedKeys(state.Ports) {
		_, _ = fmt.Fprintf(stdout, "  %s=%s\n", key, state.Ports[key])
	}
	return state, nil
}

func writeTrustEnvState(root string, state trustEnvState) error {
	path, err := trustEnvStatePath(root, state.Feature)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(state, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path, append(encoded, '\n'), 0o644)
	}
	if err != nil {
		return fmt.Errorf("trust env: record %s: %w; run 'dev-trust env down --cwd %s --feature %s' and retry", path, err, root, state.Feature)
	}
	return nil
}

func trustEnvDown(root, feature string, stdout io.Writer) error {
	state, up, err := readTrustEnvState(root, feature)
	if err != nil {
		return err
	}
	if !up {
		_, _ = fmt.Fprintf(stdout, "trust env: %s is not up\n", feature)
		return nil
	}
	if out, err := composeDown(root, state); err != nil {
		return fmt.Errorf("trust env: docker compose down failed: %w\n%s\nrerun 'dev-trust env down --cwd %s --feature %s'", err, strings.TrimSpace(string(out)), root, feature)
	}
	path, err := trustEnvStatePath(root, feature)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil {
		return fmt.Errorf("trust env: remove %s state: %w; rerun 'dev-trust env down --cwd %s --feature %s'", feature, err, root, feature)
	}
	_, _ = fmt.Fprintf(stdout, "trust env: %s down\n", feature)
	return nil
}

type trustRunReport struct {
	Schema  string `json:"schema"`
	Feature string `json:"feature"`
	// Commit and Dirty say what code the run tested: HEAD, plus whether the
	// working tree had uncommitted or untracked changes.
	Commit  string `json:"commit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Passed  bool   `json:"passed"`
	Outcome string `json:"outcome,omitempty"`
	// Base and Drivers record a scoped run (--changed or --base-ref): the
	// base the change was measured against and the drivers it selected.
	Base        string               `json:"base,omitempty"`
	Drivers     []string             `json:"drivers,omitempty"`
	Interrupted bool                 `json:"interrupted,omitempty"`
	Artifacts   string               `json:"artifacts"`
	Results     []trust.DriverResult `json:"results"`
	Manifest    *trustRunManifest    `json:"manifest,omitempty"`
	// EnvBuild is the build fingerprint of the environment the drivers ran
	// against, checked against the tree first; empty without an environment.
	EnvBuild string `json:"env_build,omitempty"`
}

func runTrustRun(root string, opts trustOptions, stdout io.Writer) error {
	feature, jsonOutput := opts.feature, opts.json
	// scopeFlags keeps the scope of this run in every rerun it suggests.
	scopeFlags := ""
	if opts.changed {
		scopeFlags += " --changed"
	}
	if opts.baseRef != "" {
		scopeFlags += " --base-ref " + shellWord(opts.baseRef)
	}
	rerun := fmt.Sprintf("dev-trust run --cwd %s --feature %s%s", root, feature, scopeFlags)
	cfg, found, err := trust.LoadFor(root, rerun)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled || len(cfg.Drivers) == 0 {
		return fmt.Errorf("trust run: no drivers in %s; add drivers and rerun '%s'", trust.ConfigRelPath, rerun)
	}
	drivers := cfg.Drivers
	scopeBase := ""
	if opts.changed || opts.baseRef != "" {
		scope, err := trustChangeScope(root, cfg, opts.baseRef)
		if err != nil {
			return fmt.Errorf("trust run: %w; fix it and rerun '%s'", err, rerun)
		}
		drivers, scopeBase = scope.Drivers, scope.Base
		if len(drivers) == 0 {
			if jsonOutput {
				return writeTrustJSON(stdout, trustRunSkipped{Schema: "dev-trust.run/v1", Feature: feature, Passed: true, Outcome: trust.OutcomeSkipped, Base: scope.Base, Drivers: []string{}, Results: []trust.DriverResult{}})
			}
			_, _ = fmt.Fprintf(stdout, "trust run: no driver is affected by the change since %s; nothing to run\n", shortCommit(scope.Base))
			return nil
		}
	}
	state, err := trustDriverEnvironment(context.Background(), root, feature, cfg, stdout, "run", rerun)
	if err != nil {
		return err
	}
	stateDir, err := trustStateDir(root)
	if err != nil {
		return err
	}
	artifacts := filepath.Join(stateDir, "runs", feature, time.Now().UTC().Format(trustRunTimeLayout))
	report := trustRunReport{Schema: "dev-trust.run/v1", Feature: feature, Passed: true, Artifacts: artifacts, Base: scopeBase, EnvBuild: state.Build}
	if opts.changed || opts.baseRef != "" {
		for _, spec := range drivers {
			report.Drivers = append(report.Drivers, spec.Name)
		}
	}
	// Record what the drivers test, so evidence can tie this run to a commit.
	if head, err := gitOutput(root, "rev-parse", "HEAD"); err == nil {
		report.Commit = strings.TrimSpace(head)
	}
	if status, err := gitOutput(root, "status", "--porcelain"); err != nil || strings.TrimSpace(status) != "" {
		report.Dirty = true
	}
	// The branch keeps a failure tied to this work after an amend or rebase
	// rewrites the commit.
	if branch, err := gitOutput(root, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		report.Branch = strings.TrimSpace(branch)
	}
	failed := 0
	ctx, stopSignals := trustDriverContext()
	defer stopSignals()
	// Until the run ends, the report on disk says it did not finish, so a
	// run that is killed still records the drivers that failed before.
	writeUnfinished := func() error {
		unfinished := report
		unfinished.Passed, unfinished.Interrupted = false, true
		// A run killed mid-way never writes its final report, so this one
		// records the manifest of the drivers that finished: their passes
		// stay reusable.
		unfinished.Manifest = trustRunManifestFor(root, cfg, drivers, artifacts, unfinished.Results)
		return writeTrustRunReport(artifacts, unfinished)
	}
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return fmt.Errorf("trust run: create %s: %w; rerun '%s'", artifacts, err, rerun)
	}
	if err := writeUnfinished(); err != nil {
		return fmt.Errorf("trust run: write report: %w; rerun '%s'", err, rerun)
	}
	reusable := map[string]trustReusable{}
	if !opts.fresh {
		reusable = trustReusableResults(root, cfg, feature, drivers)
	}
	interrupted := false
	for _, spec := range drivers {
		if ctx.Err() != nil {
			interrupted = true
			break
		}
		if reuse, found := reusable[spec.Name]; found {
			if result, err := trustReuseResult(reuse, artifacts); err == nil {
				report.Results = append(report.Results, result)
				if err := writeUnfinished(); err != nil {
					return fmt.Errorf("trust run: write report: %w; rerun '%s'", err, rerun)
				}
				if !jsonOutput {
					_, _ = fmt.Fprintf(stdout, "REUSED %s (%s) from %s\n", result.Name, result.Kind, shortCommit(result.ReusedCommit))
				}
				continue
			}
		}
		result := runTrustDriver(ctx, root, feature, artifacts, cfg, state, spec)
		report.Results = append(report.Results, result)
		if !result.Passed {
			failed++
			report.Passed = false
		}
		if err := writeUnfinished(); err != nil {
			return fmt.Errorf("trust run: write report: %w; rerun '%s'", err, rerun)
		}
		if !jsonOutput {
			printTrustDriverResult(stdout, result)
		}
	}
	if trustUsesScenarios(cfg) {
		resetTrustStubs(root, feature, cfg, state.Ports, stdout)
	}
	if interrupted || ctx.Err() != nil {
		interrupted = true
		report.Interrupted = true
		report.Passed = false
	}
	report.Outcome = trust.OutcomePassed
	if !report.Passed {
		report.Outcome = trust.OutcomeFailed
	}
	report.Manifest = trustRunManifestFor(root, cfg, drivers, artifacts, report.Results)
	if err := writeTrustRunReport(artifacts, report); err != nil {
		return fmt.Errorf("trust run: write report: %w; rerun '%s'", err, rerun)
	}
	if jsonOutput {
		compact, _ := json.Marshal(report)
		_, _ = fmt.Fprintf(stdout, "%s\n", compact)
	} else {
		_, _ = fmt.Fprintf(stdout, "artifacts: %s\n", artifacts)
	}
	if interrupted {
		return fmt.Errorf("trust run: interrupted after %d of %d drivers; drivers were stopped; rerun '%s'", len(report.Results), len(drivers), rerun)
	}
	if failed > 0 {
		return fmt.Errorf("trust run: %d of %d drivers failed; fix the feature and rerun '%s'", failed, len(drivers), rerun)
	}
	return nil
}

// trustDriverEnvironment binds a driver run to the named local environment
// and checks that its images still match the working tree.
func trustDriverEnvironment(ctx context.Context, root, feature string, cfg trust.Config, stdout io.Writer, command, rerun string) (trustEnvState, error) {
	if !cfg.Environment.Defined() {
		return trustEnvState{Feature: feature, Ports: map[string]string{}}, nil
	}
	// Callers must validate a name before using it as an environment state path.
	current, up, err := readTrustEnvState(root, feature)
	if err != nil {
		return trustEnvState{}, err
	}
	if !up {
		return trustEnvState{}, fmt.Errorf("trust %s: the %s environment is not up; run 'dev-trust env up --cwd %s --feature %s' first, then rerun '%s'", command, feature, root, feature, rerun)
	}
	if err := ensureTrustEnvCurrent(ctx, root, &current, stdout, rerun); err != nil {
		return trustEnvState{}, err
	}
	return current, nil
}

// trustDriverContext forwards the first interrupt to drivers in their own
// process groups and restores default handling for a second interrupt.
func trustDriverContext() (context.Context, context.CancelFunc) {
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stopSignals()
	}()
	return ctx, stopSignals
}

func runTrustDriver(ctx context.Context, root, feature, artifacts string, cfg trust.Config, state trustEnvState, spec trust.DriverSpec) trust.DriverResult {
	if trustUsesScenarios(cfg) {
		if err := selectTrustScenarios(ctx, root, feature, cfg, state.Ports, spec.Scenarios); err != nil {
			// The driver marks interrupts itself once it has started.
			return trust.DriverResult{Name: spec.Name, Kind: spec.Kind, Detail: err.Error(), Scenarios: spec.Scenarios, Interrupted: ctx.Err() != nil}
		}
	}
	env := map[string]string{}
	for _, kv := range trustEnvVars(state) {
		key, value, _ := strings.Cut(kv, "=")
		env[key] = value
	}
	result := trust.RunDriver(ctx, trust.RunRequest{Root: root, ArtifactDir: artifacts, Env: env, Spec: spec})
	result.Scenarios = spec.Scenarios
	return result
}

func printTrustDriverResult(stdout io.Writer, result trust.DriverResult) {
	if result.Passed {
		_, _ = fmt.Fprintf(stdout, "PASS %s (%s) %.1fs\n", result.Name, result.Kind, result.Seconds)
	} else {
		_, _ = fmt.Fprintf(stdout, "FAIL %s (%s): %s\n", result.Name, result.Kind, result.Detail)
	}
}

// trustRunSkipped is what run --json prints when the change affects no
// driver: nothing ran, against which base, and the (empty) selection.
type trustRunSkipped struct {
	Schema  string               `json:"schema"`
	Feature string               `json:"feature"`
	Passed  bool                 `json:"passed"`
	Outcome string               `json:"outcome"`
	Base    string               `json:"base"`
	Drivers []string             `json:"drivers"`
	Results []trust.DriverResult `json:"results"`
}

func writeTrustRunReport(dir string, report trustRunReport) error {
	return writeTrustDriverReport(dir, report)
}

// writeTrustDriverReport replaces dir/report.json in one rename, so a reader
// never sees half a report.
func writeTrustDriverReport(dir string, report any) error {
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".report.json.tmp")
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "report.json"))
}
