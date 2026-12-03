package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// RuleFeatureMapStale reports a feature map that no longer matches the code.
// It is never baselined: the agent keeps the map current with the change.
const RuleFeatureMapStale = "feature-map-stale"

const featureMapFix = "fix it following the trust-feature-map skill"

// FeatureMap says where each feature lives, what it is for and how it is used.
// Expected behavior comes from the specs it links, never from the map.
type FeatureMap struct {
	Version int `yaml:"version"`
	// Roots are the project folders whose files must belong to a feature.
	Roots    []string        `yaml:"roots"`
	Ignore   []string        `yaml:"ignore,omitempty"`
	Features []MappedFeature `yaml:"features"`
}

// MappedFeature is one entry of the feature map.
type MappedFeature struct {
	Name    string   `yaml:"name"`
	Summary string   `yaml:"summary"`
	Where   string   `yaml:"where"`
	Usage   string   `yaml:"usage"`
	Paths   []string `yaml:"paths"`
	Specs   []string `yaml:"specs,omitempty"`
	Drivers []string `yaml:"drivers,omitempty"`
}

func loadFeatureMap(file, rel string) (FeatureMap, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return FeatureMap{}, err
	}
	return ParseFeatureMap(content, rel)
}

// ParseFeatureMap parses and validates feature map content; rel names it in
// errors.
func ParseFeatureMap(content []byte, rel string) (FeatureMap, error) {
	var m FeatureMap
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return FeatureMap{}, fmt.Errorf("trust: parse %s: %w; %s", rel, err, featureMapFix)
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("trust: %s: %s; %s", rel, fmt.Sprintf(format, args...), featureMapFix)
	}
	if m.Version != 1 {
		return FeatureMap{}, invalid("unsupported version %d (want version: 1)", m.Version)
	}
	if len(m.Roots) == 0 {
		return FeatureMap{}, invalid("the map needs roots (the folders whose files must belong to a feature)")
	}
	for _, glob := range append(append([]string{}, m.Roots...), m.Ignore...) {
		if err := validRelGlob(glob); err != nil {
			return FeatureMap{}, invalid("roots and ignore %v", err)
		}
	}
	seen := map[string]bool{}
	for _, f := range m.Features {
		if f.Name == "" {
			return FeatureMap{}, invalid("every feature needs a name")
		}
		if seen[f.Name] {
			return FeatureMap{}, invalid("feature %s is listed twice", f.Name)
		}
		seen[f.Name] = true
		for field, value := range map[string]string{"summary": f.Summary, "where": f.Where, "usage": f.Usage} {
			if strings.TrimSpace(value) == "" {
				return FeatureMap{}, invalid("feature %s needs %s", f.Name, field)
			}
		}
		if len(f.Paths) == 0 {
			return FeatureMap{}, invalid("feature %s needs paths", f.Name)
		}
		for _, glob := range f.Paths {
			if err := validRelGlob(glob); err != nil {
				return FeatureMap{}, invalid("feature %s paths %v", f.Name, err)
			}
		}
	}
	return m, nil
}

