package trust

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// RuleImportSyntaxUnknown blocks a source file whose language has no import
// reader while feature isolation or the architecture check needs its imports.
const RuleImportSyntaxUnknown = "import-syntax-unknown"

// ImportSyntax declares how a language dev-trust does not know writes its
// imports, under guardrails.import_syntax keyed by file extension. Each
// pattern captures the imported name in its first non-empty group; the
// separator splits the name into folders; roots are the project folders the
// name is relative to (anywhere in the project when empty). A name starting
// with ./ or ../ is a path relative to the importing file. An empty list
// (patterns: []) declares a language without imports.
type ImportSyntax struct {
	Patterns  []string `yaml:"patterns"`
	Separator string   `yaml:"separator,omitempty"`
	Roots     []string `yaml:"roots,omitempty"`
}

func validateImportSyntax(syntaxes map[string]ImportSyntax) error {
	for _, ext := range sortedImportKeys(syntaxes) {
		s := syntaxes[ext]
		if !declaredExtension.MatchString(ext) {
			return fmt.Errorf("guardrails.import_syntax: %q must be a lower-case file extension starting with a dot, such as \".xyz\"", ext)
		}
		if _, builtin := builtinImportReaders[ext]; builtin || legacyImportLanguage(ext) != langUnknown {
			return fmt.Errorf("guardrails.import_syntax: %s already has a built-in import reader; remove the entry", ext)
		}
		if s.Patterns == nil {
			return fmt.Errorf("guardrails.import_syntax: %s needs patterns (patterns: [] declares a language without imports)", ext)
		}
		for _, pattern := range s.Patterns {
			re, err := regexp.Compile(pattern)
			if err != nil || re.NumSubexp() == 0 {
				return fmt.Errorf("guardrails.import_syntax: %s pattern %q must compile and capture the imported name in a group", ext, pattern)
			}
		}
		for _, root := range s.Roots {
			clean := path.Clean(filepath.ToSlash(root))
			if root == "" || path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
				return fmt.Errorf("guardrails.import_syntax: %s root %q must be a project-relative folder", ext, root)
			}
		}
	}
	return nil
}

func sortedImportKeys(syntaxes map[string]ImportSyntax) []string {
	keys := make([]string, 0, len(syntaxes))
	for ext := range syntaxes {
		keys = append(keys, ext)
	}
	sort.Strings(keys)
	return keys
}

// importSyntaxWeakening reports declared import syntaxes the current
// configuration removed or changed relative to the base.
func importSyntaxWeakening(base, current map[string]ImportSyntax) []string {
	var details []string
	for _, ext := range sortedImportKeys(base) {
		match, found := current[ext]
		switch {
		case !found:
			details = append(details, fmt.Sprintf("guardrails.import_syntax %s removed", ext))
		case fmt.Sprintf("%q", match) != fmt.Sprintf("%q", base[ext]):
			details = append(details, fmt.Sprintf("guardrails.import_syntax %s changed", ext))
		}
	}
	return details
}

func importSyntaxUnknownMessage(root, rel, check string) string {
	ext := strings.ToLower(path.Ext(rel))
	example := `{%q: {patterns: ["^\\s*import\\s+([\\w.]+)"], separator: ".", roots: ["src"]}}`
	return fmt.Sprintf("%s cannot read the imports of %s: the extension %q has no known import syntax; declare it under guardrails.import_syntax in %s with the pattern, separator and source roots the language really uses, for example import_syntax: "+example+", and rerun 'dev-trust check --cwd %s'", check, rel, ext, ConfigRelPath, ext, root)
}

// legacyImportLanguage is the language whose original import reader (the
// TypeScript, Python or Kotlin one) reads ext.
func legacyImportLanguage(ext string) language {
	if lang := languageForPath("x" + ext); lang != langUnknown {
		return lang
	}
	switch ext {
	case ".mts", ".cts", ".vue", ".svelte", ".astro", ".coffee":
		return langTypeScript
	case ".pyi", ".pyw":
		return langPython
	}
	return langUnknown
}

// noImportExtensions are languages without imports between project files
// (queries, batch and VBScript files, build and make files, HTML, XAML and
// view templates, Gherkin features).
var noImportExtensions = map[string]bool{}

func init() {
	for _, ext := range strings.Fields(`
		.sql .bat .cmd .awk .vim .mk .mak .cmake .gradle .sbt
		.html .htm .xhtml .erb .ejs .eex .heex .leex .hbs .handlebars .mustache
		.tpl .tmpl .gotmpl .jinja .jinja2 .j2 .twig .njk .edge .mako
		.xaml .feature .ftl .liquid .pug .vbs
	`) {
		noImportExtensions[ext] = true
	}
}

type importStatus int

const (
	importRead importStatus = iota
	importLegacy
	importOutOfScope
	importUnknown
)

// importReaderFor resolves how rel's imports are read: a built-in or
// declared reader, the original TypeScript/Python/Kotlin reader, out of
// scope (no imports, docs, data, assets, extensionless scripts) or unknown.
func importReaderFor(rel string, declared map[string]ImportSyntax) (importReader, importStatus) {
	clean := path.Clean(rel)
	if strings.HasPrefix(clean, ".dev-trust/") || strings.HasPrefix(clean, "odd/") {
		return nil, importOutOfScope
	}
	base := path.Base(clean)
	ext := strings.ToLower(path.Ext(base))
	switch {
	case ext == "" || ext == base || exampleSuffixes[ext] || isConfigVariant(base):
		return nil, importOutOfScope
	case legacyImportLanguage(ext) != langUnknown:
		return nil, importLegacy
	}
	if reader, ok := builtinImportReaders[ext]; ok {
		return reader, importRead
	}
	if d, ok := declared[ext]; ok {
		return declaredImportReader(d), importRead
	}
	if nonSourceExtensions[ext] || noImportExtensions[ext] {
		return nil, importOutOfScope
	}
	return nil, importUnknown
}

type refKind int

const (
	// refExact names a file path; exts are tried after the bare path.
	refExact refKind = iota
	// refFolder names a folder and resolves to a file directly in it.
	refFolder
	// refModule names a module folder at any depth (Swift).
	refModule
	// refSymbol is a package path: its longest prefix that is a file
	// (without extension) or a folder.
	refSymbol
)

type importCandidate struct {
	path string
	// suffix matches path against the end of project paths.
	suffix bool
	// min is the fewest segments a refSymbol prefix keeps.
	min int
}

