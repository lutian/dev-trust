package trust

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// RuleCommentSyntaxUnknown blocks a project file whose language has no known
// comment syntax, so no-code-comments cannot read it.
const RuleCommentSyntaxUnknown = "comment-syntax-unknown"

// CommentSyntax declares the comment markers of a language dev-trust does not
// know, under guardrails.comment_syntax keyed by file extension.
type CommentSyntax struct {
	Line  []string   `yaml:"line,omitempty"`
	Block [][]string `yaml:"block,omitempty"`
}

var declaredExtension = regexp.MustCompile(`^\.[a-z0-9][a-z0-9_+-]*$`)

func validateCommentSyntax(syntaxes map[string]CommentSyntax) error {
	for _, ext := range sortedSyntaxKeys(syntaxes) {
		s := syntaxes[ext]
		if !declaredExtension.MatchString(ext) {
			return fmt.Errorf("guardrails.comment_syntax: %q must be a lower-case file extension starting with a dot, such as \".xyz\"", ext)
		}
		if _, builtin := builtinSyntax(ext); builtin && !declarableBuiltinSyntaxes[ext] {
			return fmt.Errorf("guardrails.comment_syntax: %s already has a built-in comment syntax; remove the entry", ext)
		}
		if len(s.Line) == 0 && len(s.Block) == 0 {
			return fmt.Errorf("guardrails.comment_syntax: %s needs line markers or block delimiters", ext)
		}
		for _, marker := range s.Line {
			if strings.TrimSpace(marker) == "" {
				return fmt.Errorf("guardrails.comment_syntax: %s has an empty line marker", ext)
			}
		}
		for _, pair := range s.Block {
			if len(pair) != 2 || strings.TrimSpace(pair[0]) == "" || strings.TrimSpace(pair[1]) == "" {
				return fmt.Errorf("guardrails.comment_syntax: %s block %q must be [open, close]", ext, pair)
			}
		}
	}
	return nil
}

func sortedSyntaxKeys(syntaxes map[string]CommentSyntax) []string {
	keys := make([]string, 0, len(syntaxes))
	for ext := range syntaxes {
		keys = append(keys, ext)
	}
	sort.Strings(keys)
	return keys
}

// commentSyntaxWeakening reports declared syntaxes the current configuration
// removed or changed relative to the base.
func commentSyntaxWeakening(base, current map[string]CommentSyntax) []string {
	var details []string
	for _, ext := range sortedSyntaxKeys(base) {
		match, found := current[ext]
		switch {
		case !found:
			details = append(details, fmt.Sprintf("guardrails.comment_syntax %s removed", ext))
		case !sameSyntax(match, base[ext]):
			details = append(details, fmt.Sprintf("guardrails.comment_syntax %s changed", ext))
		}
	}
	return details
}

func sameSyntax(a, b CommentSyntax) bool {
	return fmt.Sprint(a.Line) == fmt.Sprint(b.Line) && fmt.Sprint(a.Block) == fmt.Sprint(b.Block)
}

type blockDelim struct {
	open, close string
	nested      bool
	lineStart   bool
	doc         bool
}

type stringDelim struct {
	open, close string
	escape      byte
	multiline   bool
	char        bool
}

// syntax is how one language writes comments and strings.
type syntax struct {
	line        []string
	startLine   []string
	block       []blockDelim
	strs        []stringDelim
	docLine     []string
	docBlock    []string
	docContains []string
	wordStart   bool
	notAfter    string
	notLine     []string
	directives  []string
	pragmas     []string
	modeLine    bool
	declDoc     *regexp.Regexp
	docNamed    bool
	rubyLits    bool
	charEscape  bool
	cssURL      bool
	markup      bool
	frontmatter bool
	razor       bool
}

var (
	dq        = stringDelim{open: `"`, close: `"`, escape: '\\'}
	dqMulti   = stringDelim{open: `"`, close: `"`, escape: '\\', multiline: true}
	sq        = stringDelim{open: `'`, close: `'`, escape: '\\'}
	sqRaw     = stringDelim{open: `'`, close: `'`, multiline: true}
	charLit   = stringDelim{open: `'`, close: `'`, escape: '\\', char: true}
	backtick  = stringDelim{open: "`", close: "`", escape: '\\', multiline: true}
	tripleDQ  = stringDelim{open: `"""`, close: `"""`, escape: '\\', multiline: true}
	tripleSQ  = stringDelim{open: `'''`, close: `'''`, escape: '\\', multiline: true}
	cBlock    = blockDelim{open: "/*", close: "*/"}
	cNested   = blockDelim{open: "/*", close: "*/", nested: true}
	cDocLines = []string{"///", "//!"}
	cDocBlock = []string{"/**", "/*!"}
)

func cFamily(strs []stringDelim, pragmas ...string) syntax {
	return syntax{line: []string{"//"}, block: []blockDelim{cBlock}, strs: strs, docLine: cDocLines, docBlock: cDocBlock, pragmas: pragmas}
}

func hashFamily(strs []stringDelim, pragmas ...string) syntax {
	return syntax{line: []string{"#"}, strs: strs, pragmas: pragmas, modeLine: true}
}

