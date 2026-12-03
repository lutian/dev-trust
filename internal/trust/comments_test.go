package trust

import (
	"reflect"
	"strings"
	"testing"
)

// L20: no-code-comments covers every source file whatever its language; a
// marker inside a string is code, not a comment.
func TestCheckNoCodeCommentsCoversEveryLanguage(t *testing.T) {
	sources := map[string]string{
		"go/main.go":             "package main\n\nfunc main() {\n\tu := \"http://x\" + `/* no */`\n\t// explain\n\t_ = u\n}\n",
		"java/A.java":            "class A {\n  String u = \"http://x\";\n  // explain\n}\n",
		"scala/A.scala":          "object A {\n  val u = \"\"\"// no\"\"\"\n  /* explain */\n}\n",
		"groovy/a.groovy":        "def u = '// no'\n// explain\n",
		"c/a.c":                  "char *u = \"/* no */\";\nchar c = '\"';\n// explain\n",
		"cpp/a.cpp":              "auto u = \"// no\";\n/* explain */\n",
		"cs/A.cs":                "var u = @\"// no\";\n// explain\n",
		"objc/a.m":               "NSString *u = @\"// no\";\n// explain\n",
		"swift/a.swift":          "let u = \"// no\"\n// explain\n",
		"rust/a.rs":              "fn f<'a>(x: &'a str) -> &'a str { x } // explain\nconst U: &str = \"// no\";\n",
		"dart/a.dart":            "final u = '// no';\n// explain\n",
		"php/a.php":              "<?php\n$u = \"# no\";\n# explain\n#[Attr]\nfunction f() {}\n",
		"css/a.css":              "a { content: \"/* no */\"; }\n/* explain */\n",
		"scss/a.scss":            "a { background: url(http://x/y.png); }\n// explain\n",
		"less/a.less":            "@u: \"// no\";\n// explain\n",
		"ruby/a.rb":              "u = \"# no\"\nx = 1 # explain\n",
		"sh/a.sh":                "echo \"# no\" ${#ARR[@]}\n# explain\n",
		"bash/a.bash":            "x=1 # explain\n",
		"zsh/a.zsh":              "x=1\n# explain\n",
		"ps/a.ps1":               "$u = \"# no\"\n<# explain #>\n",
		"perl/a.pl":              "my $n = $#arr;\n# explain\n",
		"r/a.R":                  "u <- \"# no\"\n# explain\n",
		"elixir/a.ex":            "u = \"# no\"\n# explain\n",
		"erlang/a.erl":           "-module(a).\nf() -> \"% no\".\n\n  % explain\n",
		"lua/a.lua":              "local u = \"-- no\"\n--[[ explain ]]\n",
		"sql/a.sql":              "SELECT '-- no';\n-- explain\n",
		"haskell/a.hs":           "u = \"-- no\"\n{- explain -}\n",
		"clojure/a.clj":          "(def u \"; no\")\n; explain\n",
		"lisp/a.lisp":            "(defvar u \"; no\")\n#| explain |#\n",
		"vue/a.vue":              "<template>\n  <!-- explain -->\n</template>\n<script setup lang=\"ts\">\nconst u = '// no'\n// explain\n</script>\n<style>\n/* explain */\n</style>\n",
		"svelte/a.svelte":        "<script>\n  let u = '/* no */';\n</script>\n<!-- explain -->\n",
		"html/a.html":            "<p>// no</p>\n<!-- explain -->\n",
		"kotlin/A.kt":            "val u = \"// no\"\n// explain\n",
		"ts/a.ts":                "const u = '// no'\n// explain\n",
		"py/a.py":                "u = '# no'\n# explain\n",
		"python/stub.pyi":        "u: str\n# explain\n",
		"typescript/module.mts":  "const u = '// no'\n// explain\n",
		"kotlin/build.gradle.kt": "val u = \"// no\"\n// explain\n",
	}
	want := map[string]int{
		"go/main.go": 5, "java/A.java": 3, "scala/A.scala": 3, "groovy/a.groovy": 2, "c/a.c": 3,
		"cpp/a.cpp": 2, "cs/A.cs": 2, "objc/a.m": 2, "swift/a.swift": 2, "rust/a.rs": 1, "dart/a.dart": 2,
		"php/a.php": 3, "css/a.css": 2, "scss/a.scss": 2, "less/a.less": 2, "ruby/a.rb": 2, "sh/a.sh": 2,
		"bash/a.bash": 1, "zsh/a.zsh": 2, "ps/a.ps1": 2, "perl/a.pl": 2, "r/a.R": 2, "elixir/a.ex": 2,
		"erlang/a.erl": 4, "lua/a.lua": 2, "sql/a.sql": 2, "haskell/a.hs": 2, "clojure/a.clj": 2,
		"lisp/a.lisp": 2, "svelte/a.svelte": 4, "html/a.html": 2, "kotlin/A.kt": 2, "ts/a.ts": 2,
		"py/a.py": 2, "python/stub.pyi": 2, "typescript/module.mts": 2, "kotlin/build.gradle.kt": 2,
	}
	root := t.TempDir()
	files := writeFiles(t, root, sources)

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	lines := map[string][]int{}
	for _, v := range got {
		if v.Rule != RuleNoCodeComments {
			t.Fatalf("unexpected violation %+v", v)
		}
		lines[v.Path] = append(lines[v.Path], v.Line)
	}
	for path, line := range want {
		if !reflect.DeepEqual(lines[path], []int{line}) {
			t.Errorf("%s: comment lines = %v, want [%d]", path, lines[path], line)
		}
	}
	if vue := lines["vue/a.vue"]; !reflect.DeepEqual(vue, []int{2, 6, 9}) {
		t.Errorf("vue/a.vue: comment lines = %v, want [2 6 9]", vue)
	}
}