type importRef struct {
	line  int
	spec  string
	kind  refKind
	cands []importCandidate
	exts  []string
	// modStem also accepts a prefix's module file, such as Rust's mod.rs.
	modStem string
	// own marks an import that names this project, so failing to resolve it
	// hides it from the architecture check.
	own bool
	// lastIsFile tells the unresolved fallback that the last segment is a
	// type or module file rather than a folder.
	lastIsFile bool
	// testable is a Swift @testable import, which reaches internals.
	testable bool
}

type importTarget struct {
	path string
	dir  bool
}

type importReader func(c *importContext, rel string, src scannedSource, content string) []importRef

// importIndex looks project files up by path, by path without extension and
// by folder, each also by its trailing segments.
type importIndex struct {
	projectIndex
	stems      map[string]string
	stemSuffix map[string]string
	fileSuffix map[string]string
	dirFirst   map[string]string
	dirDirect  map[string]string
	dirSuffix  map[string]string
}

func newImportIndex(sorted []string) *importIndex {
	x := &importIndex{
		projectIndex: newProjectIndex(sorted),
		stems:        map[string]string{},
		stemSuffix:   map[string]string{},
		fileSuffix:   map[string]string{},
		dirFirst:     map[string]string{},
		dirDirect:    map[string]string{},
		dirSuffix:    map[string]string{},
	}
	addSuffixes := func(m map[string]string, p, value string) {
		segments := strings.Split(p, "/")
		for i := range segments {
			key := strings.Join(segments[i:], "/")
			if _, ok := m[key]; !ok {
				m[key] = value
			}
		}
	}
	for _, f := range sorted {
		addSuffixes(x.fileSuffix, f, f)
		if base := path.Base(f); path.Ext(base) != "" && path.Ext(base) != base {
			stem := strings.TrimSuffix(f, path.Ext(base))
			if _, ok := x.stems[stem]; !ok {
				x.stems[stem] = f
			}
			addSuffixes(x.stemSuffix, stem, f)
		}
		dir := path.Dir(f)
		if _, ok := x.dirDirect[dir]; !ok {
			x.dirDirect[dir] = f
		}
		for ; dir != "." && dir != "/"; dir = path.Dir(dir) {
			if _, seen := x.dirFirst[dir]; seen {
				break
			}
			x.dirFirst[dir] = f
			addSuffixes(x.dirSuffix, dir, dir)
		}
	}
	return x
}

func (x *importIndex) resolve(ref importRef) (importTarget, bool) {
	for _, c := range ref.cands {
		switch ref.kind {
		case refExact:
			for _, ext := range append([]string{""}, ref.exts...) {
				p := path.Clean(c.path + ext)
				if c.suffix {
					if f, ok := x.fileSuffix[p]; ok {
						return importTarget{path: f}, true
					}
				} else if x.set[p] {
					return importTarget{path: p}, true
				}
			}
		case refFolder:
			if f, ok := x.dirDirect[path.Clean(c.path)]; ok {
				return importTarget{path: f}, true
			}
		case refModule:
			if c.suffix {
				if d, ok := x.dirSuffix[c.path]; ok {
					return importTarget{path: d, dir: true}, true
				}
			} else if _, ok := x.dirFirst[c.path]; ok {
				return importTarget{path: c.path, dir: true}, true
			}
		case refSymbol:
			parts := strings.Split(c.path, "/")
			for i := len(parts); i >= c.min && i >= 1; i-- {
				if t, ok := x.symbolAt(strings.Join(parts[:i], "/"), c.suffix, ref.modStem); ok {
					return t, true
				}
			}
		}
	}
	return importTarget{}, false
}

func (x *importIndex) symbolAt(p string, suffix bool, modStem string) (importTarget, bool) {
	stems, dirs := x.stems, x.dirFirst
	if suffix {
		stems = x.stemSuffix
	}
	if f, ok := stems[p]; ok {
		return importTarget{path: f}, true
	}
	if modStem != "" {
		if f, ok := stems[p+"/"+modStem]; ok {
			return importTarget{path: f}, true
		}
	}
	if suffix {
		if d, ok := x.dirSuffix[p]; ok {
			return importTarget{path: d, dir: true}, true
		}
		return importTarget{}, false
	}
	if _, ok := dirs[p]; ok {
		return importTarget{path: p, dir: true}, true
	}
	return importTarget{}, false
}

// targetFile is a project file of the target: the file itself or the first
// file under the folder.
func (x *importIndex) targetFile(t importTarget) string {
	if t.dir {
		return x.dirFirst[t.path]
	}
	return t.path
}

// importContext is what the readers need to tell project imports apart and
// resolve them: the file index and the build files that map names to
// folders.
type importContext struct {
	root     string
	index    *importIndex
	project  projectImports
	declared map[string]ImportSyntax
	// declaredComments are the declared comment syntaxes, to read a file
	// of a declared language.
	declaredComments map[string]CommentSyntax
	psr4             []psr4Entry
	crates           map[string]string
	dotnet           []dotnetProject
}

type psr4Entry struct {
	prefix string
	dirs   []string
}

type dotnetProject struct {
	namespace string
	dir       string
}

var (
	cargoPackageName = regexp.MustCompile(`(?m)^\s*name\s*=\s*"([^"]+)"`)
	rootNamespace    = regexp.MustCompile(`<RootNamespace>\s*([^<\s]+)\s*</RootNamespace>`)
)

func newImportContext(root string, files []string, g Guardrails, aliases map[string]string) *importContext {
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	c := &importContext{
		root:             root,
		index:            newImportIndex(sorted),
		project:          readProjectImports(root, Architecture{Aliases: aliases}),
		declared:         g.ImportSyntax,
		declaredComments: g.CommentSyntax,
		crates:           map[string]string{},
	}
	read := func(rel string) string {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || len(content) > maxCheckedFileBytes {
			return ""
		}
		return string(content)
	}
	c.psr4 = readPSR4(read("composer.json"))
	for _, f := range sorted {
		base := path.Base(f)
		switch {
		case base == "Cargo.toml":
			if m := cargoPackageName.FindStringSubmatch(read(f)); m != nil {
				c.crates[strings.ReplaceAll(m[1], "-", "_")] = path.Join(path.Dir(f), "src")
			}
		case strings.HasSuffix(base, ".csproj") || strings.HasSuffix(base, ".vbproj") || strings.HasSuffix(base, ".fsproj"):
			namespace := strings.TrimSuffix(base, path.Ext(base))
			if m := rootNamespace.FindStringSubmatch(read(f)); m != nil {
				namespace = m[1]
			}
			c.dotnet = append(c.dotnet, dotnetProject{namespace: namespace, dir: path.Dir(f)})
		}
	}
	return c
}

