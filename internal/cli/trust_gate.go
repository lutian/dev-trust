package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

const trustGateUsage = "usage: dev-trust gate --cwd <project-root> --feature <name> [--base-ref <ref>]"

// runTrustGate is the delivery gate CI runs after the drivers: the latest run
// of --feature passed on this exact commit, covers every driver the change
// affects, and proves every spec those drivers' features link by a named
// passing case (or the base justified it).
func runTrustGate(args []string, stdout io.Writer) error {
	var cwd, feature, baseRef string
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
		default:
			return usageError(trustGateUsage, args)
		}
		i++
	}
	if cwd == "" || feature == "" {
		return usageError(trustGateUsage, args)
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
		gaps = trustUnprovenAffectedSpecs(root, cfg, scope.Drivers, []string{feature})
	}
	if len(gaps) > 0 {
		_, _ = fmt.Fprintf(stdout, "trust gate: failed\n%s\n", strings.Join(gaps, "\n"))
		return fmt.Errorf("trust gate: %d gap(s) block delivery; fix each one listed above and rerun 'dev-trust gate --cwd %s --feature %s'", len(gaps), root, feature)
	}
	_, _ = io.WriteString(stdout, "trust gate: passed\n")
	return nil
}
