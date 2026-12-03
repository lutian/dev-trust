package trust

import (
	"regexp"
	"strings"
)

var razorCodeBlock = regexp.MustCompile(`@(code|functions)?\s*\{`)

// scanRazor reads a Razor page: @* *@ and <!-- --> comments in the markup,
// and C# comments inside its @{ }, @code { } and @functions { } blocks.
func scanRazor(s syntax, src string) ([]byte, []comment) {
	out := []byte(src)
	var comments []comment
	markup := syntax{block: s.block}
	merge := func(from, to int, with syntax) {
		part, found := scanRegion(with, src[from:to], 1+strings.Count(src[:from], "\n"))
		copy(out[from:to], part)
		comments = append(comments, found...)
	}
	for start := 0; start < len(src); {
		loc := razorCodeBlock.FindStringIndex(src[start:])
		if loc == nil {
			merge(start, len(src), markup)
			break
		}
		open := start + loc[1] - 1
		merge(start, open, markup)
		blanked, _ := scanRegion(csSyntax, src[open+1:], 1)
		end := len(src)
		depth := 1
		for k, c := range blanked {
			if c == '{' {
				depth++
			} else if c == '}' {
				depth--
				if depth == 0 {
					end = open + 1 + k
					break
				}
			}
		}
		merge(open+1, end, csSyntax)
		start = end
	}
	return out, comments
}