var (
	goSyntax = syntax{
		line: []string{"//"}, block: []blockDelim{cBlock},
		strs:       []stringDelim{dq, {open: "`", close: "`", multiline: true}, charLit},
		directives: []string{"//go:", "// +build", "//+build", "//export ", "//line ", "//nolint", "//lint:", "//extern "},
		declDoc:    regexp.MustCompile(`^(package|func|type|var|const)\b|^import\s+"C"|^\s+[A-Za-z_]\w*(\s+[^\s(=:]|\s*=[^=]|\(|\s*$)`),
		docNamed:   true,
	}
	jvmPragmas  = []string{"noinspection", "NOSONAR", "CHECKSTYLE", "scalastyle:", "scalafmt:", "codenarc-disable"}
	javaSyntax  = cFamily([]stringDelim{tripleDQ, dq, charLit}, jvmPragmas...)
	scalaSyntax = syntax{line: []string{"//"}, block: []blockDelim{cNested}, strs: []stringDelim{{open: `"""`, close: `"""`, multiline: true}, dq, charLit}, docBlock: cDocBlock, pragmas: jvmPragmas}
	groovySyntx = cFamily([]stringDelim{tripleDQ, tripleSQ, dq, sq}, jvmPragmas...)
	cPragmas    = []string{"NOLINT", "clang-format", "IWYU pragma", "cppcheck-suppress"}
	cSyntax     = cFamily([]stringDelim{dq, charLit}, cPragmas...)
	csSyntax    = cFamily([]stringDelim{{open: `"""`, close: `"""`, multiline: true}, {open: `@"`, close: `"`, multiline: true}, {open: `$@"`, close: `"`, multiline: true}, dq, charLit}, "ReSharper ", "Resharper ")
	swiftSyntax = syntax{line: []string{"//"}, block: []blockDelim{cNested}, strs: []stringDelim{tripleDQ, dq}, docLine: cDocLines, docBlock: cDocBlock, pragmas: []string{"swiftlint:", "swift-tools-version", "swift-format-ignore"}}
	rustSyntax  = syntax{line: []string{"//"}, block: []blockDelim{cNested}, strs: []stringDelim{{open: `r#"`, close: `"#`, multiline: true}, {open: `r"`, close: `"`, multiline: true}, dqMulti, charLit}, docLine: cDocLines, docBlock: cDocBlock, pragmas: []string{"SAFETY:", "rustfmt::skip"}}
	dartSyntax  = syntax{line: []string{"//"}, block: []blockDelim{cNested}, strs: []stringDelim{tripleDQ, tripleSQ, {open: `r'`, close: `'`}, {open: `r"`, close: `"`}, dq, sq}, docLine: cDocLines, docBlock: cDocBlock, pragmas: []string{"ignore:", "ignore_for_file:", "@dart"}}
	phpSyntax   = syntax{line: []string{"//", "#"}, block: []blockDelim{cBlock}, strs: []stringDelim{dqMulti, {open: `'`, close: `'`, escape: '\\', multiline: true}}, docBlock: []string{"/**"}, notLine: []string{"#["}, pragmas: []string{"phpcs:", "@phpstan-", "@psalm-", "@codeCoverageIgnore"}}
	cssSyntax   = syntax{block: []blockDelim{cBlock}, strs: []stringDelim{dq, sq}, pragmas: []string{"stylelint-"}}
	scssSyntax  = syntax{line: []string{"//"}, block: []blockDelim{cBlock}, strs: []stringDelim{dq, sq}, docLine: []string{"///"}, cssURL: true, pragmas: []string{"stylelint-"}}
	pyLike      = hashFamily([]stringDelim{tripleDQ, tripleSQ, dq, sq})
	rubySyntax  = func() syntax {
		s := hashFamily([]stringDelim{dq, sq, backtick}, "frozen_string_literal:", "encoding:", "coding:", "rubocop:", "typed:", "warn_indent:", "shareable_constant_value:", "-*-", ":nocov:")
		s.block = []blockDelim{{open: "=begin", close: "=end", lineStart: true}}
		s.notAfter = "?$"
		s.rubyLits = true
		s.declDoc = regexp.MustCompile(`^\s*(def|class|module|attr_reader|attr_writer|attr_accessor)\b|^\s*[A-Z]\w*\s*=[^=]`)
		return s
	}()
	shellSyntax = func() syntax {
		s := hashFamily([]stringDelim{dqMulti, sqRaw, backtick}, "shellcheck ")
		s.wordStart = true
		return s
	}()
	powershellSyntax = syntax{
		line: []string{"#"}, block: []blockDelim{{open: "<#", close: "#>"}},
		strs:        []stringDelim{{open: `@"`, close: `"@`, multiline: true}, {open: `@'`, close: `'@`, multiline: true}, {open: `"`, close: `"`, escape: '`', multiline: true}, sqRaw},
		docContains: []string{".SYNOPSIS", ".DESCRIPTION"}, wordStart: true, pragmas: []string{"Requires", "requires", "region", "endregion"},
	}
	perlSyntax = func() syntax {
		s := hashFamily([]stringDelim{dqMulti, {open: `'`, close: `'`, escape: '\\', multiline: true}}, "no critic", "perltidy", "-*-")
		s.wordStart = true
		for _, open := range []string{"=pod", "=head1", "=head2", "=head3", "=encoding", "=begin", "=over", "=item", "=for"} {
			s.block = append(s.block, blockDelim{open: open, close: "=cut", lineStart: true, doc: true})
		}
		return s
	}()
	rSyntax      = syntax{line: []string{"#"}, strs: []stringDelim{dqMulti, {open: `'`, close: `'`, escape: '\\', multiline: true}, {open: "`", close: "`"}}, docLine: []string{"#'"}, pragmas: []string{"nolint"}}
	elixirSyntax = func() syntax {
		s := hashFamily([]stringDelim{tripleDQ, tripleSQ, dqMulti, sq}, "credo:", "-*-")
		s.notAfter = "?"
		return s
	}()
	erlangSyntax = syntax{line: []string{"%"}, strs: []stringDelim{dqMulti, {open: `'`, close: `'`, escape: '\\'}}, notAfter: "$", modeLine: true, declDoc: regexp.MustCompile(`^-(spec|module|type|opaque|callback|record|export)\b|^[a-z]\w*\(`)}
	luaSyntax    = syntax{
		line:    []string{"--"},
		block:   []blockDelim{{open: "--[==[", close: "]==]"}, {open: "--[=[", close: "]=]"}, {open: "--[[", close: "]]"}},
		strs:    []stringDelim{{open: "[==[", close: "]==]", multiline: true}, {open: "[=[", close: "]=]", multiline: true}, {open: "[[", close: "]]", multiline: true}, dq, sq},
		docLine: []string{"---"}, pragmas: []string{"luacheck:", "stylua:", "selene:"},
	}
	sqlSyntax     = syntax{line: []string{"--"}, block: []blockDelim{cBlock}, strs: []stringDelim{{open: "$$", close: "$$", multiline: true}, {open: `'`, close: `'`, multiline: true}, {open: `"`, close: `"`}}, directives: []string{"/*+", "/*!", "--+"}}
	haskellSyntax = syntax{line: []string{"--"}, block: []blockDelim{{open: "{-", close: "-}", nested: true}}, strs: []stringDelim{dq, charLit}, docLine: []string{"-- |", "-- ^", "-- $", "-- *", "--|", "--^"}, docBlock: []string{"{-|", "{- |", "{-^", "{- ^"}, directives: []string{"{-#"}, pragmas: []string{"hlint", "HLINT", "ormolu-disable", "ormolu-enable"}}
	clojureSyntax = syntax{line: []string{";"}, strs: []stringDelim{dqMulti}, charEscape: true, pragmas: []string{"clj-kondo", "-*-"}, modeLine: true}
	lispSyntax    = syntax{line: []string{";"}, block: []blockDelim{{open: "#|", close: "|#", nested: true}}, strs: []stringDelim{dqMulti}, charEscape: true, modeLine: true}
	juliaSyntax   = syntax{line: []string{"#"}, block: []blockDelim{{open: "#=", close: "=#", nested: true}}, strs: []stringDelim{tripleDQ, dq, charLit}, modeLine: true}
	zigSyntax     = syntax{line: []string{"//"}, strs: []stringDelim{{open: `\\`, close: "\n"}, dq, charLit}, docLine: []string{"///", "//!"}}
	fsharpSyntax  = syntax{line: []string{"//"}, block: []blockDelim{{open: "(*", close: "*)", nested: true}}, strs: []stringDelim{{open: `"""`, close: `"""`, multiline: true}, dqMulti, charLit}, docLine: []string{"///"}}
	ocamlSyntax   = syntax{block: []blockDelim{{open: "(*", close: "*)", nested: true}}, strs: []stringDelim{dqMulti, charLit}, docBlock: []string{"(**"}, pragmas: []string{"ocamlformat"}}
	nimSyntax     = syntax{line: []string{"#"}, block: []blockDelim{{open: "##[", close: "]##", nested: true, doc: true}, {open: "#[", close: "]#", nested: true}}, strs: []stringDelim{tripleDQ, dq, charLit}, docLine: []string{"##"}}
	coffeeSyntax  = syntax{line: []string{"#"}, block: []blockDelim{{open: "###", close: "###"}}, strs: []stringDelim{tripleDQ, tripleSQ, dq, sq}, pragmas: []string{"eslint-", "coffeelint:"}}
	hashOnly      = hashFamily([]stringDelim{dq, sq})
	starlark      = hashFamily([]stringDelim{tripleDQ, tripleSQ, dq, sq}, "buildifier:")
	markupSyntax  = syntax{markup: true, pragmas: []string{"svelte-ignore", "prettier-ignore", "eslint-"}}
	astroSyntax   = syntax{markup: true, frontmatter: true, pragmas: []string{"prettier-ignore", "eslint-"}}
	erbSyntax     = syntax{block: []blockDelim{{open: "<%#", close: "%>"}, {open: "<!--", close: "-->"}}}
	eexSyntax     = syntax{block: []blockDelim{{open: "<%!--", close: "--%>"}, {open: "<%#", close: "%>"}, {open: "<!--", close: "-->"}}}
	hbsSyntax     = syntax{block: []blockDelim{{open: "{{!--", close: "--}}"}, {open: "{{!", close: "}}"}, {open: "<!--", close: "-->"}}}
	jinjaSyntax   = syntax{block: []blockDelim{{open: "{#", close: "#}"}, {open: "<!--", close: "-->"}}}
	goTmplSyntax  = syntax{block: []blockDelim{{open: "{{/*", close: "*/"}, {open: "{{- /*", close: "*/"}, {open: "<!--", close: "-->"}}}
	batchSyntax   = syntax{startLine: []string{"REM", "@REM", "::"}, strs: []stringDelim{{open: `"`, close: `"`}}}
	nixSyntax     = syntax{line: []string{"#"}, block: []blockDelim{cBlock}, strs: []stringDelim{{open: "''", close: "''", multiline: true}, dqMulti}}
	vimSyntax     = syntax{startLine: []string{`"`}, strs: []stringDelim{{open: `'`, close: `'`}, dq}}
	vbSyntax      = syntax{line: []string{"'"}, startLine: []string{"REM"}, strs: []stringDelim{{open: `"`, close: `"`}}, docLine: []string{"'''"}}
	solSyntax     = cFamily([]stringDelim{dq, sq}, "solhint-disable", "solhint-enable", "slither-disable", "SPDX-License-Identifier:")
	bicepSyntax   = syntax{line: []string{"//"}, block: []blockDelim{cBlock}, strs: []stringDelim{{open: "'''", close: "'''", multiline: true}, sq}}
	razorSyntax   = syntax{razor: true, block: []blockDelim{{open: "@*", close: "*@"}, {open: "<!--", close: "-->"}}}
	gherkinSyntax = syntax{startLine: []string{"#"}, pragmas: []string{"language:"}}
	pugSyntax     = syntax{startLine: []string{"//"}}
	ftlSyntax     = syntax{block: []blockDelim{{open: "<#--", close: "-->"}, {open: "[#--", close: "--]"}, {open: "<!--", close: "-->"}}}
	edgeSyntax    = syntax{block: []blockDelim{{open: "{{--", close: "--}}"}, {open: "<!--", close: "-->"}}}
	makoSyntax    = syntax{startLine: []string{"##"}, block: []blockDelim{{open: "<%doc>", close: "</%doc>"}, {open: "<!--", close: "-->"}}}
	liquidSyntax  = syntax{block: []blockDelim{{open: "{% comment %}", close: "{% endcomment %}"}, {open: "{%- comment -%}", close: "{%- endcomment -%}"}, {open: "{% #", close: "%}"}, {open: "<!--", close: "-->"}}}
)

