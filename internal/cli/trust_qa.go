package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustQAUsage = "usage: dev-trust qa [--cwd <project-root>] <task-text> | dev-trust qa [--cwd <project-root>] --feature <name> | dev-trust qa [--cwd <project-root>] --all | dev-trust qa [--cwd <project-root>] --list"

type trustQAOptions struct {
	cwd, feature, task string
	all, list          bool
}

func parseTrustQAOptions(args []string) (trustQAOptions, error) {
	opts := trustQAOptions{cwd: "."}
	selected, givenCWD := 0, false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--cwd", "--feature":
			if i+1 == len(args) || strings.TrimSpace(args[i+1]) == "" || strings.HasPrefix(args[i+1], "--") {
				return opts, usageProblem(trustQAUsage, args, arg+" requires a value")
			}
			i++
			if arg == "--cwd" {
				if givenCWD {
					return opts, usageProblem(trustQAUsage, args, "--cwd may be specified only once")
				}
				opts.cwd, givenCWD = args[i], true
				continue
			}
			opts.feature = args[i]
		case "--all":
			opts.all = true
		case "--list":
			opts.list = true
		default:
			if strings.HasPrefix(arg, "-") || strings.TrimSpace(arg) == "" {
				return opts, usageProblem(trustQAUsage, args, fmt.Sprintf("unexpected argument %q", arg))
			}
			opts.task = arg
		}
		selected++
	}
	if selected != 1 {
		return opts, usageProblem(trustQAUsage, args, "choose exactly one of a quoted task, --feature, --all, or --list")
	}
	return opts, nil
}

type trustQAReport struct {
	Schema      string        `json:"schema"`
	Request     string        `json:"request"`
	Passed      bool          `json:"passed"`
	Interrupted bool          `json:"interrupted,omitempty"`
	Flows       []trustQAFlow `json:"flows"`
}

type trustQAFlow struct {
	Feature    string               `json:"feature"`
	Drivers    []string             `json:"drivers"`
	Results    []trust.DriverResult `json:"results"`
	Recordings []string             `json:"recordings"`
	Specs      []trustQASpec        `json:"specs"`
}

type trustQASpec struct {
	Ref      string              `json:"ref"`
	ProvenBy []trust.DriverProof `json:"proven_by"`
}

func runTrustQA(args []string, stdout io.Writer) error {
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h" || args[1] == "help") {
		_, _ = fmt.Fprintln(stdout, trustQAUsage)
		return nil
	}
	opts, err := parseTrustQAOptions(args)
	if err != nil {
		return err
	}
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return err
	}
	rerun := "dev-trust " + shellWords(args)
	cfg, found, err := trust.LoadFor(root, rerun)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		return fmt.Errorf("trust qa: dev-trust is not enabled in %s", root)
	}
	featureMap, found, err := trust.LoadFeatureMap(root, cfg)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("trust qa: configure a feature_map in %s before running QA flows", trust.ConfigRelPath)
	}
	features, request, err := selectTrustQAFlows(root, opts, featureMap.Features)
	if err != nil {
		return err
	}
	byName := make(map[string]trust.DriverSpec, len(cfg.Drivers))
	for _, d := range cfg.Drivers {
		byName[d.Name] = d
	}
	report := trustQAReport{Schema: "dev-trust.qa/v1", Request: request}
	total := 0
	for _, f := range features {
		flow := trustQAFlow{Feature: f.Name, Drivers: uniqueQADrivers(f.Drivers), Results: []trust.DriverResult{}, Recordings: []string{}, Specs: []trustQASpec{}}
		for _, name := range flow.Drivers {
			if _, ok := byName[name]; !ok {
				return fmt.Errorf("trust qa: flow %q refers to an unknown driver %q; fix %s", f.Name, name, cfg.FeatureMap)
			}
		}
		if !opts.list && cfg.Environment.Defined() && !trust.ValidFeatureName(f.Name) {
			return fmt.Errorf("trust qa: flow %q cannot name an environment; use a feature name accepted by 'dev-trust env up' in %s", f.Name, cfg.FeatureMap)
		}
		total += len(flow.Drivers)
		report.Flows = append(report.Flows, flow)
	}
	for _, flow := range report.Flows {
		_, _ = fmt.Fprintf(stdout, "%s: %s\n", flow.Feature, strings.Join(flow.Drivers, ", "))
	}
	if opts.list {
		return nil
	}

	ctx, stopSignals := trustDriverContext()
	defer stopSignals()
	// Resolve all environments before running any driver so --all cannot fail
	// halfway through merely because another named environment was not started.
	states := make([]trustEnvState, len(features))
	for i, f := range features {
		states[i], err = trustDriverEnvironment(ctx, root, f.Name, cfg, stdout, "qa", rerun)
		if err != nil {
			return err
		}
	}
	stateDir, err := trustStateDir(root)
	if err != nil {
		return err
	}
	qaDir := filepath.Join(stateDir, "qa")
	if err := os.MkdirAll(qaDir, 0o700); err != nil {
		return fmt.Errorf("trust qa: create reports directory: %w", err)
	}
	artifacts, err := os.MkdirTemp(qaDir, "run-")
	if err != nil {
		return fmt.Errorf("trust qa: create run directory: %w", err)
	}

	failed := 0
	for i, f := range features {
		if ctx.Err() != nil {
			break
		}
		flow := &report.Flows[i]
		// A feature-map label need not be a safe or unique filesystem name.
		dir := filepath.Join(artifacts, fmt.Sprintf("flow-%d", i+1))
		driverSpecs := make([]trust.DriverSpec, 0, len(flow.Drivers))
		for _, name := range flow.Drivers {
			if ctx.Err() != nil {
				break
			}
			spec := byName[name]
			driverSpecs = append(driverSpecs, spec)
			result := runTrustDriver(ctx, root, f.Name, dir, cfg, states[i], spec)
			flow.Results = append(flow.Results, result)
			flow.Recordings = append(flow.Recordings, trustRecordings(result)...)
			if !result.Passed {
				failed++
			}
			printTrustDriverResult(stdout, result)
		}
		if trustUsesScenarios(cfg) {
			resetTrustStubs(root, f.Name, cfg, states[i].Ports, stdout)
		}
		flow.Specs = qaSpecCoverage(f, driverSpecs, flow.Results)
	}
	report.Interrupted = ctx.Err() != nil
	report.Passed = failed == 0 && !report.Interrupted
	if err := writeTrustDriverReport(artifacts, report); err != nil {
		return fmt.Errorf("trust qa: write report: %w", err)
	}
	_, _ = fmt.Fprintf(stdout, "QA report: %s\n", filepath.Join(artifacts, "report.json"))
	if report.Interrupted {
		return fmt.Errorf("trust qa: interrupted; drivers were stopped")
	}
	if failed > 0 {
		return fmt.Errorf("trust qa: %d of %d drivers failed", failed, total)
	}
	return nil
}