// L20: doc comments on declarations and tool directives stay allowed in the
// new languages, as in the existing ones.
func TestCheckNoCodeCommentsKeepsDocCommentsAndDirectives(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"main.go":  "//go:build linux\n\n// Package main runs.\npackage main\n\n/*\n#include <stdio.h>\n*/\nimport \"C\"\n\n//go:embed x.txt\nvar x string\n\n// Config holds options.\ntype Config struct {\n\t// Name is shown.\n\tName string\n}\n\n// run starts.\nfunc run() {} //nolint:unused\n",
		"lib.rs":   "//! Crate docs.\n/// Adds.\npub fn add() {}\n// SAFETY: checked above\n",
		"a.swift":  "// swift-tools-version:5.9\n/// Doc.\nfunc f() {}\n// swiftlint:disable all\n",
		"a.dart":   "// ignore_for_file: unused\n/// Doc.\nvoid f() {}\n",
		"a.c":      "/** Doc. */\nint f(void); // NOLINT\n// clang-format off\n",
		"a.cs":     "/// <summary>Doc.</summary>\nclass A {}\n// ReSharper disable once All\n",
		"A.java":   "/** Doc. */\nclass A {} //noinspection unused\n// NOSONAR\n",
		"a.rb":     "# frozen_string_literal: true\n# Greets people.\nclass Greeter\n  # rubocop:disable Metrics\n  # Says hi.\n  def hi; end\nend\n",
		"run":      "#!/bin/sh\necho ok\n",
		"a.sh":     "#!/usr/bin/env bash\n# shellcheck disable=SC2034\nx=1\n",
		"a.ps1":    "#Requires -Version 7\n<#\n.SYNOPSIS\nDoes it.\n#>\nfunction F {}\n",
		"a.pl":     "#!/usr/bin/perl\n## no critic (Strict)\n=pod\n\nDocs.\n\n=cut\nprint 1;\n",
		"a.r":      "#' Adds.\nadd <- function() 1\n# nolint start\n",
		"a.hs":     "{-# LANGUAGE GADTs #-}\n-- | Doc.\nf = 1\n",
		"a.lua":    "--- Doc.\nlocal function f() end\n-- luacheck: ignore\n",
		"a.sql":    "SELECT 1; -- noqa\nSELECT /*+ INDEX(t) */ 1;\n/*!40101 SET NAMES utf8 */;\n",
		"a.php":    "<?php\n/** Doc. */\nfunction f() {}\n// phpcs:ignore\n",
		"a.css":    "/* stylelint-disable */\na {}\n",
		"a.scss":   "/// Doc.\n@mixin m {}\n",
		"a.svelte": "<!-- svelte-ignore a11y-autofocus -->\n<input autofocus />\n",
		"a.erl":    "%% @doc Adds.\nadd() -> 1.\n",
		"a.el":     ";;; a.el --- x -*- lexical-binding: t -*-\n",
		"a.ex":     "# credo:disable-for-next-line\nx = 1\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("violations = %v, want none", ruleHits(got))
	}
}

