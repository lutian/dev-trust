package trust

import (
	"path"
	"reflect"
	"strings"
	"testing"
)

// S35: feature isolation reads imports in any stack. Each case has one
// importer whose public import of another feature is allowed and whose
// private import (a nested folder of that feature) is flagged.
func TestCheckFeatureIsolationInAnyStack(t *testing.T) {
	cases := []struct {
		name  string
		roots []string
		files map[string]string
		want  []string
	}{
		{
			name:  "java",
			roots: []string{"app/src/main/java/com/shop/features"},
			files: map[string]string{
				"app/src/main/java/com/shop/features/cart/Cart.java":               "package com.shop.features.cart;\n\nimport com.shop.features.catalog.Catalog;\nimport static com.shop.features.catalog.data.Prices.lookup;\nimport com.shop.features.catalog.data.*;\nimport com.shop.features.cart.data.CartStore;\n// import com.shop.features.catalog.data.Hidden;\n",
				"app/src/main/java/com/shop/features/catalog/Catalog.java":         "package com.shop.features.catalog;\n",
				"app/src/main/java/com/shop/features/catalog/data/Prices.java":     "package com.shop.features.catalog.data;\n",
				"app/src/main/java/com/shop/features/cart/data/CartStore.java":     "package com.shop.features.cart.data;\n",
				"app/src/test/java/com/shop/features/catalog/data/PricesTest.java": "package com.shop.features.catalog.data;\n",
			},
			want: []string{"app/src/main/java/com/shop/features/cart/Cart.java:004 feature-isolation", "app/src/main/java/com/shop/features/cart/Cart.java:005 feature-isolation"},
		},
		{
			name:  "scala",
			roots: []string{"src/main/scala/shop/features"},
			files: map[string]string{
				"src/main/scala/shop/features/cart/Cart.scala":           "package shop.features.cart\n\nimport shop.features.catalog.Catalog\nimport shop.features.catalog.data.{Prices, Stock => S}\n",
				"src/main/scala/shop/features/catalog/Catalog.scala":     "package shop.features.catalog\n",
				"src/main/scala/shop/features/catalog/data/Prices.scala": "package shop.features.catalog.data\n",
			},
			want: []string{"src/main/scala/shop/features/cart/Cart.scala:004 feature-isolation"},
		},
		{
			name:  "go",
			roots: []string{"internal/features"},
			files: map[string]string{
				"go.mod":                                "module example.com/shop\n\ngo 1.22\n",
				"internal/features/cart/cart.go":        "package cart\n\nimport (\n\t\"fmt\"\n\t\"example.com/shop/internal/features/catalog\"\n\t\"example.com/shop/internal/features/catalog/store\"\n)\n\nvar s = \"example.com/shop/internal/features/catalog/store\"\n",
				"internal/features/catalog/catalog.go":  "package catalog\n",
				"internal/features/catalog/store/db.go": "package store\n",
			},
			want: []string{"internal/features/cart/cart.go:006 feature-isolation"},
		},
		{
			name:  "csharp",
			roots: []string{"Shop/Features"},
			files: map[string]string{
				"Shop/Shop.csproj":                     "<Project Sdk=\"Microsoft.NET.Sdk\"></Project>\n",
				"Shop/Features/Cart/Cart.cs":           "using System;\nusing Shop.Features.Catalog;\nusing Shop.Features.Catalog.Data;\n\nnamespace Shop.Features.Cart;\n",
				"Shop/Features/Catalog/Catalog.cs":     "namespace Shop.Features.Catalog;\n",
				"Shop/Features/Catalog/Data/Prices.cs": "namespace Shop.Features.Catalog.Data;\n",
			},
			want: []string{"Shop/Features/Cart/Cart.cs:003 feature-isolation"},
		},
		{
			name:  "rust",
			roots: []string{"src/features"},
			files: map[string]string{
				"Cargo.toml":                          "[package]\nname = \"shop\"\n",
				"src/lib.rs":                          "pub mod features;\n",
				"src/features/cart/mod.rs":            "use crate::features::catalog::Catalog;\nuse crate::features::{catalog::data::prices::lookup, cart::store};\n",
				"src/features/catalog/mod.rs":         "pub struct Catalog;\n",
				"src/features/catalog/data/prices.rs": "pub fn lookup() {}\n",
			},
			want: []string{"src/features/cart/mod.rs:002 feature-isolation"},
		},
		{
			name:  "swift",
			roots: []string{"Sources"},
			files: map[string]string{
				"Package.swift":                     "// swift-tools-version:5.9\n",
				"Sources/Cart/Cart.swift":           "import Foundation\nimport Catalog\n@testable import Pricing\n",
				"Sources/Catalog/Catalog.swift":     "public struct Catalog {}\n",
				"Sources/Pricing/Model/Price.swift": "struct Price {}\n",
			},
			want: []string{"Sources/Cart/Cart.swift:003 feature-isolation"},
		},
		{
			name:  "dart",
			roots: []string{"lib/features"},
			files: map[string]string{
				"pubspec.yaml":                          "name: shop\n",
				"lib/features/cart/cart.dart":           "import 'package:flutter/material.dart';\nimport 'package:shop/features/catalog/catalog.dart';\nimport '../catalog/data/prices.dart';\n",
				"lib/features/catalog/catalog.dart":     "class Catalog {}\n",
				"lib/features/catalog/data/prices.dart": "class Prices {}\n",
			},
			want: []string{"lib/features/cart/cart.dart:003 feature-isolation"},
		},
		{
			name:  "php",
			roots: []string{"src/Features"},
			files: map[string]string{
				"composer.json":                         "{\"autoload\": {\"psr-4\": {\"App\\\\\": \"src/\"}}}\n",
				"src/Features/Cart/Cart.php":            "<?php\nuse App\\Features\\Catalog\\Catalog;\nuse App\\Features\\Catalog\\Data\\Prices;\nrequire_once __DIR__ . '/../Catalog/Data/helpers.php';\n",
				"src/Features/Catalog/Catalog.php":      "<?php\n",
				"src/Features/Catalog/Data/Prices.php":  "<?php\n",
				"src/Features/Catalog/Data/helpers.php": "<?php\n",
			},
			want: []string{"src/Features/Cart/Cart.php:003 feature-isolation", "src/Features/Cart/Cart.php:004 feature-isolation"},
		},
		{
			name:  "ruby",
			roots: []string{"lib/shop"},
			files: map[string]string{
				"lib/shop/cart/cart.rb":           "require 'json'\nrequire_relative '../catalog/catalog'\nrequire_relative '../catalog/data/prices'\nputs 'require_relative \"../catalog/data/prices\"'\n",
				"lib/shop/catalog/catalog.rb":     "class Catalog; end\n",
				"lib/shop/catalog/data/prices.rb": "class Prices; end\n",
			},
			want: []string{"lib/shop/cart/cart.rb:003 feature-isolation"},
		},
		{
			name:  "elixir",
			roots: []string{"lib/shop"},
			files: map[string]string{
				"lib/shop/cart/cart.ex":           "defmodule Shop.Cart.Cart do\n  alias Shop.Catalog.Catalog\n  alias Shop.Catalog.Data.Prices\n  def total, do: Shop.Catalog.Data.Prices.lookup()\nend\n",
				"lib/shop/catalog/catalog.ex":     "defmodule Shop.Catalog.Catalog do\nend\n",
				"lib/shop/catalog/data/prices.ex": "defmodule Shop.Catalog.Data.Prices do\nend\n",
			},
			want: []string{"lib/shop/cart/cart.ex:003 feature-isolation", "lib/shop/cart/cart.ex:004 feature-isolation"},
		},
		{
			name:  "c and c++",
			roots: []string{"src/features"},
			files: map[string]string{
				"src/features/cart/cart.cpp":           "#include <vector>\n#include \"../catalog/catalog.h\"\n#include \"../catalog/detail/prices.h\"\n",
				"src/features/catalog/catalog.h":       "int catalog();\n",
				"src/features/catalog/detail/prices.h": "int prices();\n",
			},
			want: []string{"src/features/cart/cart.cpp:003 feature-isolation"},
		},
		{
			name:  "haskell",
			roots: []string{"src/Shop"},
			files: map[string]string{
				"src/Shop/Cart/Cart.hs":           "module Shop.Cart.Cart where\nimport Shop.Catalog.Catalog\nimport qualified Shop.Catalog.Data.Prices as P\n",
				"src/Shop/Catalog/Catalog.hs":     "module Shop.Catalog.Catalog where\n",
				"src/Shop/Catalog/Data/Prices.hs": "module Shop.Catalog.Data.Prices where\n",
			},
			want: []string{"src/Shop/Cart/Cart.hs:003 feature-isolation"},
		},
		{
			name:  "lua",
			roots: []string{"src/features"},
			files: map[string]string{
				"src/features/cart/cart.lua":           "local catalog = require(\"features.catalog.catalog\")\nlocal prices = require \"features.catalog.data.prices\"\n",
				"src/features/catalog/catalog.lua":     "return {}\n",
				"src/features/catalog/data/prices.lua": "return {}\n",
			},
			want: []string{"src/features/cart/cart.lua:002 feature-isolation"},
		},
		{
			name:  "clojure",
			roots: []string{"src/shop"},
			files: map[string]string{
				"src/shop/cart/core.clj":               "(ns shop.cart.core\n  (:require [shop.catalog.core :as catalog]\n            [shop.catalog.data.price-list :as prices]))\n",
				"src/shop/catalog/core.clj":            "(ns shop.catalog.core)\n",
				"src/shop/catalog/data/price_list.clj": "(ns shop.catalog.data.price-list)\n",
			},
			want: []string{"src/shop/cart/core.clj:003 feature-isolation"},
		},
		{
			name:  "kotlin-free typescript-like vue",
			roots: []string{"web/features"},
			files: map[string]string{
				"web/features/cart/Cart.vue":             "<script setup lang=\"ts\">\nimport { list } from '../catalog'\nimport { cache } from '../catalog/internal/cache'\n</script>\n",
				"web/features/catalog/index.ts":          "export const list = 1\n",
				"web/features/catalog/internal/cache.ts": "export const cache = 1\n",
			},
			want: []string{"web/features/cart/Cart.vue:003 feature-isolation"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := writeFiles(t, root, tc.files)
			got, err := Check(root, Guardrails{Disable: []string{RuleNoCodeComments}, FeatureRoots: tc.roots}, files)
			if err != nil {
				t.Fatal(err)
			}
			if hits := ruleHits(got); !reflect.DeepEqual(hits, tc.want) {
				t.Fatalf("violations = %v, want %v", hits, tc.want)
			}
		})
	}
}

