package trust

import "strings"

// rubyLiteralEnd returns where the Ruby regex (/a#b/) or percent literal
// (%w[], %i[], %q(), %Q(), %(), %r{}) starting at i ends, so a # inside it
// is not read as a comment. A / or % after a value is division or modulo.
func rubyLiteralEnd(src string, i int) (int, bool) {
	if !rubyLiteralContext(src, i) {
		return 0, false
	}
	j := i + 1
	if src[i] == '/' {
		if j >= len(src) || src[j] == ' ' || src[j] == '\n' {
			return 0, false
		}
		return delimitedEnd(src, j, '/', '/')
	}
	if j < len(src) && strings.IndexByte("wWiIqQrsx", src[j]) >= 0 {
		j++
	}
	if j >= len(src) {
		return 0, false
	}
	open := src[j]
	closeBy := map[byte]byte{'(': ')', '[': ']', '{': '}', '<': '>'}
	closer, paired := closeBy[open]
	if !paired {
		if open == ' ' || open == '\n' || open == '=' || isWordByte(open) {
			return 0, false
		}
		closer = open
	}
	return delimitedEnd(src, j+1, open, closer)
}

// rubyLiteralContext is true where Ruby expects a value: at the start of a
// line, after an operator or opening bracket, or after a word and a space
// when the literal does not start with a space (split /,/).
func rubyLiteralContext(src string, i int) bool {
	k := i - 1
	for k >= 0 && (src[k] == ' ' || src[k] == '\t') {
		k--
	}
	if k < 0 || src[k] == '\n' {
		return true
	}
	if strings.IndexByte("(,=!~|&{[;:<>+-*?", src[k]) >= 0 {
		return true
	}
	return k < i-1 && (isWordByte(src[k]) || src[k] == '?')
}

// delimitedEnd finds the closing delimiter on the same line, honoring
// backslash escapes and nesting of paired delimiters.
func delimitedEnd(src string, j int, open, closer byte) (int, bool) {
	depth := 1
	for ; j < len(src) && src[j] != '\n'; j++ {
		switch {
		case src[j] == '\\':
			j++
		case src[j] == closer:
			depth--
			if depth == 0 {
				return j + 1, true
			}
		case open != closer && src[j] == open:
			depth++
		}
	}
	return 0, false
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
