package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const goodArchitecture = `version: 1
top_level: [src, app]
root_files: [main.py]
layers:
  - name: ui
    paths: [src/ui]
    may_import: [domain]
  - name: domain
    paths: [src/domain]
  - name: data
    paths: [src/data, "app/src/main/kotlin/com/shop/data"]
    may_import: [domain, kotlin-domain]
  - name: kotlin-domain
    paths: ["app/src/main/kotlin/com/shop/domain"]
  - name: py-api
    paths: [src/api]
    may_import: [domain]
`

func architectureProject(t *testing.T, mapBody string, extra map[string]string) (string, Config, []string) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"src/ui/page.ts":                               "import { User } from '../domain/user';\nexport const page = 1;\n",
		"src/domain/user.ts":                           "export type User = { name: string };\n",
		"src/domain/rules.ts":                          "import { User } from './user';\n",
		"src/data/repo.ts":                             "import { User } from '../domain/user';\n",
		"src/api/__init__.py":                          "",
		"src/api/routes.py":                            "from src.domain import models\n",
		"src/domain/models.py":                         "",
		"app/src/main/kotlin/com/shop/data/Repo.kt":    "package com.shop.data\n\nimport com.shop.domain.Order\n",
		"app/src/main/kotlin/com/shop/domain/Order.kt": "package com.shop.domain\n\nclass Order\n",
		"main.py":   "print(1)\n",
		"README.md": "readme",
	}
	if mapBody != "" {
		files[".dev-trust/architecture.yaml"] = mapBody
	}
	for rel, body := range extra {
		files[rel] = body
	}
	var list []string
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		list = append(list, rel)
	}
	sort.Strings(list)
	cfg := Config{Version: 1, Enabled: true, Mode: ModeLegacy, Architecture: ".dev-trust/architecture.yaml"}
	return root, cfg, list
}

func checkArch(t *testing.T, root string, cfg Config, files []string) []Violation {
	t.Helper()
	violations, err := CheckArchitecture(root, cfg, files)
	if err != nil {
		t.Fatalf("CheckArchitecture: %v", err)
	}
	return violations
}

func TestParseArchitectureRejectsInvalidMaps(t *testing.T) {
	cases := map[string]string{
		"unknown field":       "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [src]\n    extra: x\n",
		"bad version":         "version: 2\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [src]\n",
		"no layers":           "version: 1\ntop_level: [src]\n",
		"duplicate layer":     "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [src/a]\n  - name: a\n    paths: [src/b]\n",
		"unnamed layer":       "version: 1\ntop_level: [src]\nlayers:\n  - paths: [src/a]\n",
		"layer without paths": "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n",
		"unknown may_import":  "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [src/a]\n    may_import: [ghost]\n",
		"absolute glob":       "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [/src/a]\n",
		"escaping glob":       "version: 1\ntop_level: [src]\nlayers:\n  - name: a\n    paths: [../src/a]\n",
		"nested top_level":    "version: 1\ntop_level: [src/a]\nlayers:\n  - name: a\n    paths: [src/a]\n",
		"duplicate top_level": "version: 1\ntop_level: [src, src]\nlayers:\n  - name: a\n    paths: [src/a]\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseArchitecture([]byte(body), ".dev-trust/architecture.yaml")
			if err == nil {
				t.Fatalf("ParseArchitecture accepted %q", body)
			}
			if !strings.Contains(err.Error(), ".dev-trust/architecture.yaml") || !strings.Contains(err.Error(), "trust-architecture") {
				t.Fatalf("error does not name the map and the skill: %v", err)
			}
		})
	}
	if _, err := ParseArchitecture([]byte(goodArchitecture), "a.yaml"); err != nil {
		t.Fatalf("good map rejected: %v", err)
	}
}

func TestConfigArchitectureMustBeProjectRelative(t *testing.T) {
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\narchitecture: /etc/arch.yaml\n")); err == nil || !strings.Contains(err.Error(), "architecture") {
		t.Fatalf("absolute architecture path accepted: %v", err)
	}
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\nmode: legacy\narchitecture: .dev-trust/architecture.yaml\n"))
	if err != nil || cfg.Architecture != ".dev-trust/architecture.yaml" {
		t.Fatalf("ParseConfig = %+v, %v", cfg, err)
	}
}

func TestLoadArchitecture(t *testing.T) {
	root, cfg, _ := architectureProject(t, goodArchitecture, nil)
	arch, found, err := LoadArchitecture(root, cfg)
	if err != nil || !found || len(arch.Layers) != 5 || arch.Layers[0].Name != "ui" {
		t.Fatalf("LoadArchitecture = %+v, %v, %v", arch, found, err)
	}
	if _, found, err := LoadArchitecture(root, Config{Version: 1}); found || err != nil {
		t.Fatalf("unset architecture: found=%v err=%v", found, err)
	}
	cfg.Architecture = "missing.yaml"
	if _, found, err := LoadArchitecture(root, cfg); found || err != nil {
		t.Fatalf("missing file: found=%v err=%v", found, err)
	}
}