func uniqueQADrivers(names []string) []string {
	var unique []string
	for _, name := range names {
		if !slices.Contains(unique, name) {
			unique = append(unique, name)
		}
	}
	return unique
}

func selectTrustQAFlows(root string, opts trustQAOptions, features []trust.MappedFeature) ([]trust.MappedFeature, string, error) {
	var runnable []trust.MappedFeature
	for _, f := range features {
		if opts.feature == f.Name {
			if len(f.Drivers) == 0 {
				return nil, "", fmt.Errorf("trust qa: flow %q has no linked drivers", f.Name)
			}
			return []trust.MappedFeature{f}, f.Name, nil
		}
		if len(f.Drivers) > 0 {
			runnable = append(runnable, f)
		}
	}
	if opts.feature != "" {
		return nil, "", fmt.Errorf("trust qa: unknown flow %q; use 'dev-trust qa --list'", opts.feature)
	}
	if len(runnable) == 0 {
		return nil, "", fmt.Errorf("trust qa: no flows with linked drivers are configured in the feature map")
	}
	if opts.list || opts.all {
		return runnable, "--all", nil
	}
	matched, err := matchTrustQAFlow(root, opts.task, runnable)
	return matched, opts.task, err
}

// matchTrustQAFlow prefers a name mentioned in the request; otherwise the
// unique flow sharing the most distinct words in its metadata wins. Ties do
// not run any drivers.
func matchTrustQAFlow(root, task string, features []trust.MappedFeature) ([]trust.MappedFeature, error) {
	project, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer project.Close()
	specTexts := map[string]map[string]string{}
	words := qaWords(task)
	taskPhrase := " " + strings.Join(words, " ") + " "
	best := 0
	var matched []trust.MappedFeature
	for _, f := range features {
		text := []string{f.Name, f.Summary, f.Where, f.Usage}
		for _, ref := range f.Specs {
			text = append(text, ref)
			file, id, ok := strings.Cut(ref, "#")
			if !ok {
				continue
			}
			file = filepath.Clean(filepath.FromSlash(file))
			if _, loaded := specTexts[file]; !loaded {
				specTexts[file] = readQASpecTexts(project, file)
			}
			text = append(text, specTexts[file][id])
		}
		terms := map[string]bool{}
		for _, word := range qaWords(strings.Join(text, " ")) {
			terms[word] = true
		}
		score := 0
		for _, word := range words {
			if terms[word] {
				score++
				delete(terms, word)
			}
		}
		name := qaWords(f.Name)
		if len(name) > 0 && strings.Contains(taskPhrase, " "+strings.Join(name, " ")+" ") {
			score = len(words) + len(name)
		}
		if score > best {
			best, matched = score, nil
		}
		if score > 0 && score == best {
			matched = append(matched, f)
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("trust qa: no flow matches %q; use 'dev-trust qa --list' or --feature <name>", task)
	}
	if len(matched) > 1 {
		var names []string
		for _, f := range matched {
			names = append(names, f.Name)
		}
		return nil, fmt.Errorf("trust qa: %q matches multiple flows: %s; use --feature <name>", task, strings.Join(names, ", "))
	}
	return matched, nil
}

func qaWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// A mapped reference can add its own spec text to the search corpus, never
// other spec sections or files outside the project.
func readQASpecTexts(root *os.Root, file string) map[string]string {
	if !filepath.IsLocal(file) {
		return nil
	}
	info, err := root.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, err := root.ReadFile(file)
	if err != nil {
		return nil
	}
	texts := map[string]string{}
	current := ""
	for _, line := range strings.Split(string(data), "\n") {
		if ids := trust.SpecIDs([]byte(line)); len(ids) != 0 {
			current = ids[0]
		} else if strings.HasPrefix(strings.TrimSpace(line), "#") {
			current = ""
		}
		if current != "" {
			texts[current] += "\n" + line
		}
	}
	return texts
}

func qaSpecCoverage(feature trust.MappedFeature, drivers []trust.DriverSpec, results []trust.DriverResult) []trustQASpec {
	coverage := make([]trustQASpec, 0, len(feature.Specs))
	featureMap := trust.FeatureMap{Features: []trust.MappedFeature{feature}}
	for _, ref := range feature.Specs {
		file, id, ok := strings.Cut(ref, "#")
		if !ok {
			continue
		}
		proof := trust.ProveSpecs(file, []string{id}, featureMap, drivers, results, trust.UnprovenSpecs{})[0]
		coverage = append(coverage, trustQASpec{Ref: ref, ProvenBy: proof.ProvenBy})
	}
	return coverage
}
