package trust

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// projectImports holds what tells an import that names this project apart
// from a third-party one: the map's aliases, the Go module path and the Dart
// package name.
type projectImports struct {
	aliases     map[string]string
	goModule    string
	dartPackage string
}

var (
	goModuleLine    = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	dartPackageLine = regexp.MustCompile(`(?m)^name:\s*(\S+)`)
	quotedPath      = regexp.MustCompile(`"([^"]+)"`)
	dartDirective   = regexp.MustCompile(`(?:^|\n)\s*(?:import|export|part)\s+['"]([^'"]+)['"]`)
)

func readProjectImports(root string, arch Architecture) projectImports {
	p := projectImports{aliases: arch.Aliases}
	if content, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil {
		if m := goModuleLine.FindSubmatch(content); m != nil {
			p.goModule = string(m[1])
		}
	}
	if content, err := os.ReadFile(filepath.Join(root, "pubspec.yaml")); err == nil {
		if m := dartPackageLine.FindSubmatch(content); m != nil {
			p.dartPackage = strings.Trim(string(m[1]), `"'`)
		}
	}
	return p
}

type importSpec struct {
	line int
	spec string
}

// codeLines returns each line of a C-style source with // and /* */
// comments removed; import paths never contain comment markers.
func codeLines(src string) []string {
	lines := strings.Split(src, "\n")
	inBlock := false
	for i, line := range lines {
		var out strings.Builder
		for len(line) > 0 {
			if inBlock {
				end := strings.Index(line, "*/")
				if end < 0 {
					line = ""
					break
				}
				line = line[end+2:]
				inBlock = false
				continue
			}
			lineComment := strings.Index(line, "//")
			blockComment := strings.Index(line, "/*")
			if blockComment >= 0 && (lineComment < 0 || blockComment < lineComment) {
				out.WriteString(line[:blockComment])
				line = line[blockComment+2:]
				inBlock = true
				continue
			}
			if lineComment >= 0 {
				out.WriteString(line[:lineComment])
				line = ""
				break
			}
			out.WriteString(line)
			line = ""
		}
		lines[i] = strings.TrimSpace(out.String())
	}
	return lines
}

func goImports(src string) []importSpec {
	var specs []importSpec
	inGroup := false
	for i, line := range codeLines(src) {
		switch {
		case inGroup:
			if strings.HasPrefix(line, ")") {
				inGroup = false
				continue
			}
			if m := quotedPath.FindStringSubmatch(line); m != nil {
				specs = append(specs, importSpec{line: i + 1, spec: m[1]})
			}
		case strings.HasPrefix(line, "import ("), line == "import(":
			inGroup = true
		case strings.HasPrefix(line, "import "):
			if m := quotedPath.FindStringSubmatch(line); m != nil {
				specs = append(specs, importSpec{line: i + 1, spec: m[1]})
			}
		}
	}
	return specs
}

// dartImports lists import, export and part URIs, including a directive
// whose URI is on a later line.
func dartImports(src string) []importSpec {
	text := strings.Join(codeLines(src), "\n")
	var specs []importSpec
	for _, m := range dartDirective.FindAllStringSubmatchIndex(text, -1) {
		specs = append(specs, importSpec{line: strings.Count(text[:m[2]], "\n") + 1, spec: text[m[2]:m[3]]})
	}
	return specs
}

// directlyIn returns the first file directly in the project folder dir.
func (p projectIndex) directlyIn(dir string) (string, bool) {
	for _, f := range p.files {
		if path.Dir(f) == dir {
			return f, true
		}
	}
	return "", false
}
