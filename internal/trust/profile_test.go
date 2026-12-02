package trust

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeProfileFiles(t *testing.T, files map[string]string) (string, []string) {
	t.Helper()
	root := t.TempDir()
	var rels []string
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		rels = append(rels, rel)
	}
	return root, rels
}

func profileRules(violations []Violation) []string {
	var rules []string
	for _, v := range violations {
		rules = append(rules, v.Path+":"+v.Rule)
	}
	return rules
}

func newProfileConfig(roots ...string) Config {
	return Config{Version: 1, Enabled: true, Mode: ModeNew, Guardrails: Guardrails{FeatureRoots: roots}}
}

func runProfile(t *testing.T, cfg Config, fm *FeatureMap, files map[string]string) []Violation {
	t.Helper()
	root, rels := writeProfileFiles(t, files)
	violations, err := CheckNewProfile(root, cfg, fm, rels)
	if err != nil {
		t.Fatal(err)
	}
	return violations
}

func TestCheckNewProfileOnlyInNewMode(t *testing.T) {
	files := map[string]string{
		"src/utils/strings.ts": strings.Repeat("x\n", 400),
		"src/features/a/a.ts":  "x\n",
	}
	for _, mode := range []string{"", ModeLegacy} {
		cfg := Config{Version: 1, Enabled: true, Mode: mode}
		fm := &FeatureMap{Features: []MappedFeature{{Name: "a"}}}
		if got := runProfile(t, cfg, fm, files); len(got) != 0 {
			t.Errorf("mode %q: want no violations, got %v", mode, got)
		}
	}
}

func TestCheckNewProfileFeatureRootsRequired(t *testing.T) {
	got := runProfile(t, newProfileConfig(), nil, map[string]string{"src/app.ts": "x\n"})
	if len(got) != 1 || got[0].Path != ConfigRelPath || got[0].Rule != RuleFeatureRootsRequired {
		t.Fatalf("want one feature-roots-required on %s, got %v", ConfigRelPath, got)
	}
	for _, want := range []string{"guardrails.feature_roots", "dev-trust check --cwd"} {
		if !strings.Contains(got[0].Message, want) {
			t.Errorf("message %q does not name %q", got[0].Message, want)
		}
	}
	if got := runProfile(t, newProfileConfig("src/features"), nil, map[string]string{"src/app.ts": "x\n"}); len(got) != 0 {
		t.Errorf("feature roots set: want no violations, got %v", got)
	}
}

func TestCheckNewProfileFileTooLong(t *testing.T) {
	files := map[string]string{
		"src/long.ts":   strings.Repeat("x\n", 301),
		"src/ok.ts":     strings.Repeat("x\n", 300),
		"README.md":     strings.Repeat("x\n", 900),
		"src/binary.ts": strings.Repeat("x\n", 400) + "\x00",
	}
	got := runProfile(t, newProfileConfig("src/features"), nil, files)
	if want := []string{"src/long.ts:" + RuleFileTooLong}; !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("default cap: want %v, got %v", want, profileRules(got))
	}
	for _, want := range []string{"301", "300", "split"} {
		if !strings.Contains(got[0].Message, want) {
			t.Errorf("message %q does not name %q", got[0].Message, want)
		}
	}
	cfg := newProfileConfig("src/features")
	cfg.Guardrails.MaxFileLines = 500
	if got := runProfile(t, cfg, nil, files); len(got) != 0 {
		t.Errorf("configured cap 500: want no violations, got %v", got)
	}
	cfg.Guardrails.MaxFileLines = 100
	got = runProfile(t, cfg, nil, files)
	if want := []string{"src/long.ts:" + RuleFileTooLong, "src/ok.ts:" + RuleFileTooLong}; !reflect.DeepEqual(profileRules(got), want) {
		t.Errorf("configured cap 100: want %v, got %v", want, profileRules(got))
	}
}

func TestParseConfigRejectsNegativeMaxFileLines(t *testing.T) {
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\nguardrails:\n  max_file_lines: -1\n")); err == nil {
		t.Error("negative max_file_lines: want an error")
	}
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\nguardrails:\n  max_file_lines: 200\n"))
	if err != nil || cfg.Guardrails.MaxFileLines != 200 {
		t.Errorf("max_file_lines 200: got %d, %v", cfg.Guardrails.MaxFileLines, err)
	}
}

func TestCheckNewProfileGenericFolder(t *testing.T) {
	files := map[string]string{
		"src/Utils/format.ts":         "x\n",
		"src/common/misc/both.py":     "x\n",
		"src/helpers.ts":              "x\n",
		"docs/helpers/notes.md":       "x\n",
		"src/features/a/utilities.ts": "x\n",
		"src/features/a/a_test.ts":    "test('a', () => {})\n",
		"src/shared/x.ts":             "x\n",
		"src/base/y.ts":               "x\n",
		"lib/main.dart":               "x\n",
		"src/features/a/lib/z.ts":     "x\n",
	}
	got := runProfile(t, newProfileConfig("src/features"), nil, files)
	want := []string{"src/Utils/format.ts:" + RuleGenericFolder, "src/base/y.ts:" + RuleGenericFolder, "src/common/misc/both.py:" + RuleGenericFolder, "src/features/a/lib/z.ts:" + RuleGenericFolder, "src/shared/x.ts:" + RuleGenericFolder}
	if !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	if !strings.Contains(got[0].Message, "move") || !strings.Contains(got[0].Message, "feature") {
		t.Errorf("message %q does not name the fix", got[0].Message)
	}
}

