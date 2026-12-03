package trust

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Rules of the agent-optimized profile that mode new enforces.
const (
	RuleFeatureRootsRequired = "feature-roots-required"
	RuleFileTooLong          = "file-too-long"
	RuleGenericFolder        = "generic-folder"
	RuleFeatureWithoutTest   = "feature-without-test"
	RuleFeatureWithoutDriver = "feature-without-driver"
)

// DefaultMaxFileLines is the source file line cap when
// guardrails.max_file_lines is unset.
const DefaultMaxFileLines = 300

var genericFolders = map[string]bool{"utils": true, "util": true, "helpers": true, "helper": true, "common": true, "misc": true, "shared": true, "base": true}

// testDeclaration matches one test case or suite in the common test
// frameworks; a test file without one proves nothing.
var testDeclaration = regexp.MustCompile(`\bfunc Test\w*\s*\(|\bdef test_?\w*\s*\(|@Test\b|\b(?:it|test|describe|testWidgets|group|context)\s*\(|\bit\s+['"]|\bfunc test\w*\s*\(|:\s*XCTestCase\b`)

var testFolders = map[string]bool{"test": true, "tests": true, "__tests__": true}

var testFileName = regexp.MustCompile(`^(?:.+_test\..+|.+\.test\..+|.+\.spec\..+|test_.+\.(?:py|sh|bash|zsh)|.+\.bats|.+Test\.kt|.+Test\.java|.+Tests\.swift|.+_spec\.rb)$`)

// EffectiveMaxFileLines returns the configured line cap or the default.
func (g Guardrails) EffectiveMaxFileLines() int {
	if g.MaxFileLines > 0 {
		return g.MaxFileLines
	}
	return DefaultMaxFileLines
}

// CheckNewProfile enforces the agent-optimized profile on a mode new project:
// feature roots declared, short source files, no generic folders, a test in
// every feature folder and a driver for every mapped feature. Other modes get
// no violations. Files are project-relative; violations are sorted by path,
// line and rule.
func CheckNewProfile(root string, cfg Config, featureMap *FeatureMap, files []string) ([]Violation, error) {
	if cfg.Mode != ModeNew {
		return nil, nil
	}
	var violations []Violation
	if len(cfg.Guardrails.FeatureRoots) == 0 {
		violations = append(violations, Violation{
			Path: ConfigRelPath,
			Rule: RuleFeatureRootsRequired,
			Message: fmt.Sprintf("new projects are organized by feature: set guardrails.feature_roots in %s to the folders whose children are features (one folder per feature), then rerun `dev-trust check --cwd %s`",
				ConfigRelPath, root),
		})
	}
	maxLines := cfg.Guardrails.EffectiveMaxFileLines()
	hasSource := map[string]bool{}
	hasTest := map[string]bool{}
	named := configuredTestFiles(cfg)
	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		if featureRoot, feature, ok := owningFeature(rel, cfg.Guardrails.FeatureRoots); ok && named(rel) {
			hasTest[featureRoot+"/"+feature] = true
		}
		if !IsSourcePath(rel) {
			continue
		}
		if dir := genericFolder(rel, cfg.Guardrails); dir != "" {
			violations = append(violations, Violation{
				Path:    rel,
				Rule:    RuleGenericFolder,
				Message: fmt.Sprintf("generic folder %q is banned; move this code into the feature folder that owns it (or into a new feature folder under guardrails.feature_roots)", dir),
			})
		}
		testOf := ""
		if featureRoot, feature, ok := owningFeature(rel, cfg.Guardrails.FeatureRoots); ok {
			folder := featureRoot + "/" + feature
			hasSource[folder] = true
			if isTestFile(strings.TrimPrefix(rel, folder+"/")) {
				testOf = folder
			}
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		if bytes.IndexByte(content, 0) >= 0 {
			continue
		}
		if testOf != "" && (testDeclaration.Match(content) || shellTestExtensions[strings.ToLower(path.Ext(rel))]) {
			hasTest[testOf] = true
		}
		if lines := countLines(content); lines > maxLines {
			violations = append(violations, Violation{
				Path:    rel,
				Rule:    RuleFileTooLong,
				Message: fmt.Sprintf("file has %d lines, over the cap of %d (guardrails.max_file_lines); split it by responsibility into smaller files inside its feature", lines, maxLines),
			})
		}
	}
	for folder := range hasSource {
		if !hasTest[folder] {
			violations = append(violations, Violation{
				Path:    folder,
				Rule:    RuleFeatureWithoutTest,
				Message: fmt.Sprintf("feature %q has no test; add a test next to its code (for example %s/<name>_test.<ext>, <name>.test.<ext>, or a tests/ folder inside it)", path.Base(folder), folder),
			})
		}
	}
	if featureMap != nil {
		for _, f := range featureMap.Features {
			if len(f.Drivers) == 0 {
				violations = append(violations, Violation{
					Path:    cfg.FeatureMap,
					Rule:    RuleFeatureWithoutDriver,
					Message: fmt.Sprintf("feature %s has no driver; add a real-flow driver for it to %s and list it under its drivers, following the trust-feedback-loop skill", f.Name, ConfigRelPath),
				})
			}
		}
	}
	sort.SliceStable(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})
	return violations, nil
}