var builtinSyntaxes = map[string]syntax{
	".go":   goSyntax,
	".java": javaSyntax, ".scala": scalaSyntax, ".sc": scalaSyntax, ".sbt": scalaSyntax,
	".groovy": groovySyntx, ".gradle": groovySyntx, ".gvy": groovySyntx,
	".c": cSyntax, ".h": cSyntax, ".cc": cSyntax, ".cpp": cSyntax, ".cxx": cSyntax, ".c++": cSyntax,
	".hh": cSyntax, ".hpp": cSyntax, ".hxx": cSyntax, ".h++": cSyntax, ".ino": cSyntax, ".m": cSyntax, ".mm": cSyntax,
	".cs": csSyntax, ".csx": csSyntax,
	".swift": swiftSyntax, ".rs": rustSyntax, ".dart": dartSyntax, ".php": phpSyntax,
	".css": cssSyntax, ".scss": scssSyntax, ".sass": scssSyntax, ".less": scssSyntax, ".styl": scssSyntax,
	".pyi": pyLike, ".pyw": pyLike,
	".rb": rubySyntax, ".rake": rubySyntax, ".gemspec": rubySyntax, ".ru": rubySyntax,
	".sh": shellSyntax, ".bash": shellSyntax, ".zsh": shellSyntax, ".ksh": shellSyntax, ".fish": shellSyntax,
	".ps1": powershellSyntax, ".psm1": powershellSyntax,
	".pl": perlSyntax, ".pm": perlSyntax, ".t": perlSyntax,
	".r":  rSyntax,
	".ex": elixirSyntax, ".exs": elixirSyntax, ".erl": erlangSyntax, ".hrl": erlangSyntax,
	".lua": luaSyntax, ".sql": sqlSyntax, ".hs": haskellSyntax,
	".clj": clojureSyntax, ".cljs": clojureSyntax, ".cljc": clojureSyntax, ".bb": clojureSyntax,
	".lisp": lispSyntax, ".lsp": lispSyntax, ".cl": lispSyntax, ".el": lispSyntax, ".scm": lispSyntax, ".ss": lispSyntax, ".rkt": lispSyntax,
	".jl": juliaSyntax, ".zig": zigSyntax, ".fs": fsharpSyntax, ".fsi": fsharpSyntax, ".fsx": fsharpSyntax,
	".ml": ocamlSyntax, ".mli": ocamlSyntax, ".nim": nimSyntax, ".cr": hashOnly, ".coffee": coffeeSyntax,
	".tcl": hashOnly, ".awk": hashOnly, ".cmake": hashOnly, ".mk": hashOnly, ".mak": hashOnly, ".bzl": starlark, ".star": starlark,
	".html": markupSyntax, ".htm": markupSyntax, ".xhtml": markupSyntax, ".vue": markupSyntax, ".svelte": markupSyntax, ".astro": astroSyntax,
	".erb": erbSyntax, ".ejs": erbSyntax, ".eex": eexSyntax, ".heex": eexSyntax, ".leex": eexSyntax,
	".hbs": hbsSyntax, ".handlebars": hbsSyntax, ".mustache": hbsSyntax,
	".tpl": goTmplSyntax, ".tmpl": goTmplSyntax, ".gotmpl": goTmplSyntax,
	".bat": batchSyntax, ".cmd": batchSyntax, ".nix": nixSyntax, ".vim": vimSyntax, ".vb": vbSyntax,
	".xaml": markupSyntax, ".feature": gherkinSyntax, ".pug": pugSyntax, ".ftl": ftlSyntax, ".liquid": liquidSyntax, ".vbs": vbSyntax,
	".sol": solSyntax, ".bicep": bicepSyntax, ".razor": razorSyntax, ".cshtml": razorSyntax,
	".jinja": jinjaSyntax, ".jinja2": jinjaSyntax, ".j2": jinjaSyntax, ".twig": jinjaSyntax, ".njk": jinjaSyntax,
	".edge": edgeSyntax, ".mako": makoSyntax,
}

