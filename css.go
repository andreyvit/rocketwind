// Parser behavior ported from Tailwind CSS v4.3.5 under the MIT license.
// See testdata/upstream/LICENSE.

package rocketwind

import (
	"fmt"
	"strings"
)

// Node is a CSS rule, at-rule, declaration or preserved license comment.
// Name holds a selector, at-rule name or property; Value holds parameters or a
// declaration/comment value. Source spans use UTF-8 byte offsets.
type Node struct {
	source     *cssSource
	base       string
	variant    bool
	v3Shared   bool
	v3Applied  bool
	context    map[string]any
	Kind       string
	Name       string
	Value      string
	Important  bool
	Nodes      []*Node
	Start, End int
}

// ParseCSS parses Tailwind's CSS input dialect. An optional filename enables
// source locations in diagnostics and nodes.
func ParseCSS(input string, filename string) ([]*Node, error) {
	p := cssParser{input: input, filename: filename}
	if filename != "" {
		p.source = &cssSource{file: filename, code: input}
	}
	return p.parse()
}

type cssParser struct {
	input, filename string
	source          *cssSource
	optimize        bool
}

// SyntaxError identifies an invalid CSS token. File is empty when source
// locations were disabled. Line and Column are one-based UTF-16 positions.
type SyntaxError struct {
	File         string
	Line, Column int
	Message      string
}

// Error implements the error interface. It includes File, one-based Line, and
// UTF-16 Column when File is set; otherwise it returns Message alone.
func (e *SyntaxError) Error() string {
	if e.File == "" {
		return e.Message
	}
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Column, e.Message)
}

func (p *cssParser) fail(at int, message string) error {
	if p.filename == "" {
		return &SyntaxError{Message: message}
	}
	line, col := 1, 1
	for _, r := range p.input[:at] {
		if r == '\n' {
			line++
			col = 1
		} else {
			col++
			if r > 0xffff {
				col++
			}
		}
	}
	return &SyntaxError{File: p.filename, Line: line, Column: col, Message: message}
}

func (p *cssParser) span(n *Node, start, end int) *Node {
	if p.filename != "" {
		n.source = p.source
		n.Start = start
		n.End = end
	}
	return n
}

