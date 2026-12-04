package trust

import (
	"path"
	"reflect"
	"strings"
)

// AffectedDrivers names, in configuration order, the drivers a change must
// prove: the drivers either version of the feature map links to a feature
// whose paths hold a changed file, the drivers of every feature the change
// adds, edits or removes in the map, the drivers whose flow file changed, and
// the drivers that are new or edited since base. Without the current or the
// base feature map every driver is affected.
func AffectedDrivers(cfg Config, current, base *FeatureMap, baseDrivers []DriverSpec, changed []string) []string {
	selected := map[string]bool{}
	if current == nil || base == nil {
		for _, d := range cfg.Drivers {
			selected[d.Name] = true
		}
	} else {
		for _, m := range []*FeatureMap{current, base} {
			for _, f := range m.Features {
				for _, file := range changed {
					if matchesFeaturePath(file, f.Paths) {
						markDrivers(selected, f)
						break
					}
				}
			}
		}
		before := map[string]MappedFeature{}
		for _, f := range base.Features {
			before[f.Name] = f
		}
		for _, f := range current.Features {
			old, found := before[f.Name]
			if !found || !reflect.DeepEqual(old, f) {
				markDrivers(selected, f)
				markDrivers(selected, old)
			}
			delete(before, f.Name)
		}
		for _, removed := range before {
			markDrivers(selected, removed)
		}
	}
	for _, d := range cfg.Drivers {
		if d.Flow != "" {
			flow := path.Clean(d.Flow)
			for _, file := range changed {
				if file == flow {
					selected[d.Name] = true
				}
			}
		}
		if previous, found := findDriver(baseDrivers, d.Name); !found || !reflect.DeepEqual(previous, d) {
			selected[d.Name] = true
		}
	}
	var names []string
	for _, d := range cfg.Drivers {
		if selected[d.Name] {
			names = append(names, d.Name)
		}
	}
	return names
}

func markDrivers(selected map[string]bool, f MappedFeature) {
	for _, name := range f.Drivers {
		selected[name] = true
	}
}

// matchesFeaturePath matches a file against feature map globs the way the
// staleness check does: a glob names a file or every file under a folder.
func matchesFeaturePath(file string, globs []string) bool {
	segments := strings.Split(file, "/")
	for _, glob := range globs {
		pattern := strings.Split(path.Clean(glob), "/")
		if globMatch(pattern, segments) || globMatch(append(pattern, "**"), segments) {
			return true
		}
	}
	return false
}

// CoversFile reports whether a feature of the map lists file in its paths.
// A nil map covers nothing.
func (m *FeatureMap) CoversFile(file string) bool {
	if m == nil {
		return false
	}
	for _, f := range m.Features {
		if matchesFeaturePath(file, f.Paths) {
			return true
		}
	}
	return false
}

// RunSettingsEqual reports whether a and b run drivers the same way. It
// ignores the driver list, which AffectedDrivers compares driver by driver,
// and the sections only check and eval read: mode, guardrails, the
// architecture, E2E test globs, skill evals and eval settings.
func RunSettingsEqual(a, b Config) bool {
	strip := func(c Config) Config {
		c.Version, c.Mode, c.Guardrails, c.Drivers = 0, "", Guardrails{}, nil
		c.Architecture, c.E2ETests, c.SkillEvals, c.Eval = "", nil, nil, EvalSettings{}
		return c
	}
	return reflect.DeepEqual(strip(a), strip(b))
}