// declarableBuiltinSyntaxes got a built-in syntax after projects could be
// told to declare one: a declaration stays valid and wins.
var declarableBuiltinSyntaxes = map[string]bool{".xaml": true, ".feature": true, ".pug": true, ".ftl": true, ".liquid": true, ".vbs": true, ".edge": true, ".mako": true}

// legacyLexed are extensions the original lexers read as one of their
// languages for comments only.
var legacyLexed = map[string]language{".mts": langTypeScript, ".cts": langTypeScript}

func builtinSyntax(ext string) (syntax, bool) {
	if s, ok := builtinSyntaxes[ext]; ok {
		return s, true
	}
	if _, ok := legacyLexed[ext]; ok {
		return syntax{}, true
	}
	return syntax{}, languageForPath("x"+ext) != langUnknown
}

// nonSourceExtensions are docs, data, configuration, schemas, assets, fonts,
// lock files and binaries: no-code-comments does not read them.
var nonSourceExtensions = map[string]bool{}

func init() {
	for _, ext := range strings.Fields(`
		.md .mdx .markdown .rst .txt .adoc .asciidoc .org .tex .pdf .doc .docx .rtf .odt .rmd .ipynb .license .1 .man
		.json .jsonc .json5 .ndjson .geojson .csv .tsv .xml .xsd .xsl .yaml .yml .toml .ini .cfg .conf .properties .env .editorconfig
		.lock .lockb .sum .mod .work .plist .pbxproj .xcconfig .xcscheme .xcworkspacedata .xcsettings .entitlements .storyboard .xib .iml .sln .csproj .fsproj .vbproj .props .targets .resx .psd1
		.jsonl .mdc .drawio .excalidraw .http .graphqls .mmd .mermaid .code-workspace .dcproj .config .pro
		.proto .pb .graphql .gql .tf .tfvars .hcl .prisma .avsc .thrift .edn .arb .po .pot .mo .strings .stringsdict .xliff .xlf
		.svg .png .jpg .jpeg .gif .webp .ico .icns .bmp .tif .tiff .avif .heic .psd .ai .sketch .fig .xcf .eps
		.mp3 .mp4 .wav .ogg .oga .webm .mov .avi .flac .m4a .aac .mkv
		.ttf .otf .woff .woff2 .eot
		.zip .tar .gz .tgz .bz2 .xz .zst .7z .rar .jar .war .aar .apk .aab .ipa .exe .dll .so .dylib .a .o .obj .class .pyc .pyo .wasm .bin .dat .db .sqlite .sqlite3
		.keystore .jks .p12 .pfx .pem .crt .cer .key .der .pub .asc .gpg .sig
		.snap .snapshot .golden .patch .diff .log .map .har .webmanifest .gitkeep .keep .bak .tmp .swp
	`) {
		nonSourceExtensions[ext] = true
	}
}