func (p *cssParser) parse() ([]*Node, error) {
	input := p.input
	ast := make([]*Node, 0)
	var licenses []*Node
	var stack []*Node
	var parent *Node
	var local [256]byte
	buf := local[:0]
	var brackets []byte
	squares := 0
	start := 0
	add := func(n *Node) {
		if parent == nil {
			ast = append(ast, n)
		} else {
			parent.Nodes = append(parent.Nodes, n)
		}
	}
	last := func() byte {
		if len(brackets) > 0 {
			return brackets[len(brackets)-1]
		}
		return 0
	}
	i := 0
	if strings.HasPrefix(input, "\ufeff") {
		i = 3
	}
	for ; i < len(input); i++ {
		c := input[i]
		if c == '\r' && i+1 < len(input) && input[i+1] == '\n' {
			continue
		}
		switch {
		case c == '\\':
			if len(buf) == 0 {
				start = i
			}
			end := min(i+2, len(input))
			if p.optimize {
				end = cssEscapeEnd(input, i)
			}
			buf = append(buf, input[i:end]...)
			i = end - 1
		case c == '/' && i+1 < len(input) && input[i+1] == '*':
			end := strings.Index(input[i+2:], "*/")
			if end < 0 {
				return nil, p.fail(i, "Unterminated comment")
			}
			end += i + 4
			comment := input[i+2 : end-2]
			if strings.HasPrefix(comment, "!") || p.optimize && comment == tailwind3Notice {
				licenses = append(licenses, p.span(&Node{Kind: "comment", Value: comment}, i, end))
			}
			if p.optimize && len(buf) > 0 {
				buf = append(buf, '/', '*', '*', '/')
			}
			i = end - 1
		case c == '\'' || c == '"':
			end, err := p.quoted(i)
			if err != nil {
				return nil, err
			}
			buf = append(buf, input[i:end+1]...)
			i = end
		case (c == ' ' || c == '\n' || c == '\t') && i+1 < len(input) && (input[i+1] == ' ' || input[i+1] == '\n' || input[i+1] == '\t' || input[i+1] == '\r' && i+2 < len(input) && input[i+2] == '\n'):
			continue
		case c == '\n':
			if len(buf) > 0 && buf[len(buf)-1] != ' ' && buf[len(buf)-1] != '\t' && buf[len(buf)-1] != '\n' {
				buf = append(buf, ' ')
			}
		// Ignore CDO and CDC between top-level nodes, before parsing custom properties.
		case c == '<' && len(buf) == 0 && parent == nil && strings.HasPrefix(input[i:], "<!--"):
			i += 3
		case c == '-' && len(buf) == 0 && i+1 < len(input) && input[i+1] == '-':
			if parent == nil && i+2 < len(input) && input[i+2] == '>' {
				i += 2
				continue
			}
			n, end, err := p.custom(i)
			if err != nil {
				return nil, err
			}
			add(n)
			i = end
		case c == ';' && len(buf) > 0 && buf[0] == '@':
			add(p.span(cssRule(strings.TrimSpace(string(buf))), start, i))
			buf = buf[:0]
		case c == ';' && last() != ')':
			if len(buf) == 0 {
				continue
			}
			n := cssDeclaration(string(buf), len(buf))
			if n == nil {
				return nil, p.fail(start, "Invalid declaration: `"+strings.TrimSpace(string(buf))+"`")
			}
			add(p.span(n, start, i))
			buf = buf[:0]
		case c == '{' && last() != ')':
			brackets = append(brackets, '}')
			n := p.span(cssRule(strings.TrimSpace(string(buf))), start, i)
			if parent != nil {
				parent.Nodes = append(parent.Nodes, n)
			}
			stack = append(stack, parent)
			parent = n
			buf = buf[:0]
		case c == '}' && last() != ')':
			if len(brackets) == 0 {
				return nil, p.fail(i, "Missing opening {")
			}
			brackets = brackets[:len(brackets)-1]
			if len(buf) > 0 {
				var n *Node
				if buf[0] == '@' {
					n = cssRule(strings.TrimSpace(string(buf)))
				} else {
					n = cssDeclaration(string(buf), len(buf))
				}
				if n == nil {
					return nil, p.fail(start, "Invalid declaration: `"+strings.TrimSpace(string(buf))+"`")
				}
				add(p.span(n, start, i))
			}
			grand := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if grand == nil {
				ast = append(ast, parent)
			}
			parent = grand
			buf = buf[:0]
		case c == '(':
			brackets = append(brackets, ')')
			buf = append(buf, c)
		case c == ')':
			if last() != ')' {
				return nil, p.fail(i, "Missing opening (")
			}
			brackets = brackets[:len(brackets)-1]
			buf = append(buf, c)
		default:
			if c == '[' {
				squares++
			} else if c == ']' && squares > 0 {
				squares--
			}
			if len(buf) == 0 {
				if c == ' ' || c == '\t' {
					continue
				}
				start = i
			}
			// Copy ordinary identifier runs without repeating delimiter checks.
			end := i + 1
			for end < len(input) && (asciiLetter(input[end]) || digit(input[end]) || input[end] == '-') {
				end++
			}
			buf = append(buf, input[i:end]...)
			i = end - 1
		}
		if len(brackets)+squares > maxCSSNesting {
			return nil, p.fail(i, "CSS nesting exceeds limit")
		}
	}
	if len(buf) > 0 && buf[0] == '@' {
		ast = append(ast, p.span(cssRule(strings.TrimSpace(string(buf))), start, len(input)))
	} else if len(buf) > 0 && len(brackets) == 0 {
		if n := cssDeclaration(string(buf), len(buf)); n != nil {
			add(p.span(n, start, len(input)))
		}
	}
	if len(brackets) > 0 && parent != nil {
		name := parent.Name
		if parent.Kind == "at-rule" {
			name += " " + parent.Value
		}
		return nil, p.fail(parent.Start, "Missing closing } at "+name)
	}
	if len(licenses) > 0 {
		ast = append(licenses, ast...)
	}
	return ast, nil
}