func readPSR4(content string) []psr4Entry {
	if content == "" {
		return nil
	}
	var composer struct {
		Autoload struct {
			PSR4 map[string]any `json:"psr-4"`
		} `json:"autoload"`
		AutoloadDev struct {
			PSR4 map[string]any `json:"psr-4"`
		} `json:"autoload-dev"`
	}
	if json.Unmarshal([]byte(content), &composer) != nil {
		return nil
	}
	var entries []psr4Entry
	for _, m := range []map[string]any{composer.Autoload.PSR4, composer.AutoloadDev.PSR4} {
		for prefix, value := range m {
			entry := psr4Entry{prefix: prefix}
			switch v := value.(type) {
			case string:
				entry.dirs = []string{v}
			case []any:
				for _, d := range v {
					if s, ok := d.(string); ok {
						entry.dirs = append(entry.dirs, s)
					}
				}
			}
			entries = append(entries, entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if len(entries[i].prefix) != len(entries[j].prefix) {
			return len(entries[i].prefix) > len(entries[j].prefix)
		}
		return entries[i].prefix < entries[j].prefix
	})
	return entries
}

func (c *importContext) reader(rel string) (importReader, importStatus) {
	return importReaderFor(rel, c.declared)
}

// crossFeature reports the other feature an import reaches from feature
// under root and whether it reaches past that feature's top level.
func (c *importContext) crossFeature(ref importRef, root, feature string) (string, bool) {
	folder, ok := c.importedFolder(ref, root)
	if !ok || !strings.HasPrefix(folder, root+"/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(folder, root+"/"), "/")
	other := parts[0]
	if other == feature {
		return other, false
	}
	if ref.kind == refModule {
		return other, ref.testable
	}
	if len(parts) == 1 && c.rustPrivateSibling(ref, root+"/"+other) {
		return other, true
	}
	return other, len(parts) >= 2
}

// rustPrivateSibling reports whether a Rust import reaches a sibling-file
// module of a feature (<feature>/<sub>.rs) that the feature's module file
// declares with a private mod <sub>; rather than re-exporting it with pub
// mod. Like a nested folder module, it is the feature's internals.
func (c *importContext) rustPrivateSibling(ref importRef, folder string) bool {
	if ref.modStem != "mod" {
		return false
	}
	target, ok := c.index.resolve(ref)
	if !ok || target.dir || path.Dir(target.path) != folder || path.Ext(target.path) != ".rs" {
		return false
	}
	sub := strings.TrimSuffix(path.Base(target.path), ".rs")
	if sub == "mod" || sub == "lib" || sub == "main" {
		return false
	}
	for _, parent := range []string{folder + "/mod.rs", folder + "/lib.rs", folder + ".rs"} {
		if !c.index.set[parent] {
			continue
		}
		content, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(parent)))
		if err != nil {
			return false
		}
		for _, line := range strings.Split(string(content), "\n") {
			if m := rustModDeclaration.FindStringSubmatch(line); m != nil && m[2] == sub {
				return m[1] == ""
			}
		}
		return false
	}
	return false
}

// rustModDeclaration is a mod declaration with its visibility (empty for a
// private module) and name.
var rustModDeclaration = regexp.MustCompile(`^\s*(pub(?:\([^)]*\))?\s+)?mod\s+(\w+)\s*;`)

// importedFolder is the folder holding what ref imports. An import that
// resolves to no project file falls back to the folder its path names.
func (c *importContext) importedFolder(ref importRef, root string) (string, bool) {
	if t, ok := c.index.resolve(ref); ok {
		if t.dir {
			return t.path, true
		}
		return path.Dir(t.path), true
	}
	for _, cand := range ref.cands {
		full := cand.path
		if cand.suffix {
			if ref.kind != refSymbol {
				continue
			}
			var ok bool
			if full, ok = underRootTail(cand.path, root); !ok {
				continue
			}
		}
		switch ref.kind {
		case refExact:
			return path.Dir(path.Clean(full)), true
		case refFolder:
			return path.Clean(full), true
		case refSymbol:
			if ref.lastIsFile {
				return path.Dir(full), true
			}
			return full, true
		}
	}
	return "", false
}

// underRootTail places a package path under root when the path starts with
// the trailing segments of root, the way a package names its source folder.
func underRootTail(p, root string) (string, bool) {
	segments := strings.Split(root, "/")
	for k := len(segments); k >= 1; k-- {
		tail := strings.Join(segments[len(segments)-k:], "/")
		if strings.HasPrefix(p, tail+"/") {
			return root + "/" + strings.TrimPrefix(p, tail+"/"), true
		}
	}
	return "", false
}

func isolationMessage(feature, other string) string {
	return fmt.Sprintf("feature %q imports private internals of feature %q; import only its public top level", feature, other)
}

// checkIsolation reports rel's imports of another feature's internals. It
// returns false when rel's language has no import reader.
func (c *importContext) checkIsolation(rel, root, feature string, src scannedSource, content string, add func(int, string, string)) bool {
	reader, status := c.reader(rel)
	switch status {
	case importUnknown:
		return false
	case importRead:
	default:
		return true
	}
	seen := map[string]bool{}
	for _, ref := range reader(c, rel, src, content) {
		other, private := c.crossFeature(ref, root, feature)
		key := fmt.Sprintf("%d\x00%s", ref.line, other)
		if private && !seen[key] {
			seen[key] = true
			add(ref.line, RuleFeatureIsolation, isolationMessage(feature, other))
		}
	}
	return true
}

// codeMatches returns the matches of re in line i whose first non-blank
// byte is code, so imports written in comments or strings are skipped while
// the quoted path itself is read from the original line.
func codeMatches(src scannedSource, i int, re *regexp.Regexp) [][]int {
	line := src.lines[i]
	code := ""
	if i < len(src.code) {
		code = src.code[i]
	}
	var out [][]int
	for _, m := range re.FindAllStringSubmatchIndex(line, -1) {
		k := m[0]
		for k < m[1] && (line[k] == ' ' || line[k] == '\t') {
			k++
		}
		if k < m[1] && k < len(code) && code[k] == line[k] {
			out = append(out, m)
		}
	}
	return out
}

