package cli

import (
	"strings"
	"testing"
)

const javaIsolationConfig = "version: 1\nenabled: true\nmode: new\nguardrails:\n  disable: [no-code-comments]\n  feature_roots: [app/src/main/java/com/shop/features]\n"

func isolationHits(violations []map[string]any) []string {
	var hits []string
	for _, v := range violations {
		if v["rule"] == "feature-isolation" || v["rule"] == "import-syntax-unknown" {
			hits = append(hits, v["path"].(string)+" "+v["rule"].(string))
		}
	}
	return hits
}

// S35: in mode new, dev-trust check flags a Java import of another
// feature's private package and allows its public top level.
func TestTrustCheckIsolatesJavaFeatures(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, javaIsolationConfig)
	writeProjectFile(t, root, "app/src/main/java/com/shop/features/cart/Cart.java", "package com.shop.features.cart;\n\nimport com.shop.features.catalog.Catalog;\nimport com.shop.features.catalog.data.Prices;\n")
	writeProjectFile(t, root, "app/src/main/java/com/shop/features/catalog/Catalog.java", "package com.shop.features.catalog;\n")
	writeProjectFile(t, root, "app/src/main/java/com/shop/features/catalog/data/Prices.java", "package com.shop.features.catalog.data;\n")

	violations := checkJSONViolations(t, root)

	hits := isolationHits(violations)
	if len(hits) != 1 || hits[0] != "app/src/main/java/com/shop/features/cart/Cart.java feature-isolation" {
		t.Fatalf("isolation = %v; want only the private import of catalog/data", hits)
	}
	v := violationOf(t, violations, "feature-isolation")
	if v["line"] != float64(4) || !strings.Contains(v["message"].(string), `feature "cart" imports private internals of feature "catalog"`) {
		t.Fatalf("violation = %v; want line 4 naming cart and catalog", v)
	}
}

// S35: a source language with no import reader fails closed with the fix,
// and the declared import syntax is then used.
func TestTrustCheckFailsClosedOnUnknownImportSyntaxUntilDeclared(t *testing.T) {
	root := newTrustGitRoot(t)
	config := "version: 1\nenabled: true\nmode: new\nguardrails:\n  feature_roots: [src/features]\n  comment_syntax: {\".xyz\": {line: [\"//\"]}}\n"
	enableTrust(t, root, config)
	writeProjectFile(t, root, "src/features/cart/cart.xyz", "import features.catalog.catalog\nimport features.catalog.data.prices\n")
	writeProjectFile(t, root, "src/features/catalog/catalog.xyz", "x\n")
	writeProjectFile(t, root, "src/features/catalog/data/prices.xyz", "x\n")

	violations := checkJSONViolations(t, root)

	unknown := violationOf(t, violations, "import-syntax-unknown")
	message, _ := unknown["message"].(string)
	example := `import_syntax: {".xyz": {patterns: ["^\\s*import\\s+([\\w.]+)"], separator: ".", roots: ["src"]}}`
	if unknown["next"] != "dev-trust check --cwd "+root || !strings.Contains(message, `".xyz"`) || !strings.Contains(message, example) || !strings.Contains(message, ".dev-trust/trust.yaml") {
		t.Fatalf("violation = %v; want the extension, the import_syntax fix and the recheck", unknown)
	}

	enableTrust(t, root, config+"  import_syntax: {\".xyz\": {patterns: [\"^\\\\s*import\\\\s+([\\\\w.]+)\"], separator: \".\", roots: [\"src\"]}}\n")

	hits := isolationHits(checkJSONViolations(t, root))
	if len(hits) != 1 || hits[0] != "src/features/cart/cart.xyz feature-isolation" {
		t.Fatalf("isolation = %v; want the declared syntax to flag the private import only", hits)
	}
}

// S35: removing a declared import syntax is guardrails-weakened, and an
// approved review may accept it.
func TestTrustCheckReportsARemovedImportSyntaxAsApprovable(t *testing.T) {
	root := newTrustGitRoot(t)
	declared := "version: 1\nenabled: true\nguardrails:\n  import_syntax: {\".xyz\": {patterns: [\"^use (\\\\w+)\"]}}\n"
	enableTrust(t, root, declared)
	commitAll(t, root, "declare xyz imports")
	enableTrust(t, root, "version: 1\nenabled: true\n")

	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "guardrails-weakened") || !strings.Contains(out, "guardrails.import_syntax .xyz removed") {
		t.Fatalf("removed import syntax passed: %v\n%s", err, out)
	}

	out, err = runTrustCapture("check", "--cwd", root, "--approved-by", "alice")
	if err != nil || !strings.Contains(out, "accepted (approved by alice)") || !strings.Contains(out, "guardrails.import_syntax .xyz removed") {
		t.Fatalf("approval did not accept the removed import syntax: %v\n%s", err, out)
	}
}

