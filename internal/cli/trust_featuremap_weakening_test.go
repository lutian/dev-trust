package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lutian/dev-trust/internal/trust"
)

const mapWeakeningConfig = "version: 1\nenabled: true\nfeature_map: .dev-trust/feature-map.yaml\ndrivers:\n  - name: smoke\n    kind: command\n    run: [\"true\"]\n"

func mapFeature(name, paths, drivers string) string {
	entry := "  - name: " + name + "\n    summary: Shows " + name + "\n    where: Menu -> " + name + "\n    usage: Open it\n    paths: " + paths + "\n"
	if drivers != "" {
		entry += "    drivers: " + drivers + "\n"
	}
	return entry
}

func mapWithFeatures(head string, features ...string) string {
	return "version: 1\n" + head + "features:\n" + strings.Join(features, "")
}

var baseFeatureMap = mapWithFeatures("roots: [web]\n",
	mapFeature("items", "[web/items]", "[smoke]"),
	mapFeature("orders", "[web/orders]", "[smoke]"))

// featureMapBase commits a project whose map links two features to a driver
// and returns the root and the base commit.
func featureMapBase(t *testing.T) (string, string) {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, mapWeakeningConfig)
	writeProjectFile(t, root, "web/items/a.ts", "export const a = 1\n")
	writeProjectFile(t, root, "web/items/c.ts", "export const c = 1\n")
	writeProjectFile(t, root, "web/orders/b.ts", "export const b = 1\n")
	writeProjectFile(t, root, ".dev-trust/feature-map.yaml", baseFeatureMap)
	base := commitAll(t, root, "enable trust")
	if out, err := runTrustCapture("check", "--cwd", root, "--base-ref", base); err != nil {
		t.Fatalf("base check: %v\n%s", err, out)
	}
	return root, base
}

// L23: an edit to the feature map that drops coverage is guardrails-weakened
// and an approval never accepts it.
func TestTrustCheckBlocksFeatureMapEditsThatDropCoverage(t *testing.T) {
	for name, tc := range map[string]struct {
		feature string
		want    string
	}{
		"driver link removed": {mapWithFeatures("roots: [web]\n", mapFeature("items", "[web/items]", ""), mapFeature("orders", "[web/orders]", "[smoke]")), "feature items lost its driver smoke"},
		"ignore added":        {strings.Replace(baseFeatureMap, "roots: [web]\n", "roots: [web]\nignore: [\"web/**\"]\n", 1), "ignore web/** added"},
		"feature removed":     {mapWithFeatures("roots: [web]\nignore: [web/orders]\n", mapFeature("items", "[web/items]", "[smoke]")), "feature orders removed while web/orders/b.ts still matches its paths"},
		"paths narrowed":      {mapWithFeatures("roots: [web]\n", mapFeature("items", "[web/items/a.ts]", "[smoke]"), mapFeature("orders", "[web/orders]", "[smoke]")), "feature items paths narrowed: web/items/c.ts is no longer covered"},
		"roots narrowed":      {mapWithFeatures("roots: [web/items]\n", mapFeature("items", "[web/items]", "[smoke]"), mapFeature("orders", "[web/orders]", "[smoke]")), "roots narrowed: web/orders/b.ts is no longer covered"},
	} {
		t.Run(name, func(t *testing.T) {
			root, base := featureMapBase(t)
			writeProjectFile(t, root, ".dev-trust/feature-map.yaml", tc.feature)
			commitAll(t, root, name)

			failing, err := blockingRules(t, root, base)

			messages := strings.Join(failing[trust.RuleGuardrailsWeakened], "\n")
			fix := "git checkout " + base + " -- .dev-trust/feature-map.yaml"
			if err == nil || !strings.Contains(messages, tc.want) || !strings.Contains(messages, fix) || !strings.Contains(messages, "dev-trust check --cwd "+root) || !strings.Contains(messages, "an approval cannot accept") {
				t.Fatalf("check = %v, failing %v; want %q with %q, failing under an approval", err, failing, tc.want, fix)
			}
		})
	}
}

// L23: ordinary map maintenance passes with no approval.
func TestTrustCheckAcceptsFeatureMapMaintenance(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, root string){
		"feature and driver added": func(t *testing.T, root string) {
			writeProjectFile(t, root, ".dev-trust/trust.yaml", mapWeakeningConfig+"  - name: extra\n    kind: command\n    run: [\"true\"]\n")
			writeProjectFile(t, root, "web/users/u.ts", "export const u = 1\n")
			writeProjectFile(t, root, ".dev-trust/feature-map.yaml", mapWithFeatures("roots: [web]\n",
				mapFeature("items", "[web/items]", "[smoke, extra]"),
				mapFeature("orders", "[web/orders]", "[smoke]"),
				mapFeature("users", "[web/users]", "[extra]")))
		},
		"feature moved with its files": func(t *testing.T, root string) {
			gitRun(t, root, "mv", "web/orders", "web/shop")
			writeProjectFile(t, root, ".dev-trust/feature-map.yaml", mapWithFeatures("roots: [web]\n",
				mapFeature("items", "[web/items]", "[smoke]"),
				mapFeature("orders", "[web/shop]", "[smoke]")))
		},
		"feature removed with its files": func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, "web", "orders")); err != nil {
				t.Fatal(err)
			}
			writeProjectFile(t, root, ".dev-trust/feature-map.yaml", mapWithFeatures("roots: [web]\n", mapFeature("items", "[web/items]", "[smoke]")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, base := featureMapBase(t)
			change(t, root)
			commitAll(t, root, name)

			out, err := runTrustCapture("check", "--cwd", root, "--base-ref", base)

			if err != nil || strings.Contains(out, trust.RuleGuardrailsWeakened) {
				t.Fatalf("check = %v\n%s\nwant ordinary map maintenance to pass", err, out)
			}
		})
	}
}