func group(line string, m []int, n int) string {
	if 2*n+1 >= len(m) || m[2*n] < 0 {
		return ""
	}
	return line[m[2*n]:m[2*n+1]]
}

func firstGroup(line string, m []int) string {
	for n := 1; 2*n+1 < len(m); n++ {
		if g := group(line, m, n); g != "" {
			return g
		}
	}
	return ""
}

func segmentCount(p string) int {
	if p == "" || p == "." {
		return 0
	}
	return strings.Count(p, "/") + 1
}

func rooted(root, p string) importCandidate {
	root = path.Clean(root)
	if root == "." || root == "" {
		return importCandidate{path: p, min: 1}
	}
	return importCandidate{path: root + "/" + p, min: segmentCount(root) + 1}
}

func relativeTo(rel, spec string) string {
	return path.Join(path.Dir(rel), spec)
}

func isRelative(spec string) bool {
	return strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")
}

func exactRef(line int, spec string, own bool, exts []string, paths ...string) importRef {
	ref := importRef{line: line, spec: spec, kind: refExact, own: own, exts: exts}
	for _, p := range paths {
		ref.cands = append(ref.cands, importCandidate{path: p})
	}
	return ref
}

// lineRefs applies re to every line through codeMatches and turns the
// first non-empty group into refs.
func lineRefs(src scannedSource, re *regexp.Regexp, build func(line int, spec string) []importRef) []importRef {
	var refs []importRef
	for i := range src.lines {
		for _, m := range codeMatches(src, i, re) {
			if spec := firstGroup(src.lines[i], m); spec != "" {
				refs = append(refs, build(i+1, spec)...)
			}
		}
	}
	return refs
}

// codeRefs applies re to the code of every line (comments and string
// contents blanked).
func codeRefs(src scannedSource, re *regexp.Regexp, build func(line int, m []string) []importRef) []importRef {
	var refs []importRef
	for i, code := range src.code {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			refs = append(refs, build(i+1, m)...)
		}
	}
	return refs
}

func declaredImportReader(d ImportSyntax) importReader {
	var patterns []*regexp.Regexp
	for _, p := range d.Patterns {
		patterns = append(patterns, regexp.MustCompile(p))
	}
	return func(c *importContext, rel string, src scannedSource, _ string) []importRef {
		var refs []importRef
		for _, re := range patterns {
			refs = append(refs, lineRefs(src, re, func(line int, spec string) []importRef {
				return []importRef{declaredRef(rel, line, spec, d)}
			})...)
		}
		return refs
	}
}

func declaredRef(rel string, line int, spec string, d ImportSyntax) importRef {
	if isRelative(spec) {
		return exactRef(line, spec, true, []string{strings.ToLower(path.Ext(rel))}, relativeTo(rel, spec))
	}
	p := spec
	if d.Separator != "" {
		p = strings.ReplaceAll(spec, d.Separator, "/")
	}
	p = strings.Trim(p, "/")
	wild := false
	for _, w := range []string{"/*", "/_"} {
		if strings.HasSuffix(p, w) {
			p, wild = strings.TrimSuffix(p, w), true
		}
	}
	ref := importRef{line: line, spec: spec, kind: refSymbol, lastIsFile: !wild}
	for _, root := range d.Roots {
		ref.cands = append(ref.cands, rooted(root, p))
	}
	if len(d.Roots) == 0 {
		ref.cands = append(ref.cands, importCandidate{path: p, suffix: true, min: 1})
	}
	return ref
}

var builtinImportReaders = map[string]importReader{}

func registerImportReader(reader importReader, exts ...string) {
	for _, ext := range exts {
		builtinImportReaders[ext] = reader
	}
}

func init() {
	registerImportReader(readJVMImports, ".java", ".groovy", ".gvy", ".scala", ".sc")
	registerImportReader(readGoImports, ".go")
	registerImportReader(readDotnetImports, ".cs", ".csx", ".vb", ".fs", ".fsi", ".fsx", ".razor", ".cshtml")
	registerImportReader(readRustImports, ".rs")
	registerImportReader(readSwiftImports, ".swift")
	registerImportReader(readDartImports, ".dart")
	registerImportReader(readPHPImports, ".php")
	registerImportReader(readRubyImports, ".rb", ".rake", ".gemspec", ".ru")
	registerImportReader(readElixirImports, ".ex", ".exs")
	registerImportReader(readCImports, ".c", ".h", ".cc", ".cpp", ".cxx", ".c++", ".hh", ".hpp", ".hxx", ".h++", ".ino", ".m", ".mm")
	registerImportReader(readHaskellImports, ".hs")
	registerImportReader(readErlangImports, ".erl", ".hrl")
	registerImportReader(readLuaImports, ".lua")
	registerImportReader(readPerlImports, ".pl", ".pm", ".t")
	registerImportReader(readRImports, ".r")
	registerImportReader(readJuliaImports, ".jl")
	registerImportReader(readClojureImports, ".clj", ".cljs", ".cljc", ".bb")
	registerImportReader(readLispImports, ".lisp", ".lsp", ".cl", ".el", ".scm", ".ss", ".rkt")
	registerImportReader(readZigImports, ".zig")
	registerImportReader(readOCamlImports, ".ml", ".mli")
	registerImportReader(readNimImports, ".nim")
	registerImportReader(readCrystalImports, ".cr")
	registerImportReader(readStarlarkImports, ".bzl", ".star")
	registerImportReader(readSolidityImports, ".sol")
	registerImportReader(readPowerShellImports, ".ps1", ".psm1")
	registerImportReader(readShellImports, ".sh", ".bash", ".zsh", ".ksh", ".fish")
	registerImportReader(readTclImports, ".tcl")
	registerImportReader(readNixImports, ".nix")
	registerImportReader(readBicepImports, ".bicep")
	registerImportReader(readStyleImports, ".css", ".scss", ".sass", ".less", ".styl")
}