// commentScanner resolves how no-code-comments reads rel. known is false
// when the file is source of a language without a known or declared syntax;
// skip is true when the file is out of scope (docs, data, assets, dev-trust's
// own files).
type commentScanner struct {
	lang   language
	syntax syntax
	legacy bool
}

func resolveCommentScanner(rel, content string, declared map[string]CommentSyntax) (scanner commentScanner, known, skip bool) {
	clean := path.Clean(rel)
	if strings.HasPrefix(clean, ".dev-trust/") || strings.HasPrefix(clean, "odd/") {
		return commentScanner{}, false, true
	}
	if ext := path.Ext(clean); exampleSuffixes[strings.ToLower(ext)] {
		inner := strings.TrimSuffix(clean, ext)
		innerBase := path.Base(inner)
		if innerExt := path.Ext(innerBase); innerExt != "" && innerExt != innerBase {
			return resolveCommentScanner(inner, content, declared)
		}
		return commentScanner{}, false, true
	}
	if lang := languageForPath(clean); lang != langUnknown {
		return commentScanner{lang: lang, legacy: true}, true, false
	}
	base := path.Base(clean)
	if isConfigVariant(base) {
		return commentScanner{}, false, true
	}
	ext := strings.ToLower(path.Ext(base))
	if lang, ok := legacyLexed[ext]; ok {
		return commentScanner{lang: lang, legacy: true}, true, false
	}
	if d, ok := declared[ext]; ok && declarableBuiltinSyntaxes[ext] {
		return commentScanner{syntax: declaredSyntax(d)}, true, false
	}
	if s, ok := builtinSyntaxes[ext]; ok {
		return commentScanner{syntax: s}, true, false
	}
	if d, ok := declared[ext]; ok {
		return commentScanner{syntax: declaredSyntax(d)}, true, false
	}
	if ext == "" || ext == base {
		if s, ok := shebangSyntax(content); ok {
			return commentScanner{syntax: s}, true, false
		}
		return commentScanner{}, false, true
	}
	if nonSourceExtensions[ext] {
		return commentScanner{}, false, true
	}
	return commentScanner{}, false, false
}

// isConfigVariant reports per-environment copies of files out of scope by
// name: .env.production, Dockerfile.develop, postgres.Dockerfile.
func isConfigVariant(base string) bool {
	lower := strings.ToLower(base)
	for _, name := range []string{".env", "dockerfile", "containerfile"} {
		if strings.HasPrefix(lower, name+".") || strings.HasSuffix(lower, "."+name) {
			return true
		}
	}
	return false
}

// exampleSuffixes mark a copy to fill in (.env.example, phpunit.xml.dist):
// the file is read by its inner extension, and is out of scope without one.
var exampleSuffixes = map[string]bool{".example": true, ".sample": true, ".template": true, ".dist": true, ".draft": true}

func declaredSyntax(d CommentSyntax) syntax {
	s := syntax{line: append([]string{}, d.Line...), strs: []stringDelim{dq, sq}}
	for _, pair := range d.Block {
		s.block = append(s.block, blockDelim{open: pair[0], close: pair[1]})
	}
	return s
}

