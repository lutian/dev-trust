package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lutian/dev-trust/internal/filemerge"
	"github.com/lutian/dev-trust/internal/trust"
)

const (
	trustEvidenceUsage = "usage: dev-trust evidence --cwd <project-root> --feature <name> --spec <spec-file> [--risk <summary>] [--base-ref <ref>] [--json]"
	// trustEvidenceSchema names both the evidence --json report and the
	// evidence.json record the delivery decision reads.
	trustEvidenceSchema = "dev-trust.evidence/v1"
	trustRunTimeLayout  = "20060102T150405.000000000Z"
)

type trustEvidenceOptions struct {
	cwd, feature, spec, risk, baseRef string
	json                              bool
}

func parseTrustEvidenceOptions(args []string) (trustEvidenceOptions, bool) {
	var opts trustEvidenceOptions
	for i := 0; i < len(args); i++ {
		if args[i] == "--json" && !opts.json {
			opts.json = true
			continue
		}
		if i+1 >= len(args) {
			return opts, false
		}
		value := args[i+1]
		switch args[i] {
		case "--cwd":
			opts.cwd = value
		case "--feature":
			opts.feature = value
		case "--spec":
			opts.spec = value
		case "--risk":
			opts.risk = value
		case "--base-ref":
			opts.baseRef = value
		default:
			return opts, false
		}
		i++
	}
	if strings.TrimSpace(opts.cwd) == "" || !trust.ValidFeatureName(opts.feature) || strings.TrimSpace(opts.spec) == "" {
		return opts, false
	}
	return opts, true
}

// trustEvidence is a complete evidence package; Dir holds EVIDENCE.md,
// the PR body. Missing lists the absent parts when the package is incomplete.
type trustEvidence struct {
	Dir     string
	Missing []string
	// AwaitingApproval lists the committed weakenings the pull request
	// reviewer decides (check --approved-by).
	AwaitingApproval []string
}

// trustEvidenceRecord is evidence.json, written next to EVIDENCE.md once the
// package is complete; the delivery decision reads it instead of the
// Markdown. evidence --json prints the same shape.
type trustEvidenceRecord struct {
	Schema   string              `json:"schema"`
	Outcome  string              `json:"outcome"`
	Feature  string              `json:"feature"`
	Commit   string              `json:"commit,omitempty"`
	Spec     string              `json:"spec,omitempty"`
	Run      string              `json:"run,omitempty"`
	Evidence string              `json:"evidence,omitempty"`
	Specs    []trustEvidenceSpec `json:"specs,omitempty"`
	Missing  []string            `json:"missing"`
	// AwaitingApproval lists the committed weakenings the pull request
	// reviewer decides with --approved-by.
	AwaitingApproval []string `json:"awaiting_approval,omitempty"`
}

type trustEvidenceSpec struct {
	ID        string   `json:"id"`
	Proven    bool     `json:"proven"`
	ProvenBy  []string `json:"proven_by,omitempty"`
	Justified string   `json:"justified,omitempty"`
}

func runTrustEvidence(args []string, stdout io.Writer) error {
	opts, ok := parseTrustEvidenceOptions(args[1:])
	if !ok {
		return usageError(trustEvidenceUsage, args)
	}
	evidence, err := buildTrustEvidence(opts, stdout)
	if err != nil {
		if opts.json {
			if len(evidence.Missing) > 0 {
				_ = writeTrustJSON(stdout, trustEvidenceRecord{Schema: trustEvidenceSchema, Outcome: errorOutcome(err), Feature: opts.feature, Missing: evidence.Missing})
				return err
			}
			return writeTrustJSONFailure(stdout, trustEvidenceSchema, err, nil)
		}
		return err
	}
	if opts.json {
		record, err := readTrustEvidenceRecord(filepath.Join(evidence.Dir, "evidence.json"))
		if err != nil {
			return fmt.Errorf("%w; rerun 'dev-trust evidence --cwd %s --feature %s --spec %s --json'", err, opts.cwd, opts.feature, opts.spec)
		}
		return writeTrustJSON(stdout, record)
	}
	_, _ = fmt.Fprintf(stdout, "evidence: complete, wrote %s\n", filepath.Join(evidence.Dir, "EVIDENCE.md"))
	return nil
}

