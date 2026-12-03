package cli

import (
	"strings"
	"testing"
)

const stackArchitecture = "version: 1\ntop_level: [src, app, internal]\nlayers:\n  - name: domain\n    paths: [\"app/src/main/java/com/shop/domain\", internal/domain]\n  - name: data\n    paths: [\"app/src/main/java/com/shop/data\", internal/data]\n    may_import: [domain]\n  - name: legacy\n    paths: [src]\n"

func layerViolations(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	for _, v := range checkJSONViolations(t, root) {
		if v["rule"] == "architecture-violation" || v["rule"] == "import-syntax-unknown" {
			found = append(found, v["path"].(string)+" "+v["message"].(string))
		}
	}
	return found
}

// S35: in a legacy Java project, dev-trust check holds the import
// directions of the architecture map.
func TestTrustCheckHoldsJavaArchitectureDirections(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, ".dev-trust/architecture.yaml", stackArchitecture)
	writeProjectFile(t, root, "app/src/main/java/com/shop/data/Repo.java", "package com.shop.data;\n\nimport com.shop.domain.Order;\n")
	writeProjectFile(t, root, "app/src/main/java/com/shop/domain/Order.java", "package com.shop.domain;\n\nimport java.util.List;\nimport com.shop.data.Repo;\n")
	commitAll(t, root, "java layers")

	found := layerViolations(t, root)

	if len(found) != 1 || !strings.Contains(found[0], `app/src/main/java/com/shop/domain/Order.java layer "domain" may not import layer "data"`) {
		t.Fatalf("architecture = %v; want only domain importing data", found)
	}
}

// S35: in a legacy Go project, imports resolve through go.mod.
func TestTrustCheckHoldsGoArchitectureDirections(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, ".dev-trust/architecture.yaml", stackArchitecture)
	writeProjectFile(t, root, "go.mod", "module example.com/shop\n\ngo 1.22\n")
	writeProjectFile(t, root, "internal/data/repo.go", "package data\n\nimport \"example.com/shop/internal/domain\"\n\nvar _ = domain.X\n")
	writeProjectFile(t, root, "internal/domain/order.go", "package domain\n\nimport (\n\t\"fmt\"\n\t\"example.com/shop/internal/data\"\n)\n\nvar X = 1\n")
	commitAll(t, root, "go layers")

	found := layerViolations(t, root)

	if len(found) != 1 || !strings.Contains(found[0], `internal/domain/order.go layer "domain" may not import layer "data"`) {
		t.Fatalf("architecture = %v; want only domain importing data", found)
	}
}

// S35: a file of a language with no import reader inside a layer fails
// closed in the architecture check.
func TestTrustCheckArchitectureFailsClosedOnUnknownImportSyntax(t *testing.T) {
	root := legacyProject(t, "version: 1\nenabled: true\nmode: legacy\n")
	writeProjectFile(t, root, ".dev-trust/architecture.yaml", stackArchitecture)
	writeProjectFile(t, root, "internal/domain/order.xyz", "import data.repo\n")
	commitAll(t, root, "unknown language")

	found := layerViolations(t, root)

	if len(found) != 1 || !strings.Contains(found[0], "internal/domain/order.xyz the architecture check cannot read the imports") || !strings.Contains(found[0], "guardrails.import_syntax") {
		t.Fatalf("architecture = %v; want import-syntax-unknown for order.xyz", found)
	}
}