// L20: a project file of an unknown language fails closed until its comment
// syntax is declared; docs, data, config and assets are out of scope.
func TestCheckCommentSyntaxUnknownFailsClosed(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/a.xyz":             "x = 1 // why\n",
		"README.md":             "# Title\n",
		"data/a.json":           "{}\n",
		"config/a.yaml":         "a: 1 # note\n",
		"config/b.toml":         "a = 1\n",
		"web/logo.svg":          "<svg/>\n",
		"yarn.lock":             "x\n",
		"go.sum":                "x\n",
		".gitignore":            "bin\n",
		"Makefile":              "all:\n\t# note\n",
		".dev-trust/trust.yaml": "version: 1\n",
		"odd/tasks/a.txt":       "x\n",
		"api/schema.proto":      "// note\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "src/a.xyz" || got[0].Rule != RuleCommentSyntaxUnknown {
		t.Fatalf("violations = %v, want one comment-syntax-unknown on src/a.xyz", ruleHits(got))
	}
	for _, part := range []string{`".xyz"`, "guardrails.comment_syntax", ConfigRelPath, `comment_syntax: {".xyz": {line: ["//"], block: [["/*", "*/"]]}}`, "'dev-trust check --cwd " + root + "'"} {
		if !strings.Contains(got[0].Message, part) {
			t.Fatalf("message = %q, want it to contain %q", got[0].Message, part)
		}
	}

	off, err := Check(root, Guardrails{Disable: []string{RuleNoCodeComments}}, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(off) != 0 {
		t.Fatalf("with no-code-comments off, violations = %v, want none", ruleHits(off))
	}
}

// L20: a declared comment syntax is what the lexer uses for its extension.
func TestCheckUsesDeclaredCommentSyntax(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"src/a.xyz": "x = \"// no\"\n// why\ny = 1 (* block\nstill *)\n",
	})
	g := Guardrails{CommentSyntax: map[string]CommentSyntax{".xyz": {Line: []string{"//"}, Block: [][]string{{"(*", "*)"}}}}}

	got, err := Check(root, g, files)

	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"src/a.xyz:002 no-code-comments", "src/a.xyz:003 no-code-comments"}; !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestValidateRejectsBadCommentSyntax(t *testing.T) {
	for name, syntax := range map[string]map[string]CommentSyntax{
		"no dot":       {"xyz": {Line: []string{"//"}}},
		"upper case":   {".XYZ": {Line: []string{"//"}}},
		"no markers":   {".xyz": {}},
		"empty marker": {".xyz": {Line: []string{" "}}},
		"half block":   {".xyz": {Block: [][]string{{"(*"}}}},
		"built in":     {".go": {Line: []string{"#"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := (Guardrails{CommentSyntax: syntax}).Validate(); err == nil {
				t.Fatalf("Validate(%v) = nil, want error", syntax)
			}
		})
	}
	root := t.TempDir()
	writeTrustConfig(t, root, "version: 1\nenabled: true\nguardrails:\n  comment_syntax: {\".xyz\": {line: [\"//\"], block: [[\"/*\", \"*/\"]]}}\n")
	cfg, _, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]CommentSyntax{".xyz": {Line: []string{"//"}, Block: [][]string{{"/*", "*/"}}}}
	if !reflect.DeepEqual(cfg.Guardrails.CommentSyntax, want) {
		t.Fatalf("comment_syntax = %+v, want %+v", cfg.Guardrails.CommentSyntax, want)
	}
}