// S35: a source language without an import reader fails closed while
// feature isolation is on, naming the extension and the import_syntax fix.
func TestCheckFeatureIsolationFailsClosedOnUnknownImportSyntax(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/features/cart/cart.xyz": "import features.catalog.data.prices\n",
		"src/features/cart/notes.md": "# notes\n",
		"src/features/cart/q.sql":    "select 1;\n",
		"tools/gen.xyz":              "import x\n",
	})
	g := Guardrails{Disable: []string{RuleNoCodeComments}, FeatureRoots: []string{"src/features"}}

	got, err := Check(root, g, files)

	if err != nil {
		t.Fatal(err)
	}
	if hits := ruleHits(got); !reflect.DeepEqual(hits, []string{"src/features/cart/cart.xyz:000 import-syntax-unknown"}) {
		t.Fatalf("violations = %v", hits)
	}
	for _, part := range []string{`".xyz"`, "guardrails.import_syntax", ConfigRelPath, `import_syntax: {".xyz": {patterns: ["^\\s*import\\s+([\\w.]+)"], separator: ".", roots: ["src"]}}`, "'dev-trust check --cwd " + root + "'"} {
		if !strings.Contains(got[0].Message, part) {
			t.Fatalf("message %q lacks %q", got[0].Message, part)
		}
	}

	g.Disable = append(g.Disable, RuleFeatureIsolation)
	if got, err := Check(root, g, files); err != nil || len(got) != 0 {
		t.Fatalf("isolation off still reads imports: %v %v", ruleHits(got), err)
	}
}