func readTrustEvidenceRecord(path string) (trustEvidenceRecord, error) {
	var record trustEvidenceRecord
	content, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(content, &record); err != nil {
		return record, fmt.Errorf("trust evidence: %s is not an evidence record: %w", path, err)
	}
	if record.Schema != trustEvidenceSchema {
		return record, fmt.Errorf("trust evidence: %s has schema %q, not %s", path, record.Schema, trustEvidenceSchema)
	}
	return record, nil
}

// buildTrustEvidence checks every mandatory part of the evidence package,
// prints each missing one, and writes the package only when none is missing.
func buildTrustEvidence(opts trustEvidenceOptions, stdout io.Writer) (trustEvidence, error) {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return trustEvidence{}, err
	}
	rerun := fmt.Sprintf("'dev-trust evidence --cwd %s --feature %s --spec %s'", root, opts.feature, opts.spec)
	runCommand := fmt.Sprintf("'dev-trust run --cwd %s --feature %s'", root, opts.feature)
	if dirty, err := gitOutput(root, "status", "--porcelain"); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: read git status: %w; rerun %s", err, rerun)
	} else if strings.TrimSpace(dirty) != "" {
		return trustEvidence{}, fmt.Errorf("trust evidence: %s has uncommitted changes, so the evidence would not match a commit; commit them, then rerun 'dev-trust run --cwd %s --feature %s' and 'dev-trust evidence --cwd %s --feature %s --spec %s'", root, root, opts.feature, root, opts.feature, opts.spec)
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return trustEvidence{}, err
	}
	if !found || !cfg.Enabled {
		return trustEvidence{}, fmt.Errorf("trust evidence: the trust layer is not enabled in %s; run 'dev-trust init --cwd %s' first", root, root)
	}
	specRel := filepath.ToSlash(filepath.Clean(opts.spec))
	specContent, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(specRel)))
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: read the spec file: %w; pass --spec with a project-relative file and rerun 'dev-trust evidence --cwd %s --feature %s --spec <spec-file>'", err, root, opts.feature)
	}
	featureMap, _, err := trust.LoadFeatureMap(root, cfg)
	if err != nil {
		return trustEvidence{}, err
	}
	unprovenContent, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.UnprovenSpecsRelPath)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return trustEvidence{}, fmt.Errorf("trust evidence: read %s: %w; fix it and rerun %s", trust.UnprovenSpecsRelPath, err, rerun)
	}
	unproven, err := trust.ParseUnprovenSpecs(unprovenContent)
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: %w; fix it and rerun %s", err, rerun)
	}

	headOut, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: resolve HEAD: %w; commit the change and rerun 'dev-trust evidence --cwd %s --feature %s --spec %s'", err, root, opts.feature, opts.spec)
	}
	head := strings.TrimSpace(headOut)
	var missing []string
	var lessons []trustLesson
	run, runDir, err := latestTrustRun(root, opts.feature)
	if err != nil {
		return trustEvidence{}, err
	}
	var results []trust.DriverResult
	switch {
	case runDir == "":
		missing = append(missing, fmt.Sprintf("a trust run of feature %s; run %s", opts.feature, runCommand))
	case run.Commit == "":
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run %s records no commit; rerun %s", filepath.Base(runDir), runCommand))
	case run.Dirty:
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run tested uncommitted changes; commit them (and add the files drivers write to .gitignore) and rerun %s", runCommand))
	case run.Commit != head:
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run tested %s, not HEAD %s; rerun %s", shortCommit(run.Commit), shortCommit(head), runCommand))
	default:
		results = run.Results
		missing = append(missing, trustManifestGaps(run, runDir, runCommand)...)
		if !run.Passed {
			var failed []string
			for _, r := range run.Results {
				if !r.Passed {
					failed = append(failed, fmt.Sprintf("%s failed: %s", r.Name, r.Detail))
				}
			}
			if run.Interrupted {
				failed = append(failed, "the run was interrupted")
			}
			missing = append(missing, fmt.Sprintf("a passing trust run; %s; fix the feature and rerun %s", strings.Join(failed, "; "), runCommand))
		}
		lessons, err = trustLessons(root, cfg, opts.baseRef)
		if err != nil {
			return trustEvidence{}, err
		}
		missing = append(missing, trustLessonGapLines(root, opts.feature, lessons)...)
		scope, err := trustChangeScope(root, cfg, opts.baseRef)
		if err != nil {
			return trustEvidence{}, err
		}
		for _, spec := range scope.Drivers {
			matched := false
			for _, result := range run.Results {
				if result.Name == spec.Name && result.Kind == spec.Kind && result.Passed {
					matched = true
				}
			}
			if spec.Kind == trust.DriverCommand && spec.UI && !matched {
				missing = append(missing, fmt.Sprintf("configured UI driver %s (%s) needs a matching passing result with both a video and a screenshot; rerun %s", spec.Name, spec.Kind, runCommand))
			}
		}
		for _, r := range run.Results {
			needsRecording := trust.NeedsRecording(r.Kind)
			for _, spec := range cfg.Drivers {
				if spec.Name == r.Name && spec.NeedsRecording() {
					needsRecording = true
				}
			}
			if needsRecording && !hasVideoAndScreenshot(r) {
				missing = append(missing, fmt.Sprintf("driver %s (%s) needs both a video and a screenshot; check its artifacts in %s and rerun %s. Media must be decodable; video validation requires ffprobe from FFmpeg on PATH", r.Name, r.Kind, runDir, runCommand))
			}
		}
	}

	ids := trust.SpecIDs(specContent)
	if len(ids) == 0 {
		missing = append(missing, fmt.Sprintf("a spec checklist; %s lists no specs such as '- S1 — ...'; write them and rerun %s", specRel, rerun))
	}
	proofs := trust.ProveSpecs(specRel, ids, featureMap, cfg.Drivers, results, unproven)
	if len(results) > 0 {
		if extra := trustUnaffectedProofs(root, cfg, opts.feature, featureMap, specRel, proofs, results); len(extra) > 0 {
			results = append(results, extra...)
			run.Results = append(run.Results, extra...)
			proofs = trust.ProveSpecs(specRel, ids, featureMap, cfg.Drivers, results, unproven)
		}
	}
	for _, p := range proofs {
		if !p.Covered() {
			missing = append(missing, fmt.Sprintf("%s is not proven: no passing test case named %s (such as '%s: ...') ran in a driver the feature map links to %s#%s; add or name that test case in a linked driver, assert what the spec states, and rerun %s, or justify it in %s", p.ID, p.ID, p.ID, specRel, p.ID, runCommand, trust.UnprovenSpecsRelPath))
		}
	}

	var check bytes.Buffer
	checkErr := runTrustCheck(root, trustOptions{json: true, baseRef: opts.baseRef, trackedOnly: true, deferCommitted: opts.baseRef == "" && !trustInCI()}, &check)
	var report trustCheckReport
	if err := json.Unmarshal(check.Bytes(), &report); err != nil {
		if checkErr != nil {
			return trustEvidence{}, checkErr
		}
		return trustEvidence{}, fmt.Errorf("trust evidence: read the trust check report: %w; rerun %s", err, rerun)
	}
	// A failing check with no violations failed for another reason, such as
	// an unusable --base-ref; it is not a clean report.
	if checkErr != nil && len(report.Violations) == 0 {
		return trustEvidence{}, checkErr
	}
	var awaiting []string
	for _, v := range report.Notices {
		if v.Outcome == trust.OutcomeAwaitingApproval {
			awaiting = append(awaiting, fmt.Sprintf("%s %s: %s", v.Path, v.Rule, v.Message))
		}
	}
	if n := len(report.Violations); n > 0 {
		var listed []string
		for _, v := range report.Violations {
			listed = append(listed, v.Path+" "+v.Rule)
		}
		noun := "violations"
		if n == 1 {
			noun = "violation"
		}
		missing = append(missing, fmt.Sprintf("a clean guardrail report; trust check reports %d guardrail %s: %s; fix them and rerun 'dev-trust check --cwd %s'", n, noun, strings.Join(listed, ", "), root))
	}
	if strings.TrimSpace(opts.risk) == "" {
		missing = append(missing, "the risk summary; pass --risk with 'Risk: none' or the high-risk items this change touches")
	}

	if len(missing) > 0 {
		if !opts.json {
			for _, m := range missing {
				_, _ = fmt.Fprintf(stdout, "missing: %s\n", m)
			}
		}
		parts := "parts are"
		if len(missing) == 1 {
			parts = "part is"
		}
		return trustEvidence{Missing: missing}, withOutcome(trust.OutcomeBlocked, fmt.Errorf("trust evidence: %d mandatory %s missing; complete them and rerun 'dev-trust evidence --cwd %s --feature %s --spec %s'", len(missing), parts, root, opts.feature, opts.spec))
	}

	markdown := renderTrustEvidence(opts.feature, head, specRel, proofs, run, runDir, lessons, trustDependencyLines(cfg.Environment), strings.TrimSpace(opts.risk))
	if len(awaiting) > 0 {
		markdown += "\n## Awaiting reviewer approval\n\n"
		for _, a := range awaiting {
			markdown += "- " + a + "\n"
		}
	}
	state, err := trustStateDir(root)
	if err != nil {
		return trustEvidence{}, err
	}
	dir := filepath.Join(state, "evidence", opts.feature, time.Now().UTC().Format(trustRunTimeLayout))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: create %s: %w; rerun %s", dir, err, rerun)
	}
	if err := os.WriteFile(filepath.Join(dir, "guardrails.json"), check.Bytes(), 0o644); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: write the guardrail report: %w; rerun %s", err, rerun)
	}
	if err := os.WriteFile(filepath.Join(dir, "EVIDENCE.md"), []byte(markdown), 0o644); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: write EVIDENCE.md: %w; rerun %s", err, rerun)
	}
	record := trustEvidenceRecord{Schema: trustEvidenceSchema, Outcome: trust.OutcomePassed, Feature: opts.feature, Commit: head, Spec: specRel, Run: runDir, Evidence: filepath.Join(dir, "EVIDENCE.md"), Specs: []trustEvidenceSpec{}, Missing: []string{}, AwaitingApproval: awaiting}
	for _, p := range proofs {
		spec := trustEvidenceSpec{ID: p.ID, Proven: len(p.ProvenBy) > 0, Justified: p.Reason}
		for _, by := range p.ProvenBy {
			spec.ProvenBy = append(spec.ProvenBy, by.Name)
		}
		record.Specs = append(record.Specs, spec)
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err == nil {
		// Written last, so its presence means the whole package is there.
		_, err = filemerge.WriteFileAtomic(filepath.Join(dir, "evidence.json"), append(encoded, '\n'), 0o644)
	}
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: write evidence.json: %w; rerun %s", err, rerun)
	}
	if !opts.json {
		for _, a := range awaiting {
			_, _ = fmt.Fprintf(stdout, "awaiting reviewer approval: %s\n", a)
		}
	}
	return trustEvidence{Dir: dir, AwaitingApproval: awaiting}, nil
}