// shebangSyntax reads an extensionless script by its interpreter; any other
// interpreter writes # comments like the shebang itself.
func shebangSyntax(content string) (syntax, bool) {
	if !strings.HasPrefix(content, "#!") {
		return syntax{}, false
	}
	first := content
	if end := strings.IndexByte(content, '\n'); end >= 0 {
		first = content[:end]
	}
	fields := strings.Fields(strings.TrimPrefix(first, "#!"))
	interpreter := ""
	for _, f := range fields {
		name := path.Base(f)
		if name == "env" || strings.HasPrefix(f, "-") {
			continue
		}
		interpreter = name
		break
	}
	switch {
	case strings.HasPrefix(interpreter, "python"):
		return pyLike, true
	case strings.HasPrefix(interpreter, "ruby"):
		return rubySyntax, true
	case strings.HasPrefix(interpreter, "perl"):
		return perlSyntax, true
	case interpreter == "pwsh" || interpreter == "powershell":
		return powershellSyntax, true
	case interpreter == "node" || interpreter == "deno" || interpreter == "bun":
		return syntax{line: []string{"//"}, block: []blockDelim{cBlock}, strs: []stringDelim{dq, sq, backtick}, docBlock: []string{"/**"}}, true
	case interpreter == "lua":
		return luaSyntax, true
	case interpreter == "Rscript":
		return rSyntax, true
	case interpreter == "elixir":
		return elixirSyntax, true
	}
	return shellSyntax, true
}

func (s commentScanner) scan(src string) scannedSource {
	if s.legacy {
		return scanSource(s.lang, src)
	}
	return scanWithSyntax(s.syntax, src)
}

// scanWithSyntax splits src into code and comments like scanSource, by a
// syntax table.
func scanWithSyntax(s syntax, src string) scannedSource {
	var out []byte
	var comments []comment
	switch {
	case s.markup:
		out, comments = scanMarkup(s, src)
	case s.razor:
		out, comments = scanRazor(s, src)
	default:
		out, comments = scanRegion(s, src, 1)
	}
	lines := strings.Split(src, "\n")
	markDeclarationDocs(s, lines, strings.Split(string(out), "\n"), comments)
	return scannedSource{lines: lines, code: strings.Split(string(out), "\n"), comments: comments}
}

func scanRegion(s syntax, src string, firstLine int) ([]byte, []comment) {
	in := []byte(src)
	out := make([]byte, len(in))
	copy(out, in)
	var comments []comment
	line := firstLine
	blank := func(from, to int) {
		for k := from; k < to; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
	}
	count := func(from, to int) int {
		return strings.Count(src[from:to], "\n")
	}
	atLineStart := func(i int) bool { return i == 0 || in[i-1] == '\n' }

	for i := 0; i < len(in); {
		c := in[i]
		if c == '\n' {
			line++
			i++
			continue
		}
		if s.charEscape && c == '\\' && i+1 < len(in) {
			i += 2
			continue
		}
		if s.cssURL && hasPrefixFold(src[i:], "url(") {
			if end := strings.IndexByte(src[i:], ')'); end >= 0 && !strings.Contains(src[i:i+end], "\n") {
				i += end + 1
				continue
			}
		}
		if b, ok := matchBlock(s, src, i, atLineStart(i)); ok {
			stop := blockEnd(src, i, b)
			kind := commentBlock
			if b.doc || hasAnyPrefix(src[i:], s.docBlock) || containsAny(src[i:stop], s.docContains) {
				kind = commentDoc
			}
			text := src[i:stop]
			comments = append(comments, comment{line: line, kind: kind, text: text, body: blockBody(text, b), endLine: line + count(i, stop)})
			blank(i, stop)
			line += count(i, stop)
			i = stop
			continue
		}
		if s.rubyLits && (c == '/' || c == '%') {
			if end, ok := rubyLiteralEnd(src, i); ok {
				blank(i+1, end)
				i = end
				continue
			}
		}
		if marker, ok := matchStartLine(s, src, i); ok {
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			text := src[i : i+end]
			comments = append(comments, comment{line: line, kind: commentLine, text: text, body: lineBody(text, marker), endLine: line})
			blank(i, i+end)
			i += end
			continue
		}
		if str, ok := matchString(s, src, i); ok {
			j, closed := stringEnd(src, i, str)
			blank(i+len(str.open), j)
			line += count(i+len(str.open), j)
			i = j
			if closed {
				i += len(str.close)
			}
			if i > len(in) {
				i = len(in)
			}
			continue
		}
		if marker, ok := matchLine(s, src, i); ok {
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			text := src[i : i+end]
			kind := commentLine
			if hasAnyPrefix(text, s.docLine) && !strings.HasPrefix(text, marker+marker+marker+marker) {
				kind = commentDoc
			}
			comments = append(comments, comment{line: line, kind: kind, text: text, body: lineBody(text, marker), endLine: line})
			blank(i, i+end)
			i += end
			continue
		}
		i++
	}
	return out, comments
}

func matchBlock(s syntax, src string, i int, lineStart bool) (blockDelim, bool) {
	best, found := blockDelim{}, false
	for _, b := range s.block {
		if b.lineStart && !lineStart {
			continue
		}
		if strings.HasPrefix(src[i:], b.open) && (!found || len(b.open) > len(best.open)) {
			best, found = b, true
		}
	}
	return best, found
}

func blockEnd(src string, i int, b blockDelim) int {
	depth := 1
	for j := i + len(b.open); j < len(src); {
		if b.lineStart && strings.HasPrefix(src[j:], "\n"+b.close) {
			end := j + 1 + len(b.close)
			if nl := strings.IndexByte(src[end:], '\n'); nl >= 0 {
				return end + nl
			}
			return len(src)
		}
		if !b.lineStart && strings.HasPrefix(src[j:], b.close) {
			depth--
			if depth == 0 || !b.nested {
				return j + len(b.close)
			}
			j += len(b.close)
			continue
		}
		if b.nested && strings.HasPrefix(src[j:], b.open) {
			depth++
			j += len(b.open)
			continue
		}
		j++
	}
	return len(src)
}