// L20: adding a comment syntax strengthens; removing or changing one
// weakens.
func TestConfigWeakeningCommentSyntax(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Guardrails: Guardrails{CommentSyntax: map[string]CommentSyntax{
		".xyz": {Line: []string{"//"}},
		".abc": {Line: []string{"#"}},
	}}}
	current := Config{Version: 1, Enabled: true, Guardrails: Guardrails{CommentSyntax: map[string]CommentSyntax{
		".abc": {Line: []string{";"}},
		".new": {Line: []string{"#"}},
	}}}

	got := ConfigWeakening(base, current)

	var messages []string
	for _, v := range got {
		messages = append(messages, v.Message)
	}
	want := []string{"guardrails.comment_syntax .abc changed", "guardrails.comment_syntax .xyz removed"}
	if !reflect.DeepEqual(messages, want) {
		t.Fatalf("messages = %q, want %q", messages, want)
	}
	stronger := base
	stronger.Guardrails.CommentSyntax = map[string]CommentSyntax{".xyz": {Line: []string{"//"}}, ".abc": {Line: []string{"#"}}, ".new": {Line: []string{"#"}}}
	if got := ConfigWeakening(base, stronger); len(got) != 0 {
		t.Fatalf("adding a syntax reported weakening: %v", got)
	}
}

// L20: legacy mode turns comment-syntax-unknown off with no-code-comments,
// and on again when no-code-comments is enabled.
func TestLegacyModeTurnsCommentSyntaxUnknownOffWithNoCodeComments(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{"src/a.xyz": "x\n"})
	legacy := Config{Mode: ModeLegacy}

	got, err := Check(root, legacy.EffectiveGuardrails(), files)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("legacy violations = %v, want none", ruleHits(got))
	}
	if !contains(legacy.ModeDisabledRules(), RuleCommentSyntaxUnknown) {
		t.Fatalf("ModeDisabledRules = %v, want %s kept out of the baseline with no-code-comments", legacy.ModeDisabledRules(), RuleCommentSyntaxUnknown)
	}

	legacy.Guardrails.Enable = []string{RuleNoCodeComments}
	got, err = Check(root, legacy.EffectiveGuardrails(), files)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"src/a.xyz:000 comment-syntax-unknown"}; !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("legacy with no-code-comments enabled = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckSkipsConfigDataAndDockerfileVariantsFoundInRealProjects(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		".env.production":                         "A=1 # note\n",
		".env.develop-painel":                     "A=1\n",
		".docker/Dockerfile.develop":              "# build\nFROM node\n",
		"src/main/docker/Dockerfile.native-micro": "# build\nFROM ubi\n",
		".docker/postgres.Dockerfile":             "# db\nFROM postgres\n",
		"Containerfile.prod":                      "# build\nFROM node\n",
		"docs/a.workflow.ts.snapshot":             "x // note\n",
		"docs/routing.mmd":                        "%% note\ngraph TD\n",
		"spec-kit.code-workspace":                 "{}\n",
		".docker/Docker.dcproj":                   "<Project/>\n",
		"nginx.config":                            "# note\n",
		"android/app/proguard-rules.pro":          "# keep\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("violations = %v, want none", ruleHits(got))
	}
}

func TestCheckReadsDraftsByInnerExtension(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{"docs/a.workflow.ts.draft": "const a = 1 // why\n"})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs/a.workflow.ts.draft:001 no-code-comments"}; !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}

func TestCheckNoCodeCommentsCoversEdgeAndMakoTemplates(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"views/a.edge":       "<p>{{ name }}</p>\n{{-- why --}}\n<!-- note -->\n",
		"views/clean.edge":   "<p>{{ name }}</p>\n",
		"alembic/a.mako":     "${message}\n## why\n<%doc>\nnote\n</%doc>\n",
		"alembic/clean.mako": "revision = ${repr(up_revision)}\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alembic/a.mako:002 no-code-comments", "alembic/a.mako:003 no-code-comments", "views/a.edge:002 no-code-comments", "views/a.edge:003 no-code-comments"}
	if !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v", ruleHits(got), want)
	}
}