// CheckFeatureMap reports where the configured feature map no longer matches
// the project: a path that matches no file, a spec or driver that does not
// exist, or a file under the roots that no feature covers. files are the
// project-relative files the check sees.
func CheckFeatureMap(root string, cfg Config, files []string) ([]Violation, error) {
	if cfg.FeatureMap == "" {
		if !cfg.Enabled {
			return nil, nil
		}
		return []Violation{{Path: ConfigRelPath, Rule: RuleFeatureMapStale, Message: "the feature map is missing; create it from the code following the trust-feature-map skill and set feature_map"}}, nil
	}
	rel := path.Clean(cfg.FeatureMap)
	m, err := loadFeatureMap(filepath.Join(root, filepath.FromSlash(rel)), rel)
	if errors.Is(err, fs.ErrNotExist) {
		return []Violation{{Path: rel, Rule: RuleFeatureMapStale, Message: "the feature map is missing; " + featureMapFix}}, nil
	}
	if err != nil {
		return nil, err
	}
	var violations []Violation
	stale := func(format string, args ...any) {
		violations = append(violations, Violation{Path: rel, Rule: RuleFeatureMapStale, Message: fmt.Sprintf(format, args...)})
	}
	matchesAny := matchesFeaturePath
	drivers := map[string]bool{}
	for _, d := range cfg.Drivers {
		drivers[d.Name] = true
	}
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	var covered []string
	for _, f := range m.Features {
		covered = append(covered, f.Paths...)
		for _, glob := range f.Paths {
			found := false
			for _, file := range sorted {
				if matchesAny(file, []string{glob}) {
					found = true
					break
				}
			}
			if !found {
				stale("feature %s: path %s matches no file", f.Name, glob)
			}
		}
		for _, ref := range f.Specs {
			if !specExists(root, ref) {
				stale("feature %s: spec %s not found", f.Name, ref)
			}
		}
		for _, name := range f.Drivers {
			if !drivers[name] {
				stale("feature %s: driver %s is not in %s", f.Name, name, ConfigRelPath)
			}
		}
	}
	violations = append(violations, unlinkedSpecs(root, rel, m)...)
	for _, file := range sorted {
		if file == rel || !matchesAny(file, m.Roots) || matchesAny(file, m.Ignore) {
			continue
		}
		if !matchesAny(file, covered) {
			violations = append(violations, Violation{Path: file, Rule: RuleFeatureMapStale, Message: fmt.Sprintf("no feature in %s covers this file; add it to a feature's paths or to ignore", rel)})
		}
	}
	return violations, nil
}

// unlinkedSpecs reports each spec that a spec file the map already links
// declares and no feature links, so a new S# cannot go unproven. Spec files
// the map does not link are not read, and a spec the unproven specs file
// justifies (a docs-only S#) needs no feature.
func unlinkedSpecs(root, rel string, m FeatureMap) []Violation {
	linked := map[string]bool{}
	if content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(UnprovenSpecsRelPath))); err == nil {
		if unproven, err := ParseUnprovenSpecs(content); err == nil {
			for _, entry := range unproven.Specs {
				linked[entry.Spec] = true
			}
		}
	}
	var files []string
	for _, f := range m.Features {
		for _, ref := range f.Specs {
			file, _, ok := strings.Cut(ref, "#")
			if !ok || validRelGlob(file) != nil {
				continue
			}
			if !contains(files, file) {
				files = append(files, file)
			}
			linked[ref] = true
		}
	}
	sort.Strings(files)
	var violations []Violation
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			continue
		}
		for _, id := range SpecIDs(content) {
			ref := file + "#" + id
			if !linked[ref] {
				violations = append(violations, Violation{Path: file, Rule: RuleFeatureMapStale, Message: fmt.Sprintf("spec %s is linked by no feature in %s; link it in the feature map under the feature that implements it", ref, rel)})
			}
		}
	}
	return violations
}

// specExists reports whether ref (file.md#S3) names a file that lists that
// spec as a "- S3" item or a heading.
func specExists(root, ref string) bool {
	file, id, ok := strings.Cut(ref, "#")
	if !ok || id == "" || validRelGlob(file) != nil {
		return false
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return false
	}
	pattern := regexp.MustCompile(`(?m)^\s*(?:[-*]|#+)\s*` + regexp.QuoteMeta(id) + `\b`)
	return pattern.Match(content)
}