// S35: a declared import syntax is used for its extension.
func TestCheckFeatureIsolationUsesADeclaredImportSyntax(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/features/cart/cart.xyz":           "import features.catalog.catalog\nimport features.catalog.data.prices\nsay \"import features.catalog.data.prices\"\n",
		"src/features/catalog/catalog.xyz":     "x\n",
		"src/features/catalog/data/prices.xyz": "x\n",
	})
	g := Guardrails{
		Disable:       []string{RuleNoCodeComments},
		FeatureRoots:  []string{"src/features"},
		CommentSyntax: map[string]CommentSyntax{".xyz": {Line: []string{"//"}}},
		ImportSyntax:  map[string]ImportSyntax{".xyz": {Patterns: []string{`^\s*import\s+([\w.]+)`}, Separator: ".", Roots: []string{"src"}}},
	}

	got, err := Check(root, g, files)

	if err != nil {
		t.Fatal(err)
	}
	if hits := ruleHits(got); !reflect.DeepEqual(hits, []string{"src/features/cart/cart.xyz:002 feature-isolation"}) {
		t.Fatalf("violations = %v", hits)
	}
}

func TestValidateImportSyntax(t *testing.T) {
	for name, syntaxes := range map[string]map[string]ImportSyntax{
		"not an extension":      {"xyz": {Patterns: []string{`import (\w+)`}}},
		"built-in reader":       {".java": {Patterns: []string{`import (\w+)`}}},
		"legacy reader":         {".ts": {Patterns: []string{`import (\w+)`}}},
		"no pattern":            {".xyz": {}},
		"bad pattern":           {".xyz": {Patterns: []string{`(`}}},
		"pattern without group": {".xyz": {Patterns: []string{`import \w+`}}},
		"escaping root":         {".xyz": {Patterns: []string{`import (\w+)`}, Roots: []string{"../x"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := (Guardrails{ImportSyntax: syntaxes}).Validate(); err == nil {
				t.Fatalf("Validate(%v) = nil, want error", syntaxes)
			}
		})
	}
	if err := (Guardrails{ImportSyntax: map[string]ImportSyntax{".xyz": {Patterns: []string{`import (\w+)`}, Roots: []string{"src", "."}}}}).Validate(); err != nil {
		t.Fatalf("valid syntax rejected: %v", err)
	}
}

// S35: removing or changing a declared import syntax is an approvable
// weakening; adding one is not a weakening.
func TestImportSyntaxWeakening(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Guardrails: Guardrails{ImportSyntax: map[string]ImportSyntax{
		".xyz": {Patterns: []string{`import (\w+)`}},
		".abc": {Patterns: []string{`use (\w+)`}, Separator: "."},
	}}}
	current := Config{Version: 1, Enabled: true, Guardrails: Guardrails{ImportSyntax: map[string]ImportSyntax{
		".abc": {Patterns: []string{`use (\w+)`}, Separator: "::"},
		".new": {Patterns: []string{`need (\w+)`}},
	}}}

	got := ConfigWeakening(base, current)

	var messages []string
	for _, v := range got {
		messages = append(messages, v.Message)
		if !v.Approvable {
			t.Fatalf("weakening %q not approvable", v.Message)
		}
	}
	want := []string{"guardrails.import_syntax .abc changed", "guardrails.import_syntax .xyz removed"}
	if !reflect.DeepEqual(messages, want) {
		t.Fatalf("messages = %q, want %q", messages, want)
	}
	stronger := base
	stronger.Guardrails.ImportSyntax = map[string]ImportSyntax{".xyz": {Patterns: []string{`import (\w+)`}}, ".abc": {Patterns: []string{`use (\w+)`}, Separator: "."}, ".new": {Patterns: []string{`x (\w+)`}}}
	if got := ConfigWeakening(base, stronger); len(got) != 0 {
		t.Fatalf("adding a syntax reported weakening: %v", got)
	}
}

