package trust

import (
	"reflect"
	"sort"
	"testing"
)

func commentLines(t *testing.T, root string, files []string) map[string][]int {
	t.Helper()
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
	for _, l := range lines {
		sort.Ints(l)
	}
	return lines
}

// L23: a doc marker documents a declaration only right before it (or at the
// top of a file for //! and /*!); inside a function body it is an
// explanatory comment.
func TestCheckNoCodeCommentsRejectsDocMarkersOutsideDeclarations(t *testing.T) {
	root := t.TempDir()
	sources := map[string]string{
		"rust/body.rs":  "/// Adds.\npub fn add(a: i32) -> i32 {\n    /// explain\n    a + 1\n}\n",
		"rust/inner.rs": "//! Crate.\n\nfn f() {\n    //! inside\n}\n",
		"swift/a.swift": "/// Doc.\nfunc f() {\n    /** explain */\n    let x = 1\n}\n",
		"cs/A.cs":       "/// <summary>Doc.</summary>\nclass A {\n    /// <summary>Run.</summary>\n    public void Run() {\n        /// explain\n        var x = 1;\n    }\n}\n",
		"java/A.java":   "/** Doc. */\nclass A {\n  /** Run. */\n  void run() {\n    /** explain */\n    int x = 1;\n  }\n}\n",
		"java/B.java":   "class B {}\n/** dangling */\n\nclass C {}\n",
		"php/a.php":     "<?php\n/** Doc. */\nfunction f() {\n    /** explain */\n    $x = 1;\n}\n",
		"kotlin/A.kt":   "/** Doc. */\nclass A {\n    /** Run. */\n    fun run() {\n        /** explain */\n        val x = 1\n    }\n}\n",
		"dart/a.dart":   "/// Doc.\nvoid f() {\n  /// explain\n  final x = 1;\n}\n",
		"ts/a.ts":       "/** Doc. */\nexport function f() {\n  /** explain */\n  const x = 1\n}\n",
		"go/a.go":       "package main\n\n// explain the helper\nfunc helper() {}\n\n// Config holds options.\ntype Config struct {\n\t// the shown name\n\tName string\n}\n\n// A Server serves.\ntype Server struct{}\n",
		"go/b.go":       "package main\n\nvar X int\n\n// run starts.\nfunc run() {\n\t// X is reset here\n\tX = 1\n}\n",
	}
	files := writeFiles(t, root, sources)

	lines := commentLines(t, root, files)

	want := map[string][]int{
		"rust/body.rs": {3}, "rust/inner.rs": {4}, "swift/a.swift": {3}, "cs/A.cs": {5},
		"java/A.java": {5}, "java/B.java": {2}, "php/a.php": {4}, "kotlin/A.kt": {5},
		"dart/a.dart": {3}, "ts/a.ts": {3}, "go/a.go": {3, 8}, "go/b.go": {7},
	}
	for path := range sources {
		if !reflect.DeepEqual(lines[path], want[path]) {
			t.Errorf("%s: comment lines = %v, want %v", path, lines[path], want[path])
		}
	}
}

// L23: doc comments on members, fields, variants, annotated declarations and
// Go groups stay allowed.
func TestCheckNoCodeCommentsKeepsDocsOnMembers(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"a.rs":    "/// A shape.\npub struct S {\n    /// The name.\n    pub name: String,\n}\n\n/// Kinds.\nenum K {\n    /// First.\n    A,\n}\n\nimpl S {\n    /// Builds.\n    #[inline]\n    pub fn new() -> Self { todo!() }\n}\n",
		"A.kt":    "/**\n * Doc.\n */\n@Composable\nfun Screen() {}\n\nclass V {\n    /** Count. */\n    val count = 1\n    companion object {\n        /** Make. */\n        fun make() = V()\n    }\n}\n",
		"a.ts":    "export interface A {\n  /** Port. */\n  port: number\n}\nexport const config = {\n  /** Host. */\n  host: 'x',\n}\nexport function f(y: unknown) {\n  const x = /** @type {A} */ (y)\n  return x\n}\n",
		"A.java":  "/** Colors. */\nenum Color {\n  /** Red. */\n  RED,\n}\n\nclass P {\n  /** Main. */\n  public static void main(String[] args) {}\n}\n",
		"A.cs":    "namespace N {\n  /// <summary>Doc.</summary>\n  public class A {\n    /// <summary>X.</summary>\n    public int X { get; set; }\n    /// <summary>Attr.</summary>\n    [Obsolete]\n    public void M() {}\n  }\n}\n",
		"a.swift": "extension A {\n  /// Doc.\n  func g() {}\n}\n",
		"a.go":    "package main\n\nconst (\n\t// Small is 1.\n\tSmall = 1\n)\n\n// Run starts.\nfunc (s *Server) Run() {}\n\n// The Server type.\ntype Server struct{}\n",
		"b.php":   "<?php\nclass A {\n    /** Run. */\n    public function run() {}\n}\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("violations = %v, want none", ruleHits(got))
	}
}

