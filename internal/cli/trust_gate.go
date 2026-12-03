package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustGateUsage = "usage: dev-trust gate --cwd <project-root> --feature <name> [--base-ref <ref>] [--approved-by <login>]"

// runTrustGate is the delivery gate CI runs after the drivers: the latest run
// of --feature passed on this exact commit, covers every driver the change
// affects, still holds the artifacts its manifest recorded, and proves every
// spec those drivers' features link by a named passing case (or the unproven specs file justifies it). With
// --approved-by, each spec justified by an entry the base does not have is
// reported as accepted by that reviewer; nothing else changes.
func runTrustGate(args []string, stdout io.Writer) error {
	var cwd, feature, baseRef, approvedBy string
	for i := 1; i < len(args); i++ {
		if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
			return usageError(trustGateUsage, args)
		}
		switch {
		case args[i] == "--cwd" && cwd == "":
			cwd = args[i+1]
		case args[i] == "--feature" && feature == "":
			feature = args[i+1]
		case args[i] == "--base-ref" && baseRef == "":
			baseRef = args[i+1]
		case args[i] == "--approved-by" && approvedBy == "":
			approvedBy = args[i+1]
		default:
			return usageError(trustGateUsage, args)
		}
		i++
	}
	if cwd == "" || feature == "" {
		return usageError(trustGateUsage, args)
	}
	if approvedBy != "" && !trustLoginPattern.MatchString(approvedBy) {
		return usageProblem(trustGateUsage, args, fmt.Sprintf("--approved-by %q is not a GitHub login", approvedBy))
	}
	if !trust.ValidFeatureName(feature) {
		return fmt.Errorf("trust gate: invalid feature name %q; use letters, digits, '.', '_' or '-' and rerun '%s'", feature, trustGateUsage)
	}
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled || len(cfg.Drivers) == 0 {
		return fmt.Errorf("trust gate: %s has no enabled drivers; configure them and run 'dev-trust run --cwd %s --feature %s'", trust.ConfigRelPath, root, feature)
	}
	scope, err := trustChangeScope(root, cfg, baseRef)
	if err != nil {
		return fmt.Errorf("trust gate: the feature map could not be read (%v); fix it and rerun 'dev-trust check --cwd %s'", err, root)
	}
	if scope.Scoped && len(scope.Drivers) == 0 {
		_, _ = io.WriteString(stdout, "trust gate: passed (no driver is affected by this change)\n")
		return nil
	}
	head, err := gitRevParse(root, "HEAD")
	if err != nil {
		return fmt.Errorf("trust gate: read HEAD: %w; commit the change and rerun 'dev-trust gate --cwd %s --feature %s'", err, root, feature)
	}
	var gaps []string
	if covering := trustCoveringFeatures(root, head, false, scope.Drivers); !slices.Contains(covering, feature) {
		for _, spec := range scope.Drivers {
			gaps = append(gaps, fmt.Sprintf("driver %s (%s) has no passing trust run of feature %s for %s; run 'dev-trust run --cwd %s --feature %s' on this commit", spec.Name, spec.Kind, feature, shortCommit(head), root, feature))
		}
	} else {
		_, gaps = trustCoveringManifestGaps(root, []string{feature})
		gaps = append(gaps, trustUnprovenAffectedSpecs(root, cfg, scope.Drivers, []string{feature})...)
	}
	if approvedBy != "" {
		base := baseRef
		if base == "" {
			base = scope.Base
		}
		for _, ref := range trustNewlyJustifiedSpecs(root, cfg, base, scope.Drivers, feature) {
			_, _ = fmt.Fprintf(stdout, "accepted (approved by %s): spec %s is justified by a new entry in %s\n", approvedBy, ref, trust.UnprovenSpecsRelPath)
		}
	}
	if len(gaps) > 0 {
		_, _ = fmt.Fprintf(stdout, "trust gate: failed\n%s\n", strings.Join(gaps, "\n"))
		return fmt.Errorf("trust gate: %d gap(s) block delivery; fix each one listed above and rerun 'dev-trust gate --cwd %s --feature %s'", len(gaps), root, feature)
	}
	_, _ = io.WriteString(stdout, "trust gate: passed\n")
	return nil
}

// trustNewlyJustifiedSpecs lists the specs, linked by a feature that lists
// an affected driver, that no passing named case of feature's latest run
// proves and that an entry of the unproven specs file justifies which the
// base revision does not have. It is empty when base or a file is unknown.
func trustNewlyJustifiedSpecs(root string, cfg trust.Config, base string, affected []trust.DriverSpec, feature string) []string {
	if base == "" {
		return nil
	}
	featureMap, found, err := trust.LoadFeatureMap(root, cfg)
	if err != nil || !found {
		return nil
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.UnprovenSpecsRelPath)))
	if err != nil && !os.IsNotExist(err) {
		return nil
	}
	current, err := trust.ParseUnprovenSpecs(content)
	if err != nil {
		return nil
	}
	baseContent, _, err := gitShowAt(root, base, trust.UnprovenSpecsRelPath)
	if err != nil {
		return nil
	}
	before, err := trust.ParseUnprovenSpecs(baseContent)
	if err != nil {
		return nil
	}
	added := map[string]bool{}
	for _, ref := range trust.AddedUnprovenSpecs(before, current) {
		added[ref] = true
	}
	var results []trust.DriverResult
	if report, _, err := latestTrustRun(root, feature); err == nil {
		results = report.Results
	}
	names := map[string]bool{}
	for _, spec := range affected {
		names[spec.Name] = true
	}
	var refs []string
	seen := map[string]bool{}
	for _, f := range featureMap.Features {
		if !slices.ContainsFunc(f.Drivers, func(name string) bool { return names[name] }) {
			continue
		}
		for _, ref := range f.Specs {
			file, id, ok := strings.Cut(ref, "#")
			if !ok || seen[ref] || !added[ref] {
				continue
			}
			seen[ref] = true
			if proof := trust.ProveSpecs(file, []string{id}, featureMap, cfg.Drivers, results, trust.UnprovenSpecs{})[0]; !proof.Covered() {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}