// Every extension with a built-in comment syntax has an import reader or is
// a language without imports, so only truly unknown languages fail closed.
func TestEveryBuiltinLanguageHasAnImportDecision(t *testing.T) {
	exts := []string{".mts", ".cts"}
	for ext := range builtinSyntaxes {
		exts = append(exts, ext)
	}
	for _, ext := range exts {
		if _, status := importReaderFor(path.Join("src", "a"+ext), nil); status == importUnknown {
			t.Errorf("%s has a comment syntax but no import decision", ext)
		}
	}
}

// S35: the other built-in readers, one private import flagged and one public
// import allowed each.
func TestCheckFeatureIsolationInMoreStacks(t *testing.T) {
	cases := map[string]struct {
		ext, importer, public, private string
		files                          map[string]string
	}{
		"groovy":     {".groovy", "", "import f.catalog.Catalog", "import f.catalog.data.Prices", nil},
		"fsharp":     {".fs", "", "open F.Catalog", "open F.Catalog.Data", map[string]string{"F.fsproj": "<Project/>\n"}},
		"vb":         {".vb", "", "Imports F.Catalog", "Imports F.Catalog.Data", map[string]string{"F.vbproj": "<Project/>\n"}},
		"erlang":     {".erl", "", "-include(\"../catalog/catalog.hrl\").", "X = prices:lookup(1),", nil},
		"perl":       {".pm", "", "use F::Catalog::Catalog;", "use F::Catalog::Data::Prices;", nil},
		"ocaml":      {".ml", "", "open Catalog", "let x = Prices.lookup 1", nil},
		"nim":        {".nim", "", "import ../catalog/catalog", "import ../catalog/data/prices", nil},
		"crystal":    {".cr", "", "require \"../catalog/catalog\"", "require \"../catalog/data/prices\"", nil},
		"zig":        {".zig", "", "const c = @import(\"../catalog/catalog.zig\");", "const p = @import(\"../catalog/data/prices.zig\");", nil},
		"starlark":   {".bzl", "", "load(\"//f/catalog:catalog.bzl\", \"c\")", "load(\"//f/catalog/data:prices.bzl\", \"p\")", nil},
		"solidity":   {".sol", "", "import \"../catalog/catalog.sol\";", "import {P} from \"../catalog/data/prices.sol\";", nil},
		"powershell": {".ps1", "", ". $PSScriptRoot\\..\\catalog\\catalog.ps1", "Import-Module ./../catalog/data/prices.ps1", nil},
		"shell":      {".sh", "", "source ../catalog/catalog.sh", ". ../catalog/data/prices.sh", nil},
		"nix":        {".nix", "", "a = import ../catalog/catalog.nix;", "b = import ../catalog/data/prices.nix;", nil},
		"bicep":      {".bicep", "", "module c '../catalog/catalog.bicep' = {", "module p '../catalog/data/prices.bicep' = {", nil},
		"scss":       {".scss", "", "@use \"../catalog/catalog\";", "@use \"../catalog/data/prices\";", nil},
		"julia":      {".jl", "", "include(\"../catalog/catalog.jl\")", "include(\"../catalog/data/prices.jl\")", nil},
		"r":          {".r", "", "source(\"f/catalog/catalog.r\")", "source(\"f/catalog/data/prices.r\")", nil},
		"racket":     {".rkt", "", "(require \"../catalog/catalog.rkt\")", "(require \"../catalog/data/prices.rkt\")", nil},
		"tcl":        {".tcl", "", "source ../catalog/catalog.tcl", "source ../catalog/data/prices.tcl", nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			catalog, prices := "f/catalog/catalog"+tc.ext, "f/catalog/data/prices"+tc.ext
			if tc.ext == ".groovy" || tc.ext == ".fs" || tc.ext == ".vb" || tc.ext == ".pm" {
				catalog, prices = "f/catalog/Catalog"+tc.ext, "f/catalog/data/Prices"+tc.ext
			}
			if tc.ext == ".fs" || tc.ext == ".vb" || tc.ext == ".pm" {
				catalog, prices = "F/Catalog/Catalog"+tc.ext, "F/Catalog/Data/Prices"+tc.ext
			}
			importer := path.Join(path.Dir(path.Dir(catalog)), "cart", "cart"+tc.ext)
			all := map[string]string{importer: tc.public + "\n" + tc.private + "\n", catalog: "x\n", prices: "x\n"}
			if tc.ext == ".erl" {
				all[path.Join(path.Dir(catalog), "catalog.hrl")] = "x\n"
			}
			for rel, body := range tc.files {
				all[rel] = body
			}
			files := writeFiles(t, root, all)
			got, err := Check(root, Guardrails{Disable: []string{RuleNoCodeComments}, FeatureRoots: []string{path.Dir(path.Dir(catalog))}}, files)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{importer + ":002 feature-isolation"}
			if hits := ruleHits(got); !reflect.DeepEqual(hits, want) {
				t.Fatalf("violations = %v, want %v", hits, want)
			}
		})
	}
}

func TestCheckFeatureIsolationSkipsConfigVariantsAndTemplates(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/features/cart/Dockerfile.develop": "FROM node\n",
		"src/features/cart/.env.production":    "A=1\n",
		"src/features/cart/mail.edge":          "<p>{{ a }}</p>\n",
		"src/features/cart/script.py.mako":     "${message}\n",
	})
	g := Guardrails{Disable: []string{RuleNoCodeComments}, FeatureRoots: []string{"src/features"}}

	got, err := Check(root, g, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("violations = %v, want none", ruleHits(got))
	}
}