// L23: # inside a Ruby regex or percent literal is not a comment.
func TestCheckNoCodeCommentsReadsRubyRegexAndPercentLiterals(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"a.rb": "a = \"x\".split(/a#b/)\nb = %w[a # b]\nc = %i[x # y]\nd = %q(a # b)\ne = %Q(a # b)\nf = %(a # b)\ng = %r{a#b}\nh = s =~ /x#y/\ni = s.match? /#/\nk = 10 / 2 # explain\nm = 7 % 3 # explain\n",
	})

	lines := commentLines(t, root, files)

	if want := []int{10, 11}; !reflect.DeepEqual(lines["a.rb"], want) {
		t.Fatalf("a.rb: comment lines = %v, want %v", lines["a.rb"], want)
	}
}

// L23: examples, samples, templates of non-source files, JSON lines, editor
// rules, diagrams, HTTP requests and GraphQL schemas are not source.
func TestCheckCommentsSkipsOrdinaryNonSourceFiles(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		".env.example":             "KEY=1 # note\n",
		"config/app.sample":        "x # note\n",
		"config/a.yaml.template":   "a: 1 # note\n",
		"config/b.json.sample":     "{}\n",
		"phpunit.xml.dist":         "<!-- note -->\n",
		"data/a.jsonl":             "{}\n",
		".cursor/rules/a.mdc":      "# Rule\n",
		"docs/a.drawio":            "<mxfile/>\n",
		"docs/b.excalidraw":        "{}\n",
		"api/req.http":             "# note\nGET http://x\n",
		"api/schema.graphqls":      "# note\ntype A { a: Int }\n",
		"config/settings.php.dist": "<?php\n// explain\n",
	})

	got, err := Check(root, Guardrails{}, files)

	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"config/settings.php.dist:002 no-code-comments"}; !reflect.DeepEqual(ruleHits(got), want) {
		t.Fatalf("violations = %v, want %v (the inner extension decides)", ruleHits(got), want)
	}
}

// L23: templates and scripts with their own comment syntax are read, not
// reported as unknown.
func TestCheckNoCodeCommentsReadsMoreSyntaxes(t *testing.T) {
	root := t.TempDir()
	sources := map[string]string{
		"t/a.tmpl":     "<p>{{ .URL }} // no</p>\n{{/* explain */}}\n{{- /* explain */ -}}\n",
		"t/b.gotmpl":   "{{/* explain */}}\n",
		"t/c.tpl":      "<!-- explain -->\n",
		"s/a.bat":      "@echo off\nREM explain\necho REM no\n:: explain\nrem explain\n",
		"s/a.cmd":      "set X=1\n@REM explain\n",
		"n/a.nix":      "{ url = \"http://x#y\"; s = ''a # b''; }\n# explain\n/* explain */\n",
		"v/a.vim":      "let s = 'a # b'\n\" explain\necho \"no\"\n",
		"v/a.vb":       "Dim s = \"it's ' no\"\n' explain\nREM explain\nDim r = 1 ' explain\n''' <summary>Doc.</summary>\nSub F()\nEnd Sub\n",
		"c/a.sol":      "// SPDX-License-Identifier: MIT\npragma solidity ^0.8.0;\n/// @notice Doc.\ncontract A {\n  string s = \"// no\";\n  // explain\n}\n",
		"r/a.razor":    "@* explain *@\n<p>http://x // no</p>\n<!-- explain -->\n@code {\n    // explain\n    private string s = \"// no\";\n}\n",
		"r/a.cshtml":   "@{\n    /* explain */\n    var x = \"}\";\n}\n<a href=\"//x\">y</a>\n",
		"b/main.bicep": "param s string = 'http://x'\n// explain\n/* explain */\n",
	}
	files := writeFiles(t, root, sources)

	lines := commentLines(t, root, files)

	want := map[string][]int{
		"t/a.tmpl": {2, 3}, "t/b.gotmpl": {1}, "t/c.tpl": {1}, "s/a.bat": {2, 4, 5}, "s/a.cmd": {2},
		"n/a.nix": {2, 3}, "v/a.vim": {2}, "v/a.vb": {2, 3, 4}, "c/a.sol": {6},
		"r/a.razor": {1, 3, 5}, "r/a.cshtml": {2}, "b/main.bicep": {2, 3},
	}
	for path := range sources {
		if !reflect.DeepEqual(lines[path], want[path]) {
			t.Errorf("%s: comment lines = %v, want %v", path, lines[path], want[path])
		}
	}
}

// L23: Go docs on interface methods and unexported fields follow the same
// convention: the first word is the name.
func TestCheckNoCodeCommentsKeepsGoMemberDocs(t *testing.T) {
	root := t.TempDir()
	files := writeFiles(t, root, map[string]string{
		"a.go": "package a\n\ntype Runner interface {\n\t// Start runs it.\n\tStart(name string) error\n}\n\ntype opts struct {\n\t// mergeFrom is the source.\n\tmergeFrom string\n\t// explain the flag\n\tflag bool\n}\n\nvar (\n\t// pattern matches names.\n\tpattern = 1\n)\n",
	})

	lines := commentLines(t, root, files)

	if want := []int{11}; !reflect.DeepEqual(lines["a.go"], want) {
		t.Fatalf("a.go: comment lines = %v, want %v", lines["a.go"], want)
	}
}
