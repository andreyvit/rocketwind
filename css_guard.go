package rocketwind

import "strings"

const maxCSSNesting = 256

type insertion struct {
	start, end int
	urlOnly    bool
}

func validCSSValue(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ';', '{', '}', '(', ')', '[', ']', '/', '\\', '"', '\'', '<':
			return cssValueFits(s, nil, false)
		}
	}
	return true
}

// Track which delimiters belong to the surrounding template. Checking only
// the final balance would allow a substitution to close and reopen a string.
func cssValueFits(s string, ranges []insertion, allowBlocks bool) bool {
	var stack [maxCSSNesting]byte
	depth, floor := 0, 0
	var quote byte
	// Browsers compare the decoded identifier before "(" with "url". Track it
	// instead of looking back at raw bytes: \75rl( and 1/url( are URLs, while
	// #url( and a\ url( are not.
	var word [4]byte
	letters, hash := 0, false
	add := func(c byte) {
		if letters < len(word) {
			word[letters] = c
			letters++
		}
	}
	// A comment or escape must not straddle the edge of an inserted value.
	crosses := func(start, end int) bool {
		return len(ranges) > 0 && (start < ranges[0].start && end > ranges[0].start || start >= ranges[0].start && end > ranges[0].end)
	}
	for i := 0; i < len(s); i++ {
		for len(ranges) > 0 && i >= ranges[0].end {
			ranges = ranges[1:]
			floor = 0
		}
		inside := len(ranges) > 0 && i >= ranges[0].start
		if inside && i == ranges[0].start {
			floor = depth
			if ranges[0].urlOnly && (depth == 0 || stack[depth-1] != 'u' && quote == 0) {
				return false
			}
		}
		c := s[i]
		if c == '\\' {
			if i+1 == len(s) {
				return false
			}
			end := cssEscapeEnd(s, i)
			if s[i+1] == '\r' && i+2 < len(s) && s[i+2] == '\n' {
				end++
			}
			if crosses(i, end) {
				return false
			}
			if quote != 0 || depth > 0 && stack[depth-1] == 'u' || s[i+1] == '\n' || s[i+1] == '\r' || s[i+1] == '\f' {
				letters, hash = 0, false
			} else if decoded := Unescape(s[i:end]); len(decoded) == 1 {
				add(decoded[0])
			} else {
				add(0x80)
			}
			i = end - 1
			continue
		}
		if quote != 0 {
			if c == quote {
				if inside && depth == floor {
					return false
				}
				depth--
				quote = 0
			} else if c == '\n' || c == '\r' || c == '\f' {
				return false
			}
			continue
		}
		if depth > 0 && stack[depth-1] == 'u' {
			if c == ')' {
				if depth == floor {
					return false
				}
				depth--
			}
			continue
		}
		// CSS replaces NUL with U+FFFD, which continues an identifier.
		if c == 0 || asciiLetter(c) || digit(c) || c == '-' || c == '_' || c >= 0x80 {
			add(c)
			continue
		}
		isURL := c == '(' && !hash && letters == 3 && strings.EqualFold(string(word[:3]), "url")
		letters, hash = 0, c == '#' || c == '@'
		switch c {
		case '<':
			if strings.HasPrefix(s[i:], "<!--") {
				return false
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 || crosses(i, i+end+4) {
					return false
				}
				i += end + 3
			}
		case ';':
			if depth == 0 {
				return false
			}
		case '(', '[', '{', '"', '\'':
			if depth == maxCSSNesting || c == '{' && depth == 0 && !allowBlocks {
				return false
			}
			close := c + 2
			if c == '(' {
				close = ')'
				if isURL {
					tail := strings.TrimLeft(s[i+1:], " \t\n\r\f")
					if len(tail) > 0 && tail[0] != '"' && tail[0] != '\'' {
						close = 'u'
					}
				}
			} else if c == '"' || c == '\'' {
				quote = c
			}
			stack[depth] = close
			depth++
		case ')', ']', '}':
			if depth <= floor || stack[depth-1] != c {
				return false
			}
			depth--
		}
	}
	return depth == 0
}
