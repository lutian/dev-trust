package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Legacy architecture rules. A legacy project keeps the architecture it
// already has: the agent extracts it into a map and trust check holds every
// change to it.
const (
	RuleArchitectureMissing   = "architecture-missing"
	RuleArchitectureViolation = "architecture-violation"
)

const architectureFix = "fix it following the trust-architecture skill"

// Architecture is the map of a legacy project's current architecture: the
// top-level folders code may live in, the layers and the import directions
// between them.
type Architecture struct {
	Version  int      `yaml:"version"`
	TopLevel []string `yaml:"top_level"`
	// RootFiles are the source files allowed at the project root.
	RootFiles []string `yaml:"root_files,omitempty"`
	// Aliases map an import prefix to a project folder, such as "@/": src/.
	Aliases map[string]string   `yaml:"aliases,omitempty"`
	Layers  []ArchitectureLayer `yaml:"layers"`
}

// ArchitectureLayer is one layer: the files or folders it owns and the other
// layers its code may import. A file belongs to the first layer that
// matches it.
type ArchitectureLayer struct {
	Name      string   `yaml:"name"`
	Paths     []string `yaml:"paths"`
	MayImport []string `yaml:"may_import,omitempty"`
}

// ParseArchitecture parses and validates architecture map content; rel names
// it in errors.
func ParseArchitecture(content []byte, rel string) (Architecture, error) {
	var a Architecture
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&a); err != nil && !errors.Is(err, io.EOF) {
		return Architecture{}, fmt.Errorf("trust: parse %s: %w; %s", rel, err, architectureFix)
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("trust: %s: %s; %s", rel, fmt.Sprintf(format, args...), architectureFix)
	}
	if a.Version != 1 {
		return Architecture{}, invalid("unsupported version %d (want version: 1)", a.Version)
	}
	seenTop := map[string]bool{}
	for _, folder := range a.TopLevel {
		if validRelGlob(folder) != nil || strings.Contains(path.Clean(folder), "/") {
			return Architecture{}, invalid("top_level entries must be top-level folder names, got %q", folder)
		}
		if seenTop[folder] {
			return Architecture{}, invalid("top_level lists %s twice", folder)
		}
		seenTop[folder] = true
	}
	for _, file := range a.RootFiles {
		if file == "" || strings.Contains(path.Clean(file), "/") || strings.ContainsAny(file, "*?[") {
			return Architecture{}, invalid("root_files entries must be file names at the project root, got %q", file)
		}
	}
	for prefix, folder := range a.Aliases {
		if prefix == "" || validRelGlob(folder) != nil {
			return Architecture{}, invalid("aliases must map an import prefix to a project-relative folder, got %q: %q", prefix, folder)
		}
	}
	if len(a.Layers) == 0 {
		return Architecture{}, invalid("the map needs layers")
	}
	names := map[string]bool{}
	for _, l := range a.Layers {
		if l.Name == "" {
			return Architecture{}, invalid("every layer needs a name")
		}
		if names[l.Name] {
			return Architecture{}, invalid("layer %s is listed twice", l.Name)
		}
		names[l.Name] = true
		if len(l.Paths) == 0 {
			return Architecture{}, invalid("layer %s needs paths", l.Name)
		}
		for _, glob := range l.Paths {
			if err := validRelGlob(glob); err != nil {
				return Architecture{}, invalid("layer %s paths %v", l.Name, err)
			}
		}
	}
	for _, l := range a.Layers {
		for _, other := range l.MayImport {
			if !names[other] {
				return Architecture{}, invalid("layer %s may_import names unknown layer %s", l.Name, other)
			}
		}
	}
	return a, nil
}

// LoadArchitecture reads the configured architecture map. found is false when
// the configuration names no map or the file does not exist.
func LoadArchitecture(root string, cfg Config) (Architecture, bool, error) {
	if cfg.Architecture == "" {
		return Architecture{}, false, nil
	}
	rel := path.Clean(cfg.Architecture)
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return Architecture{}, false, nil
	}
	if err != nil {
		return Architecture{}, false, fmt.Errorf("trust: read %s: %w", rel, err)
	}
	a, err := ParseArchitecture(content, rel)
	return a, err == nil, err
}