func TestCheckArchitectureMissingMapInLegacy(t *testing.T) {
	root, cfg, files := architectureProject(t, "", nil)
	cfg.Architecture = ""
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Rule != RuleArchitectureMissing || got[0].Path != ConfigRelPath ||
		!strings.Contains(got[0].Message, "trust-architecture") || !strings.Contains(got[0].Message, "architecture:") {
		t.Fatalf("unset map = %+v", got)
	}
	cfg.Architecture = ".dev-trust/architecture.yaml"
	got = checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Rule != RuleArchitectureMissing || got[0].Path != ".dev-trust/architecture.yaml" {
		t.Fatalf("missing file = %+v", got)
	}
}

func TestCheckArchitectureOnlyInLegacyMode(t *testing.T) {
	root, cfg, files := architectureProject(t, "", map[string]string{"lib/x.ts": "x"})
	for _, mode := range []string{"", ModeNew} {
		cfg.Mode = mode
		cfg.Architecture = ""
		if got := checkArch(t, root, cfg, files); len(got) != 0 {
			t.Fatalf("mode %q reported %+v", mode, got)
		}
	}
}

func TestCheckArchitectureCleanProject(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, nil)
	if got := checkArch(t, root, cfg, files); len(got) != 0 {
		t.Fatalf("allowed and same-layer imports reported: %+v", got)
	}
}

func TestCheckArchitectureUnknownTopLevelFolder(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{"lib/helper.ts": "export const x = 1;\n", "docs/guide.md": "doc"})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "lib/helper.ts" || got[0].Rule != RuleArchitectureViolation ||
		!strings.Contains(got[0].Message, "top-level folder lib") || !strings.Contains(got[0].Message, "move") {
		t.Fatalf("unknown top-level = %+v", got)
	}
}

func TestCheckArchitectureFileInNoLayer(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{"src/misc/tool.ts": "export const x = 1;\n"})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "src/misc/tool.ts" || got[0].Rule != RuleArchitectureViolation ||
		!strings.Contains(got[0].Message, "no layer") || !strings.Contains(got[0].Message, "move") {
		t.Fatalf("file in no layer = %+v", got)
	}
}

func TestCheckArchitectureForbiddenTypeScriptImport(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{
		"src/ui/list.ts": "export const a = 1;\nimport { repo } from '../data/repo';\n",
	})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "src/ui/list.ts" || got[0].Line != 2 || got[0].Rule != RuleArchitectureViolation ||
		!strings.Contains(got[0].Message, `layer "ui"`) || !strings.Contains(got[0].Message, `layer "data"`) ||
		!strings.Contains(got[0].Message, "allowed layer") {
		t.Fatalf("forbidden TS import = %+v", got)
	}
}

func TestCheckArchitectureForbiddenKotlinImport(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{
		"app/src/main/kotlin/com/shop/domain/Pricing.kt": "package com.shop.domain\n\nimport com.shop.data.Repo\n",
	})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "app/src/main/kotlin/com/shop/domain/Pricing.kt" || got[0].Line != 3 ||
		!strings.Contains(got[0].Message, `layer "kotlin-domain"`) || !strings.Contains(got[0].Message, `layer "data"`) {
		t.Fatalf("forbidden Kotlin import = %+v", got)
	}
}

func TestCheckArchitectureForbiddenPythonImport(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{
		"src/domain/service.py": "import os\nfrom ..api import routes\n",
	})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "src/domain/service.py" || got[0].Line != 2 ||
		!strings.Contains(got[0].Message, `layer "domain"`) || !strings.Contains(got[0].Message, `layer "py-api"`) {
		t.Fatalf("forbidden Python import = %+v", got)
	}
}

func TestCheckArchitectureIgnoresImportsInComments(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{
		"src/domain/note.ts": "// import { repo } from '../data/repo';\nexport const n = 1;\n",
	})
	if got := checkArch(t, root, cfg, files); len(got) != 0 {
		t.Fatalf("commented import reported: %+v", got)
	}
}