// latestTrustRun returns the newest run report of feature, or an empty dir
// when there is none.
func latestTrustRun(root, feature string) (trustRunReport, string, error) {
	state, err := trustStateDir(root)
	if err != nil {
		return trustRunReport{}, "", err
	}
	runs := filepath.Join(state, "runs", feature)
	entries, err := os.ReadDir(runs)
	if errors.Is(err, os.ErrNotExist) {
		return trustRunReport{}, "", nil
	}
	if err != nil {
		return trustRunReport{}, "", fmt.Errorf("trust evidence: read %s: %w; fix it and rerun 'dev-trust run --cwd %s --feature %s'", runs, err, root, feature)
	}
	var names []string
	for _, e := range entries {
		if _, err := time.Parse(trustRunTimeLayout, e.Name()); e.IsDir() && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for i := len(names) - 1; i >= 0; i-- {
		dir := filepath.Join(runs, names[i])
		content, err := os.ReadFile(filepath.Join(dir, "report.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return trustRunReport{}, "", fmt.Errorf("trust evidence: read %s: %w; fix it and rerun 'dev-trust run --cwd %s --feature %s'", filepath.Join(dir, "report.json"), err, root, feature)
		}
		var report trustRunReport
		if err := json.Unmarshal(content, &report); err != nil {
			return trustRunReport{}, "", fmt.Errorf("trust evidence: %s is not a trust run report: %w; rerun 'dev-trust run --cwd %s --feature %s'", filepath.Join(dir, "report.json"), err, root, feature)
		}
		return report, dir, nil
	}
	return trustRunReport{}, "", nil
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func trustRecordings(r trust.DriverResult) []string {
	var files []string
	for _, a := range r.Artifacts {
		if trust.IsRecording(a) {
			files = append(files, a)
		}
	}
	return files
}

func hasVideoAndScreenshot(r trust.DriverResult) bool {
	video, screenshot := false, false
	for _, file := range trustRecordings(r) {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		switch strings.ToLower(filepath.Ext(file)) {
		case ".webm", ".mp4", ".mov":
			video = video || decodableTrustVideo(file)
		case ".png", ".jpg", ".jpeg", ".gif":
			screenshot = screenshot || decodableTrustImage(file)
		}
	}
	return video && screenshot
}

func decodableTrustVideo(file string) bool {
	format := "mov"
	if strings.EqualFold(filepath.Ext(file), ".webm") {
		format = "matroska"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-f", format, "-count_frames", "-select_streams", "v:0", "-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", file).CombinedOutput()
	frames, parseErr := strconv.Atoi(strings.TrimSpace(string(out)))
	return err == nil && parseErr == nil && frames > 0
}

func decodableTrustImage(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(io.LimitReader(f, 64<<20))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || uint64(cfg.Width)*uint64(cfg.Height) > 64<<20 {
		return false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false
	}
	_, _, err = image.Decode(io.LimitReader(f, 64<<20))
	return err == nil
}

func renderTrustEvidence(feature, commit, specRel string, proofs []trust.SpecProof, run trustRunReport, runDir string, lessons []trustLesson, dependencies []string, risk string) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Evidence: %s", feature)
	w("")
	w("Commit `%s`. Built by `dev-trust evidence`; merging stays with a human.", commit)
	w("")
	w("## Specs (%s)", specRel)
	w("")
	for _, p := range proofs {
		if len(p.ProvenBy) > 0 {
			var by []string
			for _, r := range p.ProvenBy {
				cases := make([]string, len(r.Cases))
				for i, c := range r.Cases {
					cases[i] = strconv.Quote(c)
				}
				by = append(by, fmt.Sprintf("%s (%s): %s", r.Name, r.Kind, strings.Join(cases, ", ")))
			}
			w("- [x] %s — proven by %s", p.ID, strings.Join(by, "; "))
		} else {
			w("- [x] %s — not drivable: %s", p.ID, p.Reason)
		}
	}
	w("")
	w("## Feedback loop")
	w("")
	w("Run `%s`: PASS", filepath.Base(runDir))
	w("")
	w("| Driver | Kind | Result | Time |")
	w("| --- | --- | --- | --- |")
	for _, r := range run.Results {
		name := r.Name
		if len(r.Scenarios) > 0 {
			var picked []string
			for dep, scenario := range r.Scenarios {
				picked = append(picked, dep+": "+scenario)
			}
			sort.Strings(picked)
			name += " (scenario " + strings.Join(picked, ", ") + ")"
		}
		result := "PASS"
		if r.ReusedCommit != "" {
			result = fmt.Sprintf("PASS (reused from %s)", shortCommit(r.ReusedCommit))
		}
		w("| %s | %s | %s | %.1fs |", name, r.Kind, result, r.Seconds)
	}
	w("")
	w("## Run manifest")
	w("")
	if run.Manifest != nil {
		w("| File | SHA-256 |")
		w("| --- | --- |")
		for _, d := range run.Manifest.Inputs {
			w("| `%s` (input) | `%s` |", d.Path, d.SHA256)
		}
		for _, d := range run.Manifest.Artifacts {
			w("| `%s` | `%s` |", d.Path, d.SHA256)
		}
		w("")
	}
	w("## Bugs found and their lessons")
	w("")
	if len(lessons) == 0 {
		w("No trust run on this branch found a bug.")
	}
	for _, l := range lessons {
		w("- run `%s` of feature %s (commit `%s`): %s. Lesson: test %s; skill %s", l.Run, l.Feature, shortCommit(l.Commit), strings.Join(l.Bugs, "; "), trustCodeList(l.Tests), trustCodeList(l.Skills))
	}
	w("")
	w("## Recordings")
	w("")
	recorded := false
	for _, r := range run.Results {
		var rel []string
		for _, f := range trustRecordings(r) {
			if p, err := filepath.Rel(runDir, f); err == nil {
				f = filepath.ToSlash(p)
			}
			rel = append(rel, "`"+f+"`")
		}
		if len(rel) > 0 {
			recorded = true
			w("- %s: %s", r.Name, strings.Join(rel, ", "))
		}
	}
	if recorded {
		w("")
		w("Paths are relative to the run folder. In CI they are in the `dev-trust-evidence` artifact.")
	} else {
		w("No driver of this change has screens to record.")
	}
	w("")
	if len(dependencies) > 0 {
		w("## Dependencies")
		w("")
		for _, line := range dependencies {
			w("%s", line)
		}
		w("")
	}
	w("## Guardrails")
	w("")
	w("trust check: 0 guardrail violations")
	w("")
	w("## Risk")
	w("")
	w("%s", risk)
	return b.String()
}

func trustCodeList(files []string) string {
	quoted := make([]string, len(files))
	for i, f := range files {
		quoted[i] = "`" + f + "`"
	}
	return strings.Join(quoted, ", ")
}

// trustUnaffectedProofs returns, for the specs the run does not prove, the
// newest reusable passing results of their linked drivers that the run did
// not include. Reuse decides it: a driver the change affects since that
// result, a dirty or unchecked run, or changed artifacts give nothing.
func trustUnaffectedProofs(root string, cfg trust.Config, feature string, featureMap trust.FeatureMap, specRel string, proofs []trust.SpecProof, results []trust.DriverResult) []trust.DriverResult {
	ran := map[string]bool{}
	for _, r := range results {
		ran[r.Name] = true
	}
	wanted := map[string]bool{}
	for _, p := range proofs {
		if p.Covered() {
			continue
		}
		for _, name := range specDrivers(featureMap, specRel+"#"+p.ID) {
			if !ran[name] {
				wanted[name] = true
			}
		}
	}
	var specs []trust.DriverSpec
	for _, spec := range cfg.Drivers {
		if wanted[spec.Name] {
			specs = append(specs, spec)
		}
	}
	if len(specs) == 0 {
		return nil
	}
	reusable := trustReusableResults(root, cfg, feature, specs)
	var extra []trust.DriverResult
	for _, spec := range specs {
		if reuse, ok := reusable[spec.Name]; ok {
			r := reuse.Result
			r.ReusedFrom, r.ReusedCommit = filepath.Base(reuse.RunDir), reuse.Commit
			extra = append(extra, r)
		}
	}
	return extra
}