// CheckArchitecture holds a legacy project to its architecture map: code in a
// top-level folder the map does not list, code in no layer, and an import
// from one layer into a layer it may not import. Files at the project root
// are allowed. Other modes have no map.
func CheckArchitecture(root string, cfg Config, files []string) ([]Violation, error) {
	if cfg.Mode != ModeLegacy {
		return nil, nil
	}
	arch, found, err := LoadArchitecture(root, cfg)
	if err != nil {
		return nil, err
	}
	if !found {
		at := ConfigRelPath
		if cfg.Architecture != "" {
			at = path.Clean(cfg.Architecture)
		}
		return []Violation{{Path: at, Rule: RuleArchitectureMissing, Message: "this legacy project has no architecture map; extract the project's current architecture into .dev-trust/architecture.yaml following the trust-architecture skill and set architecture: in " + ConfigRelPath}}, nil
	}
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	imports := newImportContext(root, sorted, cfg.Guardrails, arch.Aliases)
	var violations []Violation
	layerImports := func(file string, layer ArchitectureLayer) error {
		found, err := fileImports(root, file, imports)
		if err != nil {
			return err
		}
		for _, imp := range found {
			if imp.unknown {
				violations = append(violations, Violation{Path: file, Rule: RuleImportSyntaxUnknown, Message: importSyntaxUnknownMessage(root, file, "the architecture check")})
				continue
			}
			if imp.unresolved != "" {
				violations = append(violations, Violation{Path: file, Line: imp.line, Rule: RuleArchitectureViolation, Message: fmt.Sprintf("import %q names this project but does not resolve to a project file; fix the import path so the layer check can see it", imp.unresolved)})
				continue
			}
			target, ok := arch.layerOf(imp.target)
			if !ok || target.Name == layer.Name || contains(layer.MayImport, target.Name) {
				continue
			}
			violations = append(violations, Violation{Path: file, Line: imp.line, Rule: RuleArchitectureViolation, Message: fmt.Sprintf("layer %q may not import layer %q (%s); move the code to the right layer or import through an allowed layer", layer.Name, target.Name, imp.target)})
		}
		return nil
	}
	for _, file := range sorted {
		if !IsSourcePath(file) {
			if layer, ok := arch.layerOf(file); ok {
				if err := layerImports(file, layer); err != nil {
					return nil, err
				}
			}
			continue
		}
		top, _, nested := strings.Cut(file, "/")
		if !nested {
			if !contains(arch.RootFiles, file) {
				violations = append(violations, Violation{Path: file, Rule: RuleArchitectureViolation, Message: "source file at the project root is not in root_files of the architecture map; move the code into the layer it belongs to"})
			}
			continue
		}
		if !contains(arch.TopLevel, top) {
			violations = append(violations, Violation{Path: file, Rule: RuleArchitectureViolation, Message: fmt.Sprintf("top-level folder %s is not in the architecture map; move the code into the layer it belongs to", top)})
			continue
		}
		layer, ok := arch.layerOf(file)
		if !ok {
			violations = append(violations, Violation{Path: file, Rule: RuleArchitectureViolation, Message: "this file is in no layer of the architecture map; move the code into the layer it belongs to"})
			continue
		}
		if err := layerImports(file, layer); err != nil {
			return nil, err
		}
	}
	return violations, nil
}

func (a Architecture) layerOf(file string) (ArchitectureLayer, bool) {
	for _, l := range a.Layers {
		if matchesFeaturePath(file, l.Paths) {
			return l, true
		}
	}
	return ArchitectureLayer{}, false
}