func TestArchitectureWeakening(t *testing.T) {
	base, err := ParseArchitecture([]byte(goodArchitecture), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := ArchitectureWeakening(base, base); len(got) != 0 {
		t.Fatalf("unchanged map weakened: %v", got)
	}
	tightened, _ := ParseArchitecture([]byte(strings.Replace(goodArchitecture, "    may_import: [domain]\n  - name: domain", "  - name: domain", 1)), "a.yaml")
	if got := ArchitectureWeakening(base, tightened); len(got) != 0 {
		t.Fatalf("removing a may_import entry weakened: %v", got)
	}
	cases := map[string]struct{ from, to, want string }{
		"layer removed":    {"  - name: py-api\n    paths: [src/api]\n    may_import: [domain]\n", "", `layer "py-api" removed`},
		"paths changed":    {"paths: [src/ui]", "paths: [src/ui, src/misc]", `layer "ui" paths changed`},
		"may_import added": {"    paths: [src/ui]\n    may_import: [domain]", "    paths: [src/ui]\n    may_import: [domain, data]", `layer "ui" may now import "data"`},
		"top_level added":  {"top_level: [src, app]", "top_level: [src, app, lib]", `top-level folder "lib" added`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body := strings.Replace(goodArchitecture, c.from, c.to, 1)
			current, err := ParseArchitecture([]byte(body), "a.yaml")
			if err != nil {
				t.Fatal(err)
			}
			got := ArchitectureWeakening(base, current)
			if !reflect.DeepEqual(got, []string{c.want}) {
				t.Fatalf("ArchitectureWeakening = %q, want %q", got, c.want)
			}
		})
	}
}

