package trust

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseConfigMode(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"mode: new\n", true},
		{"mode: legacy\n", true},
		{"", true},
		{"mode: old\n", false},
		{"mode: legacy\nguardrails:\n  enable: [react-no-use-effect]\n", true},
		{"mode: legacy\nguardrails:\n  enable: [no-such-rule]\n", false},
	} {
		_, err := ParseConfig([]byte("version: 1\nenabled: true\n" + tc.body))
		if (err == nil) != tc.valid {
			t.Errorf("%q: %v, valid=%t", tc.body, err, tc.valid)
		}
	}
}

func TestEffectiveGuardrails(t *testing.T) {
	parse := func(body string) Config {
		t.Helper()
		cfg, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got := parse("").EffectiveGuardrails().Disable; len(got) != 0 {
		t.Fatalf("unset mode disables %v", got)
	}
	if got := parse("mode: new\n").EffectiveGuardrails().Disable; len(got) != 0 {
		t.Fatalf("new mode disables %v", got)
	}
	got := parse("mode: legacy\nguardrails:\n  enable: [no-code-comments]\n").EffectiveGuardrails().Disable
	want := []string{RuleFeatureIsolation, RuleReactNoUseEffect, RuleComposeNoSideEffects, RuleFastAPIRouterNoDBCall}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy disables %v, want %v", got, want)
	}
}

func TestConfigWeakeningMode(t *testing.T) {
	parse := func(body string) Config {
		t.Helper()
		cfg, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got := ConfigWeakening(parse("mode: new\n"), parse("mode: legacy\n")); len(got) == 0 {
		t.Fatal("new to legacy must weaken")
	}
	if got := ConfigWeakening(parse("mode: legacy\n"), parse("mode: new\n")); len(got) != 0 {
		t.Fatalf("legacy to new strengthens: %v", got)
	}
	if got := ConfigWeakening(parse("mode: legacy\nguardrails:\n  enable: [no-code-comments]\n"), parse("mode: legacy\n")); len(got) == 0 {
		t.Fatal("dropping an enabled rule in legacy must weaken")
	}
}

func TestIsSourcePath(t *testing.T) {
	for p, want := range map[string]bool{
		"src/a.go": true, "app/Main.kt": true, "web/App.tsx": true, "api/main.py": true,
		"lib/main.dart": true, "ios/App.swift": true, "README.md": false, "package.json": false,
		".dev-trust/trust.yaml": false, "odd/tasks/x.md": false,
	} {
		if got := IsSourcePath(p); got != want {
			t.Errorf("IsSourcePath(%q) = %t, want %t", p, got, want)
		}
	}
}

func TestInitWithModeWritesTheMode(t *testing.T) {
	root := t.TempDir()
	path, err := InitWithMode(root, ModeLegacy)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "mode: legacy\n") {
		t.Fatalf("config: %q", content)
	}
	if _, err := ParseConfig(content); err != nil {
		t.Fatal(err)
	}
}

func TestConfigWeakeningLeavingTheNewProfileOrEveryRule(t *testing.T) {
	parse := func(body string) Config {
		t.Helper()
		cfg, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got := ConfigWeakening(parse("mode: new\n"), parse("")); len(got) == 0 {
		t.Fatal("new to unset must weaken")
	}
	if got := ConfigWeakening(parse(""), parse("mode: legacy\n")); len(got) == 0 {
		t.Fatal("unset to legacy must weaken")
	}
	if got := ConfigWeakening(parse(""), parse("mode: new\n")); len(got) != 0 {
		t.Fatalf("unset to new strengthens: %v", got)
	}
}

func TestDetectModeIgnoresShellScripts(t *testing.T) {
	if got := DetectMode([]string{"README.md", "scripts/setup.sh"}); got != ModeNew {
		t.Fatalf("a setup script made the project %s", got)
	}
}

func TestConfigWeakeningAddingJUnitToADriverStrengthens(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Drivers: []DriverSpec{{Name: "unit", Kind: DriverCommand, Run: []string{"make", "test"}}}}
	added := base
	added.Drivers = []DriverSpec{{Name: "unit", Kind: DriverCommand, Run: []string{"make", "test"}, JUnit: []string{"reports/*.xml"}}}
	if got := ConfigWeakening(base, added); len(got) != 0 {
		t.Fatalf("adding junit weakened: %v", got)
	}
	if got := ConfigWeakening(added, base); len(got) == 0 {
		t.Fatal("removing junit must weaken")
	}
}