func matchString(s syntax, src string, i int) (stringDelim, bool) {
	best, found := stringDelim{}, false
	for _, str := range s.strs {
		if !strings.HasPrefix(src[i:], str.open) || (found && len(str.open) <= len(best.open)) {
			continue
		}
		if str.char && !isCharLiteral(src[i:]) {
			continue
		}
		best, found = str, true
	}
	return best, found
}

// isCharLiteral is true for 'x', '\n' or '\u{..}', so a lifetime ('a), a
// prime (x') or a digit separator (1'000) is not read as a string.
func isCharLiteral(rest string) bool {
	if len(rest) < 3 {
		return false
	}
	if rest[1] == '\\' {
		end := strings.IndexByte(rest[2:], '\'')
		return end >= 0 && end < 12 && !strings.Contains(rest[2:2+end], "\n")
	}
	_, size := utf8.DecodeRuneInString(rest[1:])
	return 1+size < len(rest) && rest[1+size] == '\'' && rest[1] != '\n'
}

func stringEnd(src string, i int, str stringDelim) (int, bool) {
	j := i + len(str.open)
	for j < len(src) {
		if strings.HasPrefix(src[j:], str.close) {
			return j, true
		}
		if str.escape != 0 && src[j] == str.escape && j+1 < len(src) {
			j += 2
			continue
		}
		if src[j] == '\n' && !str.multiline {
			return j, false
		}
		j++
	}
	return len(src), false
}

func matchLine(s syntax, src string, i int) (string, bool) {
	if hasAnyPrefix(src[i:], s.notLine) {
		return "", false
	}
	if i > 0 && strings.IndexByte(s.notAfter, src[i-1]) >= 0 {
		return "", false
	}
	for _, marker := range s.line {
		if !strings.HasPrefix(src[i:], marker) {
			continue
		}
		if s.wordStart && i > 0 && !strings.ContainsRune(" \t\r\n;|&()", rune(src[i-1])) {
			return "", false
		}
		return marker, true
	}
	return "", false
}

// matchStartLine matches a marker that opens a comment only as the first
// word of a line (REM, ::, a Vim "), in any letter case.
func matchStartLine(s syntax, src string, i int) (string, bool) {
	if len(s.startLine) == 0 {
		return "", false
	}
	for k := i - 1; k >= 0 && src[k] != '\n'; k-- {
		if src[k] != ' ' && src[k] != '\t' {
			return "", false
		}
	}
	for _, marker := range s.startLine {
		if !hasPrefixFold(src[i:], marker) {
			continue
		}
		after := i + len(marker)
		if isWordByte(marker[len(marker)-1]) && after < len(src) && isWordByte(src[after]) {
			continue
		}
		return src[i:after], true
	}
	return "", false
}

func lineBody(text, marker string) string {
	body := strings.TrimPrefix(text, marker)
	for strings.HasPrefix(body, marker) {
		body = strings.TrimPrefix(body, marker)
	}
	return strings.TrimSpace(strings.TrimLeft(body, "!/*|^"))
}

func blockBody(text string, b blockDelim) string {
	body := strings.TrimSuffix(strings.TrimPrefix(text, b.open), b.close)
	return strings.TrimSpace(strings.TrimLeft(body, "*!#-|^ \t"))
}

// scanMarkup reads <!-- --> comments in markup and the script and style
// parts with their own languages.
func scanMarkup(s syntax, src string) ([]byte, []comment) {
	out := []byte(src)
	var comments []comment
	line := 1
	merge := func(from int, part string, lang string) {
		var partOut []byte
		var partComments []comment
		if lang == "css" {
			partOut, partComments = scanRegion(cssSyntax, part, line)
		} else if lang == "scss" {
			partOut, partComments = scanRegion(scssSyntax, part, line)
		} else {
			scanned := scanSource(langTypeScript, part)
			partOut = []byte(strings.Join(scanned.code, "\n"))
			for _, c := range scanned.comments {
				c.line += line - 1
				c.endLine = c.line + strings.Count(c.text, "\n")
				c.body = strings.TrimSpace(strings.TrimLeft(c.text, "/#*"))
				partComments = append(partComments, c)
			}
		}
		copy(out[from:from+len(part)], partOut)
		comments = append(comments, partComments...)
	}
	i := 0
	if s.frontmatter && strings.HasPrefix(src, "---\n") {
		if end := strings.Index(src[4:], "\n---"); end >= 0 {
			line = 2
			merge(4, src[4:4+end], "ts")
			line = 2 + strings.Count(src[4:4+end], "\n")
			i = 4 + end
		}
	}
	for i < len(src) {
		switch {
		case src[i] == '\n':
			line++
			i++
		case strings.HasPrefix(src[i:], "<!--"):
			end := strings.Index(src[i+4:], "-->")
			stop := len(src)
			if end >= 0 {
				stop = i + 4 + end + 3
			}
			text := src[i:stop]
			comments = append(comments, comment{line: line, kind: commentBlock, text: text, body: blockBody(text, blockDelim{open: "<!--", close: "-->"}), endLine: line + strings.Count(text, "\n")})
			for k := i; k < stop; k++ {
				if out[k] != '\n' {
					out[k] = ' '
				}
			}
			line += strings.Count(text, "\n")
			i = stop
		case hasPrefixFold(src[i:], "<script") || hasPrefixFold(src[i:], "<style"):
			tag := "script"
			if hasPrefixFold(src[i:], "<style") {
				tag = "style"
			}
			next := i + len(tag) + 1
			if next < len(src) && src[next] != '>' && src[next] != ' ' && src[next] != '\n' && src[next] != '\t' {
				i++
				continue
			}
			openEnd := strings.IndexByte(src[i:], '>')
			if openEnd < 0 {
				i = len(src)
				continue
			}
			openTag := src[i : i+openEnd+1]
			line += strings.Count(openTag, "\n")
			start := i + openEnd + 1
			closeAt := indexFold(src[start:], "</"+tag)
			stop := len(src)
			if closeAt >= 0 {
				stop = start + closeAt
			}
			lang := "ts"
			if tag == "style" {
				lang = "css"
				if strings.Contains(openTag, "scss") || strings.Contains(openTag, "less") || strings.Contains(openTag, "sass") || strings.Contains(openTag, "stylus") {
					lang = "scss"
				}
			}
			merge(start, src[start:stop], lang)
			line += strings.Count(src[start:stop], "\n")
			i = stop
			if i == start {
				i++
			}
			if closeAt >= 0 {
				i = stop + len("</"+tag)
			}
		default:
			i++
		}
	}
	return out, comments
}

