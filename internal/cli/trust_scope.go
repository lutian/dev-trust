package cli

import (
	"path"
	"strings"

	"github.com/lutian/dev-trust/internal/trust"
)

// trustScope is the set of drivers a change must prove. Scoped is false
// when the change could not be measured (no feature map or no known base),
// in which case every configured driver is required.
type trustScope struct {
	Base    string
	Scoped  bool
	Drivers []trust.DriverSpec
	// Changed lists the files changed since Base, and FeatureMap and
	// BaseFeatureMap the map now and at Base (nil when missing), for a
	// scoped change.
	Changed                    []string
	FeatureMap, BaseFeatureMap *trust.FeatureMap
}

// trustChangeScope selects the drivers the change since base affects,
// through the feature map. An empty baseRef means the branch point from the
// default branch (the oldest commit no remote has when HEAD is on it).
func trustChangeScope(root string, cfg trust.Config, baseRef string) (trustScope, error) {
	every := trustScope{Drivers: cfg.Drivers}
	featureMap, found, err := trust.LoadFeatureMap(root, cfg)
	if err != nil {
		return trustScope{}, err
	}
	if !found {
		return every, nil
	}
	base := baseRef
	if base == "" {
		base = trustDefaultBase(root)
	}
	if base == "" {
		return every, nil
	}
	if _, err := gitRevParse(root, base); err != nil {
		return every, nil
	}
	diff, err := gitOutput(root, "diff", "--name-only", "--no-renames", "-z", base)
	if err != nil {
		return every, nil
	}
	untracked, err := gitOutput(root, "ls-files", "--others", "--exclude-standard", "--full-name", "-z")
	if err != nil {
		return every, nil
	}
	var changed []string
	for _, name := range strings.Split(diff+"\x00"+untracked, "\x00") {
		if name != "" {
			changed = append(changed, name)
		}
	}
	var baseMap *trust.FeatureMap
	if content, err := gitOutput(root, "show", base+":"+path.Clean(cfg.FeatureMap)); err == nil {
		if m, err := trust.ParseFeatureMap([]byte(content), cfg.FeatureMap); err == nil {
			baseMap = &m
		}
	}
	var baseDrivers []trust.DriverSpec
	if content, err := gitOutput(root, "show", base+":"+trust.ConfigRelPath); err == nil {
		if baseCfg, err := trust.ParseConfig([]byte(content)); err == nil {
			baseDrivers = baseCfg.Drivers
		}
	}
	names := map[string]bool{}
	for _, name := range trust.AffectedDrivers(cfg, &featureMap, baseMap, baseDrivers, changed) {
		names[name] = true
	}
	scope := trustScope{Base: base, Scoped: true, Changed: changed, FeatureMap: &featureMap, BaseFeatureMap: baseMap}
	for _, spec := range cfg.Drivers {
		if names[spec.Name] {
			scope.Drivers = append(scope.Drivers, spec)
		}
	}
	return scope, nil
}

// trustDefaultBase is where the current branch left the default branch. On
// the default branch itself it is the parent of the oldest commit no remote
// has, or HEAD when every commit is pushed. It is empty when no default
// branch is known, so the caller requires every driver.
func trustDefaultBase(root string) string {
	head, err := gitRevParse(root, "HEAD")
	if err != nil {
		return ""
	}
	var refs []string
	if remoteHead, err := gitOutput(root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil && remoteHead != "" {
		refs = append(refs, remoteHead)
	}
	refs = append(refs, "refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master")
	for _, ref := range refs {
		if _, err := gitRevParse(root, ref); err != nil {
			continue
		}
		mergeBase, err := gitOutput(root, "merge-base", "HEAD", ref)
		if err != nil {
			continue
		}
		if mergeBase != head {
			return mergeBase
		}
		return trustUnpushedBase(root, head)
	}
	return ""
}

// trustUnpushedBase is the parent of the oldest commit no remote has, HEAD
// when every commit is pushed, or empty when unknown.
func trustUnpushedBase(root, head string) string {
	unpushed, err := gitOutput(root, "rev-list", "--reverse", "HEAD", "--not", "--remotes")
	if err != nil {
		return ""
	}
	if unpushed == "" {
		return head
	}
	oldest, _, _ := strings.Cut(unpushed, "\n")
	parent, err := gitRevParse(root, oldest+"^")
	if err != nil {
		return ""
	}
	return parent
}
