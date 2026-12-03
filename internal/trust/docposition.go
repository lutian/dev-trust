package trust

import (
	"regexp"
	"strings"
)

// outerDocMarkers and innerDocMarkers are the doc comment markers whose
// position no-code-comments checks: an outer doc documents the declaration
// right below it, an inner doc the file it opens.
var (
	outerDocMarkers = []string{"///", "/**"}
	innerDocMarkers = []string{"//!", "/*!"}
)

var (
	containerKeyword = regexp.MustCompile(`(?:^|[^\w.$])(class|struct|enum|interface|trait|impl|protocol|extension|namespace|mod|object|record|union|actor|mixin|module|extern|contract|library)\b|@(code|functions)\s*$`)
	functionKeyword  = regexp.MustCompile(`(?:^|[^\w.$])(fn|func|function|fun|def|init|deinit|get|set|constructor|subscript)\b|=>`)
	literalHeaderEnd = regexp.MustCompile(`(?:[=(\[,:?]|\breturn|\bdefault)$`)
	controlStatement = regexp.MustCompile(`^(if|else|for|foreach|while|do|switch|match|when|return|try|catch|finally|throw|break|continue|yield|await|guard|defer|loop|unsafe\s*\{|echo|print)\b|^[})\]]`)
	declarationLine  = regexp.MustCompile(`^(@|#\[|#!\[|\[)|^[A-Za-z_$~][\w$]*[?!]?(\s|$|[(:,;=<{.\[*&?])`)
	// typeAnnotationDoc is a JSDoc or PHPDoc type annotation, which type
	// checkers read inside bodies too.
	typeAnnotationDoc = regexp.MustCompile(`^/\*\*\s*@(type|var|satisfies|typedef|callback|import|template)\b`)
)

const (
	braceLiteral = iota
	braceContainer
	braceBody
)

// bodyLines reports, for each 1-based line, whether the line starts inside a
// function or statement body, from code whose comments and strings are
// blanked. A brace after a container keyword (class, struct, impl, ...)
// holds declarations; a brace after an expression (=, (, return) is a
// literal that keeps the enclosing context; any other brace is a body.
func bodyLines(code []string) []bool {
	inBody := make([]bool, len(code)+2)
	var stack []int
	bodies := 0
	var header []string
	current := ""
	for i, line := range code {
		inBody[i+1] = bodies > 0
		for j := 0; j < len(line); j++ {
			switch c := line[j]; c {
			case '{':
				kind := braceKind(append(header, current))
				stack = append(stack, kind)
				if kind == braceBody {
					bodies++
				}
				header, current = nil, ""
			case '}':
				if n := len(stack); n > 0 {
					if stack[n-1] == braceBody {
						bodies--
					}
					stack = stack[:n-1]
				}
				header, current = nil, ""
			case ';':
				header, current = nil, ""
			default:
				current += string(c)
			}
		}
		if strings.TrimSpace(current) != "" {
			header = append(header, current)
		}
		current = ""
	}
	return inBody
}

// braceKind classifies a brace by the code that opens it: the last header
// line naming a keyword decides, and in that line the first keyword.
func braceKind(lines []string) int {
	for k := len(lines) - 1; k >= 0; k-- {
		line := lines[k]
		container := containerKeyword.FindStringIndex(line)
		function := functionKeyword.FindStringIndex(line)
		switch {
		case container != nil && (function == nil || container[0] < function[0]):
			return braceContainer
		case function != nil:
			return braceBody
		}
	}
	header := strings.TrimSpace(strings.Join(lines, " "))
	if header == "" || literalHeaderEnd.MatchString(header) {
		return braceLiteral
	}
	return braceBody
}

// misplacedDoc reports whether c uses a doc marker where the language does
// not document anything: inside a function body, after code on its line, or
// not right above a declaration (an inner doc may also open the file).
func misplacedDoc(src scannedSource, inBody []bool, c comment) bool {
	text := c.text
	inner := hasAnyPrefix(text, innerDocMarkers)
	if !inner && !hasAnyPrefix(text, outerDocMarkers) {
		return false
	}
	if typeAnnotationDoc.MatchString(text) {
		return false
	}
	if c.line-1 >= len(src.code) || c.line < len(inBody) && inBody[c.line] {
		return true
	}
	if strings.TrimSpace(src.code[c.line-1]) != "" {
		return true
	}
	if inner && codeBefore(src, c.line) == "" {
		return false
	}
	end := c.endLine
	if end < c.line {
		end = c.line + strings.Count(text, "\n")
	}
	next := nextCodeLine(src, end)
	if next == "" {
		return true
	}
	return controlStatement.MatchString(next) || !declarationLine.MatchString(next)
}

// codeBefore returns the code above line, comments and blank lines aside.
func codeBefore(src scannedSource, line int) string {
	var code strings.Builder
	for l := 1; l < line && l-1 < len(src.code); l++ {
		code.WriteString(strings.TrimSpace(src.code[l-1]))
	}
	return code.String()
}

// nextCodeLine returns the trimmed first line below end that holds code,
// skipping lines that only hold comments; a blank line stops it.
func nextCodeLine(src scannedSource, end int) string {
	for l := end + 1; l-1 < len(src.code) && l-1 < len(src.lines); l++ {
		if strings.TrimSpace(src.lines[l-1]) == "" {
			return ""
		}
		if code := strings.TrimSpace(src.code[l-1]); code != "" {
			return code
		}
	}
	return ""
}