// ProfileWeakening reports how the current new-mode configuration relaxes the
// base one; it compares only when both are mode new.
func ProfileWeakening(base, current Config) []string {
	if base.Mode != ModeNew || current.Mode != ModeNew {
		return nil
	}
	var details []string
	if from, to := base.Guardrails.EffectiveMaxFileLines(), current.Guardrails.EffectiveMaxFileLines(); to > from {
		details = append(details, fmt.Sprintf("max_file_lines raised from %d to %d", from, to))
	}
	for _, dir := range current.Guardrails.AllowGenericFolders {
		if !contains(base.Guardrails.AllowGenericFolders, dir) {
			details = append(details, fmt.Sprintf("generic folder %q allowed", dir))
		}
	}
	return details
}

// genericFolder returns the first banned generic folder in rel. lib is a
// stack convention at the project root (Flutter, Ruby), so it counts only
// inside a feature folder.
func genericFolder(rel string, g Guardrails) string {
	dirs := strings.Split(path.Dir(rel), "/")
	_, feature, inFeature := owningFeature(rel, g.FeatureRoots)
	for _, dir := range dirs {
		lower := strings.ToLower(dir)
		if contains(g.AllowGenericFolders, lower) {
			continue
		}
		if genericFolders[lower] || (lower == "lib" && inFeature && dir != feature) {
			return dir
		}
	}
	return ""
}

// shellTestExtensions are scripts whose test files hold commands, not named
// test cases: a test-named shell script is a test by itself.
var shellTestExtensions = map[string]bool{".sh": true, ".bash": true, ".zsh": true, ".bats": true}

// configuredTestFiles reports whether a project-relative file is a test the
// configuration names: an e2e_tests glob or driver flow, a driver's JUnit
// report glob, or a file a driver's run command names.
func configuredTestFiles(cfg Config) func(string) bool {
	globs := cfg.E2EPatterns()
	runFiles := map[string]bool{}
	for _, d := range cfg.Drivers {
		globs = append(globs, d.JUnit...)
		for _, arg := range d.Run {
			for _, word := range strings.FieldsFunc(arg, func(r rune) bool {
				return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '&' || r == '|' || r == '(' || r == ')' || r == '\'' || r == '"' || r == '='
			}) {
				clean := path.Clean(strings.TrimPrefix(word, "./"))
				if clean != "." && !strings.HasPrefix(clean, "../") && !path.IsAbs(clean) {
					runFiles[clean] = true
				}
			}
		}
	}
	return func(rel string) bool {
		return runFiles[rel] || MatchesAnyGlob(rel, globs)
	}
}

// IsTestPath reports whether a project-relative path is a test: inside a
// test folder or named like a test file.
func IsTestPath(rel string) bool { return isTestFile(rel) }

// isTestFile reports whether a path relative to its feature folder is a test.
func isTestFile(inFeature string) bool {
	parts := strings.Split(inFeature, "/")
	for _, dir := range parts[:len(parts)-1] {
		if testFolders[dir] {
			return true
		}
	}
	return testFileName.MatchString(parts[len(parts)-1])
}

func countLines(content []byte) int {
	lines := bytes.Count(content, []byte("\n"))
	if len(content) > 0 && content[len(content)-1] != '\n' {
		lines++
	}
	return lines
}