// ArchitectureWeakening lists how current loosens base: a layer removed, a
// layer's paths changed, a may_import entry added or a top-level folder added.
func ArchitectureWeakening(base, current Architecture) []string {
	var details []string
	now := map[string]ArchitectureLayer{}
	before := map[string]bool{}
	for _, l := range base.Layers {
		before[l.Name] = true
	}
	for _, l := range current.Layers {
		now[l.Name] = l
		if !before[l.Name] {
			details = append(details, fmt.Sprintf("layer %q added", l.Name))
		}
	}
	for _, old := range base.Layers {
		l, ok := now[old.Name]
		if !ok {
			details = append(details, fmt.Sprintf("layer %q removed", old.Name))
			continue
		}
		if !sameGlobs(old.Paths, l.Paths) {
			details = append(details, fmt.Sprintf("layer %q paths changed", old.Name))
		}
		for _, other := range l.MayImport {
			if !contains(old.MayImport, other) {
				details = append(details, fmt.Sprintf("layer %q may now import %q", old.Name, other))
			}
		}
	}
	var kept []string
	for _, l := range current.Layers {
		if before[l.Name] {
			kept = append(kept, l.Name)
		}
	}
	var original []string
	for _, l := range base.Layers {
		if _, ok := now[l.Name]; ok {
			original = append(original, l.Name)
		}
	}
	if strings.Join(kept, "\x00") != strings.Join(original, "\x00") {
		details = append(details, "layer order changed (the first matching layer owns a file)")
	}
	for _, file := range current.RootFiles {
		if !contains(base.RootFiles, file) {
			details = append(details, fmt.Sprintf("root file %q added", file))
		}
	}
	for prefix := range base.Aliases {
		if _, ok := current.Aliases[prefix]; !ok {
			details = append(details, fmt.Sprintf("alias %q removed (imports through it would leave the layer check)", prefix))
		}
	}
	for prefix, folder := range current.Aliases {
		if was, ok := base.Aliases[prefix]; !ok || path.Clean(was) != path.Clean(folder) {
			details = append(details, fmt.Sprintf("alias %q changed", prefix))
		}
	}
	for _, folder := range current.TopLevel {
		if !contains(base.TopLevel, folder) {
			details = append(details, fmt.Sprintf("top-level folder %q added", folder))
		}
	}
	return details
}

