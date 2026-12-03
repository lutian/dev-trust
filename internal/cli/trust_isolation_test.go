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