// markDeclarationDocs marks the comments directly above a declaration as doc
// comments, for languages whose doc comments are ordinary comments.
func markDeclarationDocs(s syntax, lines, code []string, comments []comment) {
	if s.declDoc == nil {
		return
	}
	commentOnly := map[int]bool{}
	startsAt := map[int]comment{}
	for _, c := range comments {
		startsAt[c.line] = c
		for l := c.line; l <= c.endLine; l++ {
			if l-1 < len(code) && strings.TrimSpace(code[l-1]) == "" {
				commentOnly[l] = true
			}
		}
	}
	var inBody []bool
	if s.docNamed {
		inBody = bodyLines(code)
	}
	for k := range comments {
		c := &comments[k]
		if c.kind == commentDoc || !commentOnly[c.line] {
			continue
		}
		next := c.endLine + 1
		for commentOnly[next] {
			next++
		}
		if next-1 >= len(lines) || !s.declDoc.MatchString(lines[next-1]) {
			continue
		}
		if s.docNamed {
			first := c.line
			for commentOnly[first-1] {
				first--
			}
			if (first < len(inBody) && inBody[first]) || !namesDeclaration(startsAt[first], lines, next) {
				continue
			}
		}
		c.kind = commentDoc
	}
}

var (
	goDeclName  = regexp.MustCompile(`^(?:func\s+(?:\([^)]*\)\s*)?|type\s+|var\s+|const\s+)([A-Za-z_]\w*)|^\s+([A-Za-z_]\w*)`)
	goGroupOpen = regexp.MustCompile(`^(type|var|const)\s*\($`)
	goGroupItem = regexp.MustCompile(`^\s+([A-Za-z_]\w*)`)
)

// namesDeclaration reports whether the doc block starting with c follows the
// Go doc convention for the declaration at line decl: its first word (after
// an optional article) is the declared name, "Package" for a package clause.
// The cgo preamble above import "C" is kept whatever it says.
func namesDeclaration(c comment, lines []string, decl int) bool {
	line := strings.TrimRight(lines[decl-1], " \t\r")
	if strings.HasPrefix(line, "import") {
		return true
	}
	words := strings.Fields(c.body)
	if len(words) == 0 {
		return false
	}
	if strings.HasPrefix(line, "package") {
		return words[0] == "Package"
	}
	var names []string
	if goGroupOpen.MatchString(line) {
		for l := decl; l < len(lines) && strings.TrimSpace(lines[l]) != ")"; l++ {
			if m := goGroupItem.FindStringSubmatch(lines[l]); m != nil {
				names = append(names, m[1])
			}
		}
	} else if m := goDeclName.FindStringSubmatch(line); m != nil {
		names = append(names, m[1]+m[2])
	}
	first := strings.TrimRight(words[0], ",.:")
	if (first == "A" || first == "An" || first == "The") && len(words) > 1 && contains(names, strings.TrimRight(words[1], ",.:")) {
		return true
	}
	return contains(names, first)
}

// checkSyntaxComments is checkComments for languages read by a syntax table:
// doc comments, tool directives, a first-line shebang or Emacs mode line,
// and the shared pragmas stay allowed.
func checkSyntaxComments(s syntax, src scannedSource, add func(int, string, string)) {
	inBody := bodyLines(src.code)
	for _, c := range src.comments {
		if c.kind == commentDoc && !misplacedDoc(src, inBody, c) {
			continue
		}
		if c.line == 1 && (strings.HasPrefix(c.text, "#!") || (s.modeLine && strings.Contains(c.text, "-*-"))) {
			continue
		}
		if hasAnyPrefix(c.text, s.directives) || isPragma(c.body) || hasAnyPrefix(c.body, s.pragmas) {
			continue
		}
		add(c.line, RuleNoCodeComments, "explanatory comments are banned; name the code so it explains itself (doc comments on public API are allowed)")
	}
}

func commentSyntaxUnknownMessage(root, rel string) string {
	ext := strings.ToLower(path.Ext(rel))
	return fmt.Sprintf("no-code-comments cannot read %s: the extension %q has no known comment syntax; declare it under guardrails.comment_syntax in %s with the markers the language really uses, for example comment_syntax: {%q: {line: [\"//\"], block: [[\"/*\", \"*/\"]]}}, and rerun 'dev-trust check --cwd %s'", rel, ext, ConfigRelPath, ext, root)
}

func hasAnyPrefix(text string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

func containsAny(text string, parts []string) bool {
	for _, p := range parts {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

func hasPrefixFold(text, prefix string) bool {
	return len(text) >= len(prefix) && strings.EqualFold(text[:len(prefix)], prefix)
}

func indexFold(text, sub string) int {
	return strings.Index(strings.ToLower(text), strings.ToLower(sub))
}