func (p *cssParser) quoted(start int) (int, error) {
	s := p.input
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
			if i+1 < len(s) && s[i] == '\r' && s[i+1] == '\n' {
				i++
			}
		case s[start]:
			return i, nil
		case ';':
			if i+1 < len(s) && (s[i+1] == '\n' || s[i+1] == '\r' && i+2 < len(s) && s[i+2] == '\n') {
				return 0, p.fail(start, "Unterminated string: "+s[start:i+1]+s[start:start+1])
			}
		case '\n', '\r':
			if s[i] == '\n' || i+1 < len(s) && s[i+1] == '\n' {
				return 0, p.fail(start, "Unterminated string: "+s[start:i]+s[start:start+1])
			}
		}
	}
	return start, nil
}

func (p *cssParser) custom(start int) (*Node, int, error) {
	s := p.input
	var local [32]byte
	stack := local[:0]
	end := len(s)
	valueEnd := 0
	next := len(s)
	for i := start + 2; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			j, err := p.quoted(i)
			if err != nil {
				return nil, 0, err
			}
			i = j
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return nil, 0, p.fail(i, "Unterminated comment")
			}
			i += j + 3
			continue
		case c == ';' && len(stack) == 0:
			end = i
			next = i
			goto done
		case c == '}' && len(stack) == 0:
			end = i
			next = i - 1
			goto done
		case c == '(':
			stack = append(stack, ')')
		case c == '[':
			stack = append(stack, ']')
		case c == '{':
			stack = append(stack, '}')
		case c == ')' || c == ']' || c == '}':
			if len(stack) > 0 && stack[len(stack)-1] == c {
				stack = stack[:len(stack)-1]
			}
		}
		if len(stack) > maxCSSNesting {
			return nil, 0, p.fail(i, "CSS nesting exceeds limit")
		}
		if !cssSpace(c) {
			valueEnd = min(i+1, len(s)) - start
		}
	}
done:
	n := cssDeclaration(s[start:end], valueEnd)
	if n == nil {
		return nil, 0, p.fail(start, "Invalid custom property, expected a value")
	}
	if p.optimize && n.Value == "" {
		colon := start + strings.IndexByte(s[start:end], ':')
		if colon+1 < end && cssSpace(s[colon+1]) {
			n.Value = " "
		}
	}
	return p.span(n, start, next), next, nil
}

func cssRule(s string) *Node {
	n := &Node{Kind: "rule", Name: s, Nodes: make([]*Node, 0)}
	if strings.HasPrefix(s, "@") {
		n.Kind = "at-rule"
		for i := 1; i < len(s); i++ {
			if cssSpace(s[i]) || s[i] == '(' {
				n.Name = s[:i]
				n.Value = strings.TrimSpace(s[i:])
				break
			}
		}
	}
	return n
}

func cssDeclaration(s string, valueEnd int) *Node {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return nil
	}
	n := &Node{Kind: "declaration", Name: strings.TrimSpace(s[:i])}
	value := trimCSSValue(s[i+1 : max(i+1, valueEnd)])
	bang := len(value) - len("!important")
	if strings.HasSuffix(value, "!important") && !isEscaped(value, bang) {
		n.Value = trimCSSValue(value[:bang])
		n.Important = true
	} else if valueEnd == len(s) {
		n.Value = value
	} else {
		n.Value = trimCSSValue(s[i+1:])
	}
	return n
}

func trimCSSValue(s string) string {
	for len(s) > 0 && cssSpace(s[0]) {
		s = s[1:]
	}
	trimmed := s
	for len(trimmed) > 0 && cssSpace(trimmed[len(trimmed)-1]) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if len(trimmed) < len(s) && isEscaped(s, len(trimmed)) {
		return s[:len(trimmed)+1]
	}
	return trimmed
}

func isEscaped(s string, i int) bool {
	n := 0
	for i > 0 && s[i-1] == '\\' {
		n++
		i--
	}
	return n%2 == 1
}