var (
	jvmImport      = regexp.MustCompile(`^\s*import\s+(?:static\s+)?([\w.]+?)(?:\.\{([^}]*)\}|\.(\*|_))?\s*(?:;|$|\s)`)
	dotnetImport   = regexp.MustCompile(`^\s*@?(?:global\s+)?(?i:using|imports|open)\s+(?:static\s+|type\s+)?(?:\w+\s*=\s*)?([A-Za-z_][\w.]*)\s*;?\s*$`)
	fsharpLoad     = regexp.MustCompile(`^\s*#load\s+"([^"]+)"`)
	rustUse        = regexp.MustCompile(`\buse\s+((?:::)?\w+(?:::\w+)*)(::\{|::\*)?`)
	rustMod        = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?mod\s+(\w+)\s*;`)
	swiftImport    = regexp.MustCompile(`^\s*(@testable\s+)?import\s+(?:(?:typealias|struct|class|enum|protocol|let|var|func)\s+)?(\w+)`)
	phpUse         = regexp.MustCompile(`^\s*use\s+(?:function\s+|const\s+)?([^;(]+);`)
	phpRequire     = regexp.MustCompile(`\b(?:require|include)(?:_once)?\b\s*\(?\s*(__DIR__\s*\.\s*|dirname\(__FILE__\)\s*\.\s*)?['"]([^'"]+)['"]`)
	rubyRelative   = regexp.MustCompile(`\brequire_relative\s*\(?\s*['"]([^'"]+)['"]`)
	rubyRequire    = regexp.MustCompile(`\b(?:require|load)\s*\(?\s*['"]([^'"]+)['"]`)
	elixirDirect   = regexp.MustCompile(`^\s*(?:alias|import|use|require)\s+([A-Z]\w*(?:\.[A-Z]\w*)*)\.\{([^}]*)\}`)
	elixirModule   = regexp.MustCompile(`\b[A-Z]\w*(?:\.[A-Z]\w*)+`)
	cInclude       = regexp.MustCompile(`^\s*#\s*(?:include|import)\s*"([^"]+)"`)
	haskellImport  = regexp.MustCompile(`^\s*import\s+(?:safe\s+)?(?:qualified\s+)?(?:"[^"]*"\s+)?([A-Z][\w']*(?:\.[A-Z][\w']*)*)`)
	erlangInclude  = regexp.MustCompile(`^\s*-include(?:_lib)?\s*\(\s*"([^"]+)"`)
	erlangModule   = regexp.MustCompile(`(?:^\s*-import\s*\(\s*([a-z]\w*)|\b([a-z]\w*):[a-z]\w*\s*\()`)
	luaRequire     = regexp.MustCompile(`\brequire\s*\(?\s*['"]([^'"]+)['"]`)
	perlUse        = regexp.MustCompile(`^\s*(?:use|require)\s+([A-Z]\w*(?:::\w+)*)`)
	perlRequire    = regexp.MustCompile(`^\s*(?:require|do)\s+['"]([^'"]+)['"]`)
	rSource        = regexp.MustCompile(`\bsource\s*\(\s*(?:file\s*=\s*)?['"]([^'"]+)['"]`)
	juliaInclude   = regexp.MustCompile(`\binclude\s*\(\s*"([^"]+)"`)
	clojureNS      = regexp.MustCompile(`(?:^|[\s\[('])([a-z][\w\-?!]*(?:\.[\w\-?!]+)+)`)
	lispLoad       = regexp.MustCompile(`\((?:require|load|include)\s+"([^"]+)"`)
	lispFeature    = regexp.MustCompile(`\(require\s+'([\w\-/.]+)`)
	zigImport      = regexp.MustCompile(`@import\s*\(\s*"([^"]+\.zig)"\s*\)`)
	ocamlOpen      = regexp.MustCompile(`(?:^\s*(?:open!?|include)\s+|\bmodule\s+[A-Z][\w']*\s*=\s*)([A-Z][\w']*(?:\.[A-Z][\w']*)*)|\b([A-Z][\w']*(?:\.[A-Z][\w']*)*)\.[a-z_(]`)
	nimImport      = regexp.MustCompile(`^\s*(?:import|include)\s+(.+)$`)
	nimFrom        = regexp.MustCompile(`^\s*from\s+(\S+)\s+import\b`)
	crystalRequire = regexp.MustCompile(`\brequire\s+"([^"]+)"`)
	starlarkLoad   = regexp.MustCompile(`\bload\s*\(\s*"([^"]+)"`)
	solidityImport = regexp.MustCompile(`\bimport\s+(?:[^"';]*?\bfrom\s+)?["']([^"']+)["']`)
	psImport       = regexp.MustCompile(`(?i)(?:^|[\s;])(?:\.|Import-Module|using\s+module)\s+['"]?((?:\$PSScriptRoot|\.{1,2})[\\/][^'"\s]+)`)
	shellSource    = regexp.MustCompile(`(?:^|[;&|]\s*)\s*(?:source|\.)\s+['"]?([\w./\-]+\.(?:sh|bash|zsh|ksh|fish))`)
	tclSource      = regexp.MustCompile(`\bsource\s+["{]?([\w./\-]+\.tcl)`)
	nixImport      = regexp.MustCompile(`\b(?:import|callPackage)\s+(\.{1,2}/[\w./\-]+)`)
	bicepModule    = regexp.MustCompile(`\bmodule\s+\w+\s+'([^']+)'`)
	styleImport    = regexp.MustCompile(`@(?:import|use|forward|require)\s+(?:url\(\s*)?['"]([^'"]+)['"]`)
)

func symbolRef(line int, spec string, lastIsFile bool, cands ...importCandidate) importRef {
	return importRef{line: line, spec: spec, kind: refSymbol, cands: cands, lastIsFile: lastIsFile}
}

// readJVMImports reads Java, Groovy and Scala imports; a package maps to a
// folder under any source root (src/main/java, the module root, ...).
func readJVMImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return codeRefs(src, jvmImport, func(line int, m []string) []importRef {
		name := m[1]
		var names []string
		if m[2] != "" {
			for _, item := range strings.Split(m[2], ",") {
				item = strings.TrimSpace(strings.SplitN(strings.SplitN(item, "=>", 2)[0], " as ", 2)[0])
				if item == "" || item == "_" || item == "*" || item == "given" {
					names = append(names, name+"._")
					continue
				}
				names = append(names, name+"."+item)
			}
		} else {
			names = []string{name}
		}
		var refs []importRef
		for _, n := range names {
			wild := strings.HasSuffix(n, "._") || m[3] != ""
			n = strings.TrimSuffix(n, "._")
			p := strings.ReplaceAll(n, ".", "/")
			refs = append(refs, symbolRef(line, n, !wild, importCandidate{path: p, suffix: true, min: 2}))
		}
		return refs
	})
}

// readGoImports resolves imports through the module path in go.mod; a
// package is its folder.
func readGoImports(c *importContext, _ string, _ scannedSource, content string) []importRef {
	var refs []importRef
	module := c.project.goModule
	for _, imp := range goImports(content) {
		if module == "" || (imp.spec != module && !strings.HasPrefix(imp.spec, module+"/")) {
			continue
		}
		dir := strings.TrimPrefix(strings.TrimPrefix(imp.spec, module), "/")
		if dir == "" {
			dir = "."
		}
		refs = append(refs, importRef{line: imp.line, spec: imp.spec, kind: refFolder, cands: []importCandidate{{path: dir}}, own: true})
	}
	return refs
}

// readDotnetImports reads C#, VB and F# using/Imports/open: a namespace maps
// to a folder under the project folder whose .csproj (.vbproj, .fsproj)
// names its root namespace.
func readDotnetImports(c *importContext, rel string, src scannedSource, _ string) []importRef {
	refs := codeRefs(src, dotnetImport, func(line int, m []string) []importRef {
		name := m[1]
		ref := importRef{line: line, spec: name, kind: refSymbol}
		for _, project := range c.dotnet {
			rest, ok := strings.CutPrefix(name, project.namespace)
			if !ok || (rest != "" && !strings.HasPrefix(rest, ".")) {
				continue
			}
			p := strings.ReplaceAll(strings.TrimPrefix(rest, "."), ".", "/")
			cand := importCandidate{path: path.Join(project.dir, p), min: segmentCount(project.dir)}
			if cand.min == 0 {
				cand.min = 1
			}
			ref.cands = append(ref.cands, cand)
			ref.own = true
		}
		ref.cands = append(ref.cands, importCandidate{path: strings.ReplaceAll(name, ".", "/"), suffix: true, min: 2})
		return []importRef{ref}
	})
	return append(refs, lineRefs(src, fsharpLoad, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, spec))}
	})...)
}