func TestArchitectureWeakeningAddedLayer(t *testing.T) {
	base, err := ParseArchitecture([]byte(goodArchitecture), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(goodArchitecture, "layers:\n", "layers:\n  - name: everything\n    paths: [src]\n", 1)
	current, err := ParseArchitecture([]byte(body), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := ArchitectureWeakening(base, current)
	if len(got) == 0 || !strings.Contains(strings.Join(got, "\n"), `layer "everything" added`) {
		t.Fatalf("added layer not reported: %v", got)
	}
}

func TestArchitectureWeakeningReorderedLayers(t *testing.T) {
	base, err := ParseArchitecture([]byte("version: 1\ntop_level: [src]\nlayers:\n  - name: ui\n    paths: [src/ui]\n  - name: all\n    paths: [src]\n"), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	current, err := ParseArchitecture([]byte("version: 1\ntop_level: [src]\nlayers:\n  - name: all\n    paths: [src]\n  - name: ui\n    paths: [src/ui]\n"), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := ArchitectureWeakening(base, current); !strings.Contains(strings.Join(got, "\n"), "layer order changed") {
		t.Fatalf("reorder not reported: %v", got)
	}
}

func TestCheckArchitectureRootFileNotInTheMap(t *testing.T) {
	root, cfg, files := architectureProject(t, goodArchitecture, map[string]string{"escape.ts": "import { repo } from './src/data/repo';\n", "notes.md": "x"})
	got := checkArch(t, root, cfg, files)
	if len(got) != 1 || got[0].Path != "escape.ts" || !strings.Contains(got[0].Message, "root_files") {
		t.Fatalf("unlisted root file = %+v", got)
	}
}

const aliasArchitecture = `version: 1
top_level: [src]
aliases:
  "@/": src/
layers:
  - name: ui
    paths: [src/ui]
    may_import: [domain]
  - name: domain
    paths: [src/domain]
  - name: data
    paths: [src/data]
    may_import: [domain]
`

func TestCheckArchitectureResolvesAliases(t *testing.T) {
	root, cfg, files := architectureProject(t, aliasArchitecture, map[string]string{
		"src/ui/ok.ts":   "import { User } from '@/domain/user';\n",
		"src/ui/bad.ts":  "import { repo } from '@/data/repo';\n",
		"src/ui/lost.ts": "import { gone } from '@/data/gone';\n",
	})
	files = withoutPrefixes(files, "app/", "src/api/", "src/domain/models.py", "main.py")
	got := checkArch(t, root, cfg, files)
	var paths []string
	for _, v := range got {
		paths = append(paths, v.Path+" "+v.Message)
	}
	joined := strings.Join(paths, "\n")
	if len(got) != 2 || !strings.Contains(joined, `src/ui/bad.ts layer "ui" may not import layer "data"`) || !strings.Contains(joined, "src/ui/lost.ts") || !strings.Contains(joined, "does not resolve") {
		t.Fatalf("alias imports = %s", joined)
	}
}

func withoutPrefixes(files []string, prefixes ...string) []string {
	var kept []string
	for _, f := range files {
		drop := false
		for _, p := range prefixes {
			if strings.HasPrefix(f, p) {
				drop = true
			}
		}
		if !drop {
			kept = append(kept, f)
		}
	}
	return kept
}

func TestCheckArchitectureGoImportsThroughTheModule(t *testing.T) {
	body := "version: 1\ntop_level: [internal]\nlayers:\n  - name: domain\n    paths: [internal/domain]\n  - name: store\n    paths: [internal/store]\n    may_import: [domain]\n"
	root, cfg, _ := architectureProject(t, body, map[string]string{
		"go.mod":               "module example.com/shop\n\ngo 1.22\n",
		"internal/store/s.go":  "package store\n\nimport \"example.com/shop/internal/domain\"\n",
		"internal/domain/d.go": "package domain\n\nimport (\n\t\"fmt\"\n\t\"example.com/shop/internal/store\"\n\t\"example.com/shop/internal/missing\"\n)\n",
	})
	files := []string{"go.mod", "internal/store/s.go", "internal/domain/d.go"}
	got := checkArch(t, root, cfg, files)
	joined := ""
	for _, v := range got {
		joined += fmt.Sprintf("%s:%d %s\n", v.Path, v.Line, v.Message)
	}
	if len(got) != 2 || !strings.Contains(joined, `internal/domain/d.go:5 layer "domain" may not import layer "store"`) || !strings.Contains(joined, "internal/domain/d.go:6") {
		t.Fatalf("go imports = %s", joined)
	}
}

func TestCheckArchitectureDartPackageImports(t *testing.T) {
	body := "version: 1\ntop_level: [lib]\nlayers:\n  - name: ui\n    paths: [lib/ui]\n  - name: data\n    paths: [lib/data]\n"
	root, cfg, _ := architectureProject(t, body, map[string]string{
		"pubspec.yaml":       "name: shop\n",
		"lib/ui/page.dart":   "import 'package:flutter/material.dart';\nimport 'package:shop/data/repo.dart';\nimport '../data/repo.dart';\n",
		"lib/data/repo.dart": "class Repo {}\n",
	})
	files := []string{"pubspec.yaml", "lib/ui/page.dart", "lib/data/repo.dart"}
	got := checkArch(t, root, cfg, files)
	if len(got) != 2 || got[0].Line != 2 || got[1].Line != 3 {
		t.Fatalf("dart imports = %+v", got)
	}
}

func TestArchitectureWeakeningRootFilesAndAliases(t *testing.T) {
	base, err := ParseArchitecture([]byte(aliasArchitecture), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	current, err := ParseArchitecture([]byte(strings.Replace(aliasArchitecture, "  \"@/\": src/\n", "  \"@/\": src/data/\n", 1)+"root_files: [escape.ts]\n"), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(ArchitectureWeakening(base, current), "\n")
	if !strings.Contains(joined, `root file "escape.ts" added`) || !strings.Contains(joined, `alias "@/" changed`) {
		t.Fatalf("weakening = %s", joined)
	}
}

func TestArchitectureWeakeningRemovedAlias(t *testing.T) {
	base, err := ParseArchitecture([]byte(aliasArchitecture), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	current, err := ParseArchitecture([]byte(strings.Replace(aliasArchitecture, "aliases:\n  \"@/\": src/\n", "", 1)), "a.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ArchitectureWeakening(base, current), "\n"); !strings.Contains(got, `alias "@/" removed`) {
		t.Fatalf("removed alias not reported: %q", got)
	}
}

func TestCheckArchitectureGoImportOfTheRootPackage(t *testing.T) {
	body := "version: 1\ntop_level: [cmd]\nroot_files: [lib.go]\nlayers:\n  - name: cli\n    paths: [cmd]\n"
	root, cfg, _ := architectureProject(t, body, map[string]string{
		"go.mod":            "module example.com/lib\n",
		"lib.go":            "package lib\n",
		"cmd/hello/main.go": "package main\n\nimport \"example.com/lib\"\n",
	})
	if got := checkArch(t, root, cfg, []string{"go.mod", "lib.go", "cmd/hello/main.go"}); len(got) != 0 {
		t.Fatalf("root package import reported: %+v", got)
	}
}

func TestCheckArchitectureDartExportPartAndWrappedImports(t *testing.T) {
	body := "version: 1\ntop_level: [lib]\nlayers:\n  - name: ui\n    paths: [lib/ui]\n  - name: data\n    paths: [lib/data]\n"
	root, cfg, _ := architectureProject(t, body, map[string]string{
		"pubspec.yaml":       "name: shop\n",
		"lib/ui/a.dart":      "export 'package:shop/data/repo.dart';\n",
		"lib/ui/b.dart":      "import\n  'package:shop/data/repo.dart';\n",
		"lib/ui/c.dart":      "part '../data/repo.dart';\n",
		"lib/data/repo.dart": "class Repo {}\n",
	})
	got := checkArch(t, root, cfg, []string{"pubspec.yaml", "lib/ui/a.dart", "lib/ui/b.dart", "lib/ui/c.dart", "lib/data/repo.dart"})
	if len(got) != 3 {
		t.Fatalf("dart directives = %+v", got)
	}
}