// S35 (L40): markup, templates, Gherkin, VBScript and protobuf binaries
// have no imports to read, so they never fail closed.
func TestTrustCheckReadsNoImportsFromMarkupTemplatesAndData(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\nguardrails:\n  feature_roots: [src/features]\n")
	for name, content := range map[string]string{
		"MainWindow.xaml": "<Window x:Class=\"App.MainWindow\"></Window>\n",
		"login.feature":   "Feature: Login\n  Scenario: ok\n",
		"page.ftl":        "<p>${user}</p>\n",
		"page.liquid":     "<p>{{ user }}</p>\n",
		"page.pug":        "p= user\n",
		"setup.vbs":       "WScript.Echo \"hi\"\n",
		"snapshot.pb":     "\x08\x01\x12\x02hi",
	} {
		writeProjectFile(t, root, "src/features/login/"+name, content)
	}
	writeProjectFile(t, root, "src/features/login/login_test.go", "package login\n\nfunc TestLogin(t *testing.T) {}\n")

	violations := checkJSONViolations(t, root)

	for _, v := range violations {
		if v["rule"] == "import-syntax-unknown" || v["rule"] == "comment-syntax-unknown" {
			t.Fatalf("%v; want no unknown-syntax violation for these files", v)
		}
	}
}

// S35 (L40): import_syntax with patterns: [] declares a language without
// imports.
func TestTrustCheckAcceptsAnImportSyntaxWithoutPatterns(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\nguardrails:\n  feature_roots: [src/features]\n  comment_syntax: {\".xyz\": {line: [\"//\"]}}\n  import_syntax: {\".xyz\": {patterns: []}}\n")
	writeProjectFile(t, root, "src/features/cart/cart.xyz", "import features.catalog.data.prices\n")
	writeProjectFile(t, root, "src/features/cart/cart_test.go", "package cart\n\nfunc TestCart(t *testing.T) {}\n")

	out, _ := runTrustCapture("check", "--cwd", root, "--json")
	if strings.Contains(out, "needs patterns") || strings.Contains(out, "import-syntax-unknown") || strings.Contains(out, "feature-isolation") {
		t.Fatalf("check = %s; want patterns: [] to declare a language without imports", out)
	}
	if !strings.Contains(out, `"violations"`) {
		t.Fatalf("check did not report: %s", out)
	}
}

// S35 (L40): a Rust sibling-file module (<feature>/<sub>.rs declared with
// mod sub;) is private to its feature, like a nested folder module; one the
// feature re-exports with pub mod is its public surface.
func TestTrustCheckIsolatesRustSiblingFileModules(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nmode: new\nguardrails:\n  disable: [no-code-comments]\n  feature_roots: [src/features]\n")
	writeProjectFile(t, root, "Cargo.toml", "[package]\nname = \"shop\"\n")
	writeProjectFile(t, root, "src/features/billing/mod.rs", "mod invoice;\npub mod tax;\npub use invoice::Invoice;\n")
	writeProjectFile(t, root, "src/features/billing/invoice.rs", "pub struct Invoice;\n")
	writeProjectFile(t, root, "src/features/billing/tax.rs", "pub fn rate() {}\n")
	writeProjectFile(t, root, "src/features/billing/billing_test.rs", "#[test]\nfn bills() {}\n")
	writeProjectFile(t, root, "src/features/cart/mod.rs", "use crate::features::billing::invoice::Invoice;\nuse crate::features::billing::Invoice as Public;\nuse crate::features::billing::tax::rate;\n")
	writeProjectFile(t, root, "src/features/cart/cart_test.rs", "#[test]\nfn carts() {}\n")

	violations := checkJSONViolations(t, root)

	hits := isolationHits(violations)
	if len(hits) != 1 || hits[0] != "src/features/cart/mod.rs feature-isolation" {
		t.Fatalf("isolation = %v; want only the import of billing's private invoice module", hits)
	}
	if v := violationOf(t, violations, "feature-isolation"); v["line"] != float64(1) {
		t.Fatalf("violation = %v; want line 1", v)
	}
}