func sameGlobs(a, b []string) bool {
	clean := func(globs []string) []string {
		out := make([]string, len(globs))
		for i, g := range globs {
			out[i] = path.Clean(g)
		}
		sort.Strings(out)
		return out
	}
	x, y := clean(a), clean(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

type resolvedImport struct {
	line       int
	target     string
	unresolved string
	// unknown marks a file whose language has no import reader.
	unknown bool
}

type projectIndex struct {
	files []string
	set   map[string]bool
}

func newProjectIndex(sorted []string) projectIndex {
	set := make(map[string]bool, len(sorted))
	for _, f := range sorted {
		set[f] = true
	}
	return projectIndex{files: sorted, set: set}
}

// withSuffix returns the first file whose path is suffix or ends in /suffix.
func (p projectIndex) withSuffix(suffix string) (string, bool) {
	for _, f := range p.files {
		if f == suffix || strings.HasSuffix(f, "/"+suffix) {
			return f, true
		}
	}
	return "", false
}

// inFolder returns the first file directly in a folder whose path is dir or
// ends in /dir.
func (p projectIndex) inFolder(dir string) (string, bool) {
	for _, f := range p.files {
		parent := path.Dir(f)
		if parent == dir || strings.HasSuffix(parent, "/"+dir) {
			return f, true
		}
	}
	return "", false
}

// fileImports lists the project files a source file imports, using the same
// readers as feature isolation. Imports that resolve to no project file are
// left out unless they name this project. A language with no import reader
// yields one unknown entry.
func fileImports(root, rel string, c *importContext) ([]resolvedImport, error) {
	reader, status := c.reader(rel)
	switch status {
	case importOutOfScope:
		return nil, nil
	case importUnknown:
		return []resolvedImport{{unknown: true}}, nil
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("trust: read %s: %w", rel, err)
	}
	var imports []resolvedImport
	add := func(line int, target string, ok bool) {
		if ok && target != rel {
			imports = append(imports, resolvedImport{line: line, target: target})
		}
	}
	unresolved := func(line int, spec string) {
		imports = append(imports, resolvedImport{line: line, unresolved: spec})
	}
	if status == importRead {
		scanner, known, _ := resolveCommentScanner(rel, string(content), c.declaredComments)
		src := scanSource(langUnknown, string(content))
		if known {
			src = scanner.scan(string(content))
		}
		seen := map[string]bool{}
		for _, ref := range reader(c, rel, src, string(content)) {
			if t, ok := c.index.resolve(ref); ok {
				target := c.index.targetFile(t)
				key := fmt.Sprintf("%d\x00%s", ref.line, target)
				if !seen[key] {
					seen[key] = true
					add(ref.line, target, true)
				}
			} else if ref.own {
				unresolved(ref.line, ref.spec)
			}
		}
		return imports, nil
	}
	lang := legacyImportLanguage(strings.ToLower(path.Ext(rel)))
	index := c.index.projectIndex
	src := scanSource(lang, string(content))
	native := languageForPath(rel) != langUnknown
	if !native {
		if scanner, known, _ := resolveCommentScanner(rel, string(content), c.declaredComments); known {
			src = scanner.scan(string(content))
		}
	}
	for i, code := range src.code {
		line := i + 1
		switch lang {
		case langTypeScript:
			for _, m := range tsImport.FindAllStringSubmatchIndex(src.lines[i], -1) {
				if m[0]+4 > len(code) || strings.TrimSpace(code[m[0]:m[0]+4]) == "" {
					continue
				}
				spec := src.lines[i][m[2]:m[3]]
				target, ok, own := resolveTSImport(rel, spec, index, c.project.aliases)
				if !ok && own && !native {
					target, ok = resolveTSLikeImport(rel, spec, index)
				}
				if own && !ok {
					unresolved(line, spec)
					continue
				}
				add(line, target, ok)
			}
		case langPython:
			for _, module := range pythonModules(rel, code) {
				target, ok := resolvePythonModule(module, index)
				add(line, target, ok)
			}
		case langKotlin:
			if m := ktImport.FindStringSubmatch(code); m != nil {
				target, ok := resolveKotlinImport(m[1], index)
				add(line, target, ok)
			}
		}
	}
	return imports, nil
}

var tsExtensions = []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}

// resolveTSImport resolves a relative or aliased import to a project file.
// own reports that the import names the project, so failing to resolve it
// hides the import from the layer check.
func resolveTSImport(rel, spec string, index projectIndex, aliases map[string]string) (string, bool, bool) {
	var target string
	switch {
	case strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		target = path.Join(path.Dir(rel), spec)
	default:
		prefix := longestAlias(spec, aliases)
		if prefix == "" {
			return "", false, false
		}
		target = path.Join(aliases[prefix], strings.TrimPrefix(spec, prefix))
	}
	candidates := []string{target}
	stem := strings.TrimSuffix(target, path.Ext(target))
	for _, ext := range tsExtensions {
		candidates = append(candidates, target+ext, stem+ext, target+"/index"+ext)
	}
	for _, c := range candidates {
		if index.set[c] {
			return c, true, true
		}
	}
	return "", false, true
}

// tsLikeExtensions are the other files a Vue, Svelte, Astro or
// CoffeeScript import may name without its extension.
var tsLikeExtensions = []string{".vue", ".svelte", ".astro", ".coffee", ".mts", ".cts"}

func resolveTSLikeImport(rel, spec string, index projectIndex) (string, bool) {
	if !isRelative(spec) {
		return "", false
	}
	target := path.Join(path.Dir(rel), spec)
	for _, ext := range tsLikeExtensions {
		for _, c := range []string{target + ext, target + "/index" + ext} {
			if index.set[c] {
				return c, true
			}
		}
	}
	return "", false
}

func longestAlias(spec string, aliases map[string]string) string {
	best := ""
	for prefix := range aliases {
		if strings.HasPrefix(spec, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	return best
}

func resolvePythonModule(module string, index projectIndex) (string, bool) {
	if module == "" {
		return "", false
	}
	p := strings.ReplaceAll(module, ".", "/")
	for _, c := range []string{p + ".py", p + "/__init__.py"} {
		if index.set[c] {
			return c, true
		}
	}
	for _, f := range index.files {
		if path.Dir(f) == p {
			return f, true
		}
	}
	if !strings.Contains(p, "/") {
		return "", false
	}
	for _, c := range []string{p + ".py", p + "/__init__.py"} {
		if f, ok := index.withSuffix(c); ok {
			return f, true
		}
	}
	return index.inFolder(p)
}

func resolveKotlinImport(imported string, index projectIndex) (string, bool) {
	parts := strings.Split(strings.TrimSuffix(imported, ".*"), ".")
	for i := len(parts); i >= 2; i-- {
		p := strings.Join(parts[:i], "/")
		if f, ok := index.withSuffix(p + ".kt"); ok {
			return f, true
		}
		if f, ok := index.inFolder(p); ok {
			return f, true
		}
	}
	return "", false
}