// FeatureMapWeakening reports every edit of the feature map that drops
// coverage relative to the base revision: a feature that loses a driver or
// spec link, an added ignore glob, a feature removed while its files remain,
// and paths or roots narrowed so a file stops being covered. files are the
// project-relative files the check sees; movedFrom maps each of them that was
// moved since the base to its path there, so a covered file moved where the
// current map does not cover it drops coverage too. Adding features or
// drivers, moving a feature with its files into a covered path and removing a
// feature whose files are gone are ordinary maintenance and report nothing.
func FeatureMapWeakening(base, current FeatureMap, files []string, movedFrom map[string]string) []string {
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	origin := func(file string) string {
		if from, ok := movedFrom[file]; ok {
			return from
		}
		return file
	}
	var details []string
	currentByName := map[string]MappedFeature{}
	for _, f := range current.Features {
		currentByName[f.Name] = f
	}
	for _, glob := range current.Ignore {
		if !containsCleanPath(base.Ignore, glob) {
			details = append(details, fmt.Sprintf("ignore %s added", glob))
		}
	}
	reported := map[string]bool{}
	for _, f := range base.Features {
		now, kept := currentByName[f.Name]
		if !kept {
			for _, file := range sorted {
				from := origin(file)
				if !matchesFeaturePath(from, f.Paths) {
					continue
				}
				if (from != file && !mapCovers(base, from)) || coveredWithDrivers(current, file, f.Drivers) {
					continue
				}
				if from == file {
					details = append(details, fmt.Sprintf("feature %s removed while %s still matches its paths", f.Name, file))
				} else {
					details = append(details, fmt.Sprintf("feature %s removed while %s moved to %s", f.Name, from, file))
				}
				break
			}
			for _, file := range sorted {
				if matchesFeaturePath(origin(file), f.Paths) {
					reported[file] = true
				}
			}
			continue
		}
		for _, driver := range f.Drivers {
			if !contains(now.Drivers, driver) {
				details = append(details, fmt.Sprintf("feature %s lost its driver %s", f.Name, driver))
			}
		}
		for _, spec := range f.Specs {
			if !contains(now.Specs, spec) {
				details = append(details, fmt.Sprintf("feature %s lost its spec %s", f.Name, spec))
			}
		}
	}
	var causes []string
	lost := map[string][]string{}
	for _, file := range sorted {
		from := origin(file)
		if reported[file] || !mapCovers(base, from) || mapCovers(current, file) || (from == file && matchesFeaturePath(file, current.Ignore)) {
			continue
		}
		cause, entry := "roots narrowed", file
		if from != file {
			cause, entry = "file moved out of the map", fmt.Sprintf("%s moved to %s", from, file)
			for _, f := range base.Features {
				if matchesFeaturePath(from, f.Paths) {
					cause = fmt.Sprintf("feature %s file moved out of the map", f.Name)
					break
				}
			}
		} else if matchesFeaturePath(file, current.Roots) {
			for _, f := range base.Features {
				if matchesFeaturePath(file, f.Paths) {
					cause = fmt.Sprintf("feature %s paths narrowed", f.Name)
					break
				}
			}
		}
		if lost[cause] == nil {
			causes = append(causes, cause)
		}
		lost[cause] = append(lost[cause], entry)
	}
	for _, cause := range causes {
		detail := fmt.Sprintf("%s: %s is no longer covered", cause, lost[cause][0])
		if more := len(lost[cause]) - 1; more > 0 {
			detail = fmt.Sprintf("%s: %s and %d more files are no longer covered", cause, lost[cause][0], more)
		}
		details = append(details, detail)
	}
	return details
}

// mapCovers reports whether m requires file to belong to a feature and a
// feature does.
func mapCovers(m FeatureMap, file string) bool {
	if !matchesFeaturePath(file, m.Roots) || matchesFeaturePath(file, m.Ignore) {
		return false
	}
	for _, f := range m.Features {
		if matchesFeaturePath(file, f.Paths) {
			return true
		}
	}
	return false
}

// coveredWithDrivers reports whether a feature of m covers file and, with the
// other features covering it, links every driver in drivers.
func coveredWithDrivers(m FeatureMap, file string, drivers []string) bool {
	if !mapCovers(m, file) {
		return false
	}
	linked := map[string]bool{}
	for _, f := range m.Features {
		if matchesFeaturePath(file, f.Paths) {
			for _, d := range f.Drivers {
				linked[d] = true
			}
		}
	}
	for _, d := range drivers {
		if !linked[d] {
			return false
		}
	}
	return true
}