func TestCheckNewProfileFeatureWithoutTest(t *testing.T) {
	files := map[string]string{
		"src/features/untested/view.ts":        "x\n",
		"src/features/go/handler.go":           "x\n",
		"src/features/go/handler_test.go":      "func TestHandler(t *testing.T) {}\n",
		"src/features/web/page.tsx":            "x\n",
		"src/features/web/page.test.tsx":       "it('renders', () => {})\n",
		"src/features/spec/page.ts":            "x\n",
		"src/features/spec/page.spec.ts":       "describe('page', () => {})\n",
		"src/features/py/api.py":               "x\n",
		"src/features/py/test_api.py":          "def test_api():\n    pass\n",
		"src/features/kt/Repo.kt":              "x\n",
		"src/features/kt/RepoTest.kt":          "@Test fun saves() {}\n",
		"src/features/java/Repo.java":          "x\n",
		"src/features/java/RepoTest.java":      "@Test void saves() {}\n",
		"src/features/swift/Repo.swift":        "x\n",
		"src/features/swift/RepoTests.swift":   "func testSaves() {}\n",
		"src/features/rb/repo.rb":              "x\n",
		"src/features/rb/repo_spec.rb":         "it 'saves' do\nend\n",
		"src/features/nested/a.ts":             "x\n",
		"src/features/nested/__tests__/a.ts":   "test('a', () => {})\n",
		"src/features/deep/a.ts":               "x\n",
		"src/features/deep/sub/tests/check.ts": "test('deep', () => {})\n",
		"src/features/docs/README.md":          "x\n",
		"src/features/top.ts":                  "x\n",
		"src/features/empty/a.ts":              "x\n",
		"src/features/empty/a.test.ts":         "\n",
	}
	got := runProfile(t, newProfileConfig("src/features"), nil, files)
	want := []string{"src/features/empty:" + RuleFeatureWithoutTest, "src/features/untested:" + RuleFeatureWithoutTest}
	if !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	if !strings.Contains(got[1].Message, "untested") || !strings.Contains(got[1].Message, "test") {
		t.Errorf("message %q does not name the feature and the fix", got[0].Message)
	}
}

func TestCheckNewProfileFeatureWithoutDriver(t *testing.T) {
	cfg := newProfileConfig("src/features")
	cfg.FeatureMap = "docs/features.yaml"
	fm := &FeatureMap{Features: []MappedFeature{{Name: "login", Drivers: []string{"web"}}, {Name: "billing"}}}
	got := runProfile(t, cfg, fm, map[string]string{"src/app.ts": "x\n"})
	if want := []string{"docs/features.yaml:" + RuleFeatureWithoutDriver}; !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	for _, want := range []string{"billing", "trust-feedback-loop"} {
		if !strings.Contains(got[0].Message, want) {
			t.Errorf("message %q does not name %q", got[0].Message, want)
		}
	}
	if got := runProfile(t, cfg, nil, map[string]string{"src/app.ts": "x\n"}); len(got) != 0 {
		t.Errorf("no feature map: want no violations, got %v", got)
	}
}

func TestProfileWeakening(t *testing.T) {
	withCap := func(mode string, cap int) Config {
		return Config{Mode: mode, Guardrails: Guardrails{MaxFileLines: cap}}
	}
	for _, tc := range []struct {
		name          string
		base, current Config
		want          []string
	}{
		{"raised from default", withCap(ModeNew, 0), withCap(ModeNew, 400), []string{"max_file_lines raised from 300 to 400"}},
		{"raised", withCap(ModeNew, 200), withCap(ModeNew, 250), []string{"max_file_lines raised from 200 to 250"}},
		{"lowered", withCap(ModeNew, 300), withCap(ModeNew, 100), nil},
		{"same default", withCap(ModeNew, 300), withCap(ModeNew, 0), nil},
		{"base not new", withCap(ModeLegacy, 0), withCap(ModeNew, 900), nil},
		{"current not new", withCap(ModeNew, 0), withCap("", 900), nil},
	} {
		if got := ProfileWeakening(tc.base, tc.current); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: want %v, got %v", tc.name, tc.want, got)
		}
	}
}

func TestCheckNewProfileCapsFilesOverTheReadLimit(t *testing.T) {
	files := map[string]string{"src/huge.ts": strings.Repeat("x = 1 // padding to pass the read limit\n", 30000)}
	got := runProfile(t, newProfileConfig("src/features"), nil, files)
	if want := []string{"src/huge.ts:" + RuleFileTooLong}; !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("oversized file escaped the cap: %v", profileRules(got))
	}
}

func TestCheckNewProfileAllowsListedGenericFolders(t *testing.T) {
	cfg := newProfileConfig("src/features")
	cfg.Guardrails.AllowGenericFolders = []string{"shared"}
	got := runProfile(t, cfg, nil, map[string]string{"src/shared/x.ts": "x\n", "src/utils/y.ts": "x\n"})
	if want := []string{"src/utils/y.ts:" + RuleGenericFolder}; !reflect.DeepEqual(profileRules(got), want) {
		t.Fatalf("want %v, got %v", want, profileRules(got))
	}
	base := newProfileConfig("src/features")
	if got := ProfileWeakening(base, cfg); !strings.Contains(strings.Join(got, "\n"), `generic folder "shared" allowed`) {
		t.Fatalf("allowing a generic folder must weaken: %v", got)
	}
}