// readRustImports reads use paths from crate, self, super or a crate of
// this project (Cargo.toml), and mod declarations.
func readRustImports(c *importContext, rel string, src scannedSource, _ string) []importRef {
	text := strings.Join(src.code, "\n")
	var refs []importRef
	for _, m := range rustUse.FindAllStringSubmatchIndex(text, -1) {
		line := strings.Count(text[:m[0]], "\n") + 1
		prefix := text[m[2]:m[3]]
		paths := []string{prefix}
		if m[4] >= 0 && text[m[4]:m[5]] == "::{" {
			if end := matchingBrace(text, m[5]-1); end > 0 {
				paths = expandRustGroup(prefix, text[m[5]:end])
			}
		}
		for _, p := range paths {
			if ref, ok := c.rustRef(rel, line, p); ok {
				refs = append(refs, ref)
			}
		}
	}
	dir := rustModuleDir(rel)
	for i, code := range src.code {
		if m := rustMod.FindStringSubmatch(code); m != nil {
			refs = append(refs, exactRef(i+1, m[1], true, nil, path.Join(dir, m[1]+".rs"), path.Join(dir, m[1], "mod.rs")))
		}
	}
	return refs
}

func matchingBrace(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func expandRustGroup(prefix, body string) []string {
	var paths []string
	depth, start := 0, 0
	items := []string{}
	for i := 0; i <= len(body); i++ {
		if i == len(body) || (body[i] == ',' && depth == 0) {
			items = append(items, strings.TrimSpace(body[start:i]))
			start = i + 1
			continue
		}
		switch body[i] {
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	for _, item := range items {
		item = strings.TrimSpace(strings.SplitN(item, " as ", 2)[0])
		switch {
		case item == "":
		case strings.Contains(item, "{"):
			open := strings.Index(item, "{")
			inner := strings.TrimSuffix(strings.TrimSpace(item[open+1:]), "}")
			paths = append(paths, expandRustGroup(prefix+"::"+strings.TrimSuffix(item[:open], "::"), inner)...)
		case item == "self" || item == "*":
			paths = append(paths, prefix)
		default:
			paths = append(paths, prefix+"::"+item)
		}
	}
	return paths
}

func rustModuleDir(rel string) string {
	switch path.Base(rel) {
	case "mod.rs", "lib.rs", "main.rs":
		return path.Dir(rel)
	}
	return strings.TrimSuffix(rel, ".rs")
}

func (c *importContext) rustCrateSrc(rel string) string {
	for dir := path.Dir(rel); ; dir = path.Dir(dir) {
		if c.index.set[path.Join(dir, "Cargo.toml")] {
			return path.Join(dir, "src")
		}
		if dir == "." || dir == "/" {
			return "src"
		}
	}
}

func (c *importContext) rustRef(rel string, line int, use string) (importRef, bool) {
	segments := strings.Split(strings.TrimPrefix(use, "::"), "::")
	var base string
	switch first := segments[0]; first {
	case "crate":
		base = c.rustCrateSrc(rel)
	case "self", "super":
		base = rustModuleDir(rel)
		for len(segments) > 0 && segments[0] == "super" {
			base = path.Dir(base)
			segments = segments[1:]
		}
		if len(segments) > 0 && segments[0] == "self" {
			segments = segments[1:]
		}
		segments = append([]string{""}, segments...)
	default:
		src, ok := c.crates[first]
		if !ok || strings.HasPrefix(use, "::") {
			return importRef{}, false
		}
		base = src
	}
	rest := segments[1:]
	if len(rest) == 0 {
		return importRef{}, false
	}
	p := path.Join(append([]string{base}, rest...)...)
	return importRef{line: line, spec: use, kind: refSymbol, modStem: "mod", own: true, lastIsFile: true,
		cands: []importCandidate{{path: p, min: segmentCount(base) + 1}}}, true
}

// readSwiftImports reads module imports: a module is a target folder
// (Sources/<Module>). Only @testable reaches a module's internals.
func readSwiftImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return codeRefs(src, swiftImport, func(line int, m []string) []importRef {
		return []importRef{{line: line, spec: m[2], kind: refModule, testable: m[1] != "",
			cands: []importCandidate{{path: "Sources/" + m[2]}, {path: "Tests/" + m[2]}, {path: m[2], suffix: true}}}}
	})
}

// readDartImports resolves package:<self>/ (pubspec.yaml) to lib/ and
// relative URIs to the importing folder.
func readDartImports(c *importContext, rel string, _ scannedSource, content string) []importRef {
	var refs []importRef
	for _, imp := range dartImports(content) {
		var target string
		switch {
		case strings.HasPrefix(imp.spec, "package:"):
			name, rest, _ := strings.Cut(strings.TrimPrefix(imp.spec, "package:"), "/")
			if c.project.dartPackage == "" || name != c.project.dartPackage {
				continue
			}
			target = path.Join("lib", rest)
		case strings.Contains(imp.spec, ":"):
			continue
		default:
			target = relativeTo(rel, imp.spec)
		}
		refs = append(refs, exactRef(imp.line, imp.spec, true, nil, target))
	}
	return refs
}

// readPHPImports reads use statements through the PSR-4 map of
// composer.json and require/include of relative paths.
func readPHPImports(c *importContext, rel string, src scannedSource, _ string) []importRef {
	refs := codeRefs(src, phpUse, func(line int, m []string) []importRef {
		body := strings.TrimSpace(m[1])
		var names []string
		if open := strings.Index(body, "{"); open >= 0 {
			prefix := strings.TrimSuffix(strings.TrimSpace(body[:open]), `\`)
			for _, item := range strings.Split(strings.TrimSuffix(body[open+1:], "}"), ",") {
				if item = strings.TrimSpace(item); item != "" {
					names = append(names, prefix+`\`+item)
				}
			}
		} else {
			names = strings.Split(body, ",")
		}
		var out []importRef
		for _, name := range names {
			name = strings.TrimPrefix(strings.TrimSpace(strings.SplitN(strings.TrimSpace(name), " as ", 2)[0]), `\`)
			name = strings.TrimPrefix(strings.TrimPrefix(name, "function "), "const ")
			if name == "" {
				continue
			}
			out = append(out, c.phpRef(line, name))
		}
		return out
	})
	for i := range src.lines {
		for _, m := range codeMatches(src, i, phpRequire) {
			anchored, spec := group(src.lines[i], m, 1) != "", group(src.lines[i], m, 2)
			own := anchored || isRelative(spec)
			paths := []string{relativeTo(rel, spec)}
			if !anchored && !isRelative(spec) {
				paths = append(paths, spec)
			}
			refs = append(refs, exactRef(i+1, spec, own, nil, paths...))
		}
	}
	return refs
}

func (c *importContext) phpRef(line int, name string) importRef {
	ref := importRef{line: line, spec: name, kind: refSymbol, lastIsFile: true}
	for _, entry := range c.psr4 {
		rest, ok := strings.CutPrefix(name, entry.prefix)
		if !ok || entry.prefix == "" {
			continue
		}
		for _, dir := range entry.dirs {
			ref.cands = append(ref.cands, rooted(dir, strings.ReplaceAll(rest, `\`, "/")))
			ref.own = true
		}
		break
	}
	ref.cands = append(ref.cands, importCandidate{path: strings.ReplaceAll(name, `\`, "/"), suffix: true, min: 2})
	return ref
}

// readRubyImports reads require_relative (relative to the file) and
// require/load (lib/, the project root or app/).
func readRubyImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	exts := []string{".rb"}
	refs := lineRefs(src, rubyRelative, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, true, exts, relativeTo(rel, spec))}
	})
	return append(refs, lineRefs(src, rubyRequire, func(line int, spec string) []importRef {
		if isRelative(spec) {
			return []importRef{exactRef(line, spec, true, exts, relativeTo(rel, spec))}
		}
		return []importRef{exactRef(line, spec, false, exts, "lib/"+spec, spec, "app/"+spec)}
	})...)
}

// readElixirImports reads alias/import/use/require and every qualified
// module reference; a module maps to its snake_case file under lib/.
func readElixirImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	var refs []importRef
	for i, code := range src.code {
		var names []string
		if m := elixirDirect.FindStringSubmatch(code); m != nil {
			for _, item := range strings.Split(m[2], ",") {
				if item = strings.TrimSpace(item); item != "" {
					names = append(names, m[1]+"."+item)
				}
			}
		}
		names = append(names, elixirModule.FindAllString(code, -1)...)
		for _, name := range names {
			var segments []string
			for _, s := range strings.Split(name, ".") {
				segments = append(segments, snakeCase(s))
			}
			p := strings.Join(segments, "/")
			refs = append(refs, symbolRef(i+1, name, true, rooted("lib", p), importCandidate{path: p, suffix: true, min: 2}))
		}
	}
	return refs
}

func snakeCase(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1]))) {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// readCImports reads #include "..." (and Objective-C #import "..."):
// relative to the file, then the project root, include/ and src/, then any
// project path ending with it. <...> includes are system headers.
func readCImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, cInclude, func(line int, spec string) []importRef {
		ref := exactRef(line, spec, false, nil, relativeTo(rel, spec), spec, "include/"+spec, "src/"+spec)
		ref.cands = append(ref.cands, importCandidate{path: spec, suffix: true})
		return []importRef{ref}
	})
}

func readHaskellImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return codeRefs(src, haskellImport, func(line int, m []string) []importRef {
		p := strings.ReplaceAll(m[1], ".", "/")
		return []importRef{symbolRef(line, m[1], true, rooted("src", p), rooted("app", p), rooted("lib", p), importCandidate{path: p, suffix: true, min: 2})}
	})
}

// readErlangImports reads -include/-include_lib, -import and remote calls
// (module:function()); a module is the file with its name.
func readErlangImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	refs := lineRefs(src, erlangInclude, func(line int, spec string) []importRef {
		ref := exactRef(line, spec, false, nil, relativeTo(rel, spec), "include/"+spec, spec)
		ref.cands = append(ref.cands, importCandidate{path: spec, suffix: true})
		return []importRef{ref}
	})
	return append(refs, codeRefs(src, erlangModule, func(line int, m []string) []importRef {
		module := m[1] + m[2]
		return []importRef{symbolRef(line, module, true, importCandidate{path: module, suffix: true, min: 1})}
	})...)
}

func readLuaImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return lineRefs(src, luaRequire, func(line int, spec string) []importRef {
		p := strings.ReplaceAll(spec, ".", "/")
		ref := exactRef(line, spec, false, []string{".lua", "/init.lua"}, p, "src/"+p, "lua/"+p)
		ref.cands = append(ref.cands, importCandidate{path: p, suffix: true})
		return []importRef{ref}
	})
}

func readPerlImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	refs := codeRefs(src, perlUse, func(line int, m []string) []importRef {
		p := strings.ReplaceAll(m[1], "::", "/")
		return []importRef{symbolRef(line, m[1], true, rooted("lib", p), importCandidate{path: p, suffix: true, min: 1})}
	})
	return append(refs, lineRefs(src, perlRequire, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, false, nil, relativeTo(rel, spec), spec)}
	})...)
}

func readRImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, rSource, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, false, nil, relativeTo(rel, spec), spec)}
	})
}

func readJuliaImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, juliaInclude, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, spec))}
	})
}

// readClojureImports reads namespace symbols (in ns :require, require and
// qualified calls); a namespace maps to its file with - written as _.
func readClojureImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return codeRefs(src, clojureNS, func(line int, m []string) []importRef {
		p := strings.ReplaceAll(strings.ReplaceAll(m[1], ".", "/"), "-", "_")
		return []importRef{symbolRef(line, m[1], true, rooted("src", p), importCandidate{path: p, suffix: true, min: 2})}
	})
}

func readLispImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	exts := []string{".rkt", ".scm", ".ss", ".el", ".lisp", ".lsp", ".cl"}
	refs := lineRefs(src, lispLoad, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, isRelative(spec), exts, relativeTo(rel, spec), spec)}
	})
	return append(refs, codeRefs(src, lispFeature, func(line int, m []string) []importRef {
		return []importRef{symbolRef(line, m[1], true, importCandidate{path: m[1], suffix: true, min: 1})}
	})...)
}

func readZigImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, zigImport, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, spec))}
	})
}

// readOCamlImports reads open/include, module aliases and qualified module
// references; a module is the file with its lower-cased name.
func readOCamlImports(_ *importContext, _ string, src scannedSource, _ string) []importRef {
	return codeRefs(src, ocamlOpen, func(line int, m []string) []importRef {
		chain := m[1] + m[2]
		ref := importRef{line: line, spec: chain, kind: refSymbol, lastIsFile: true}
		for _, module := range strings.Split(chain, ".") {
			name := strings.ToLower(module[:1]) + module[1:]
			ref.cands = append(ref.cands, importCandidate{path: name, suffix: true, min: 1})
		}
		return []importRef{ref}
	})
}

func readNimImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	build := func(line int, list string) []importRef {
		var refs []importRef
		for _, item := range strings.Split(list, ",") {
			item = strings.Trim(strings.TrimSpace(strings.SplitN(strings.TrimSpace(item), " as ", 2)[0]), `"`)
			if item == "" || strings.ContainsAny(item, "[]") || strings.HasPrefix(item, "std/") || strings.HasPrefix(item, "pkg/") {
				continue
			}
			refs = append(refs, exactRef(line, item, isRelative(item), []string{".nim"}, relativeTo(rel, item), item, "src/"+item))
		}
		return refs
	}
	refs := codeRefs(src, nimImport, func(line int, m []string) []importRef { return build(line, m[1]) })
	return append(refs, codeRefs(src, nimFrom, func(line int, m []string) []importRef { return build(line, m[1]) })...)
}

func readCrystalImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, crystalRequire, func(line int, spec string) []importRef {
		wild := strings.HasSuffix(spec, "/*") || strings.HasSuffix(spec, "/**")
		trimmed := strings.TrimSuffix(strings.TrimSuffix(spec, "/**"), "/*")
		paths := []string{relativeTo(rel, trimmed)}
		if !isRelative(spec) {
			paths = []string{"src/" + trimmed, "lib/" + trimmed, trimmed}
		}
		if wild {
			ref := importRef{line: line, spec: spec, kind: refModule, own: isRelative(spec)}
			for _, p := range paths {
				ref.cands = append(ref.cands, importCandidate{path: p})
			}
			return []importRef{ref}
		}
		return []importRef{exactRef(line, spec, isRelative(spec), []string{".cr"}, paths...)}
	})
}

// readStarlarkImports reads load() labels: //pkg:file.bzl from the project
// root and :file.bzl from the file's package.
func readStarlarkImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, starlarkLoad, func(line int, spec string) []importRef {
		switch {
		case strings.HasPrefix(spec, "//"):
			return []importRef{exactRef(line, spec, true, nil, strings.Replace(strings.TrimPrefix(spec, "//"), ":", "/", 1))}
		case strings.HasPrefix(spec, ":"):
			return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, strings.TrimPrefix(spec, ":")))}
		}
		return nil
	})
}

func readSolidityImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, solidityImport, func(line int, spec string) []importRef {
		if isRelative(spec) {
			return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, spec))}
		}
		return []importRef{exactRef(line, spec, false, nil, spec, "contracts/"+spec, "src/"+spec)}
	})
}

func readPowerShellImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, psImport, func(line int, spec string) []importRef {
		p := strings.ReplaceAll(spec, `\`, "/")
		p = strings.Replace(p, "$PSScriptRoot/", "./", 1)
		return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, p))}
	})
}

func readShellImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, shellSource, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, false, nil, relativeTo(rel, spec), spec)}
	})
}

func readTclImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, tclSource, func(line int, spec string) []importRef {
		return []importRef{exactRef(line, spec, false, nil, relativeTo(rel, spec), spec)}
	})
}

func readNixImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return codeRefs(src, nixImport, func(line int, m []string) []importRef {
		return []importRef{exactRef(line, m[1], true, []string{"/default.nix"}, relativeTo(rel, m[1]))}
	})
}

func readBicepImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, bicepModule, func(line int, spec string) []importRef {
		if strings.Contains(spec, ":") {
			return nil
		}
		return []importRef{exactRef(line, spec, true, nil, relativeTo(rel, spec))}
	})
}

// readStyleImports reads @import/@use/@forward of stylesheets relative to
// the file, including Sass partials (_name.scss).
func readStyleImports(_ *importContext, rel string, src scannedSource, _ string) []importRef {
	return lineRefs(src, styleImport, func(line int, spec string) []importRef {
		if strings.Contains(spec, ":") || strings.HasPrefix(spec, "~") || strings.HasPrefix(spec, "/") {
			return nil
		}
		exts := []string{".css", ".scss", ".sass", ".less", ".styl"}
		target := relativeTo(rel, spec)
		partial := path.Join(path.Dir(target), "_"+path.Base(target))
		return []importRef{exactRef(line, spec, isRelative(spec), exts, target, partial)}
	})
}
