package rocketwind

import (
	"errors"
	"fmt"
	"strings"
)

var errInvalidExpandedCSS = errors.New("invalid CSS value after expansion")

func (b *buildContext) evaluateNodes(nodes []*Node) []*Node {
	var result []*Node
	for i, n := range nodes {
		value, children := n.Value, n.Nodes
		// No placeholder or function name is shorter than "theme(".
		if result == nil && len(children) == 0 && len(value) < len("theme(") {
			continue
		}
		if strings.Contains(value, "__ROCKETWIND_DEFAULT_") {
			for key, fallback := range defaultValues {
				resolved := b.themeValue(key)
				if strings.HasPrefix(key, "--default-transition-") {
					resolved = b.theme(key)
				}
				if resolved == "" {
					resolved = fallback
				}
				value = strings.ReplaceAll(value, "__ROCKETWIND_DEFAULT_"+strings.ReplaceAll(key[2:], "-", "_")+"__", resolved)
			}
		}
		if strings.IndexByte(value, '(') >= 0 && (strings.Contains(value, "--spacing(") ||
			strings.Contains(value, "--alpha(") || strings.Contains(value, "theme(")) {
			before := b.expansion
			values := parseValue(value)
			if !b.evaluateFunctions(values, n.Kind == "at-rule", 0) {
				return nil
			}
			value = valueCSS(values)
			// Substitution can form a new token, such as url(, across the boundary.
			allowBlocks := n.Kind == "declaration" && strings.HasPrefix(n.Name, "--")
			if b.expansion != before && (n.Kind == "declaration" || n.Kind == "at-rule") && !cssValueFits(value, nil, allowBlocks) {
				b.err = fmt.Errorf("%w for %q", errInvalidExpandedCSS, n.Name)
				return nil
			}
		}
		if n.Nodes != nil {
			children = b.evaluateNodes(n.Nodes)
			if len(children) == 0 && len(n.Nodes) > 0 {
				return nil
			}
		}
		changed := value != n.Value || !sameNodeSlice(children, n.Nodes)
		if changed || result != nil {
			if result == nil {
				result = make([]*Node, i, len(nodes))
				copy(result, nodes[:i])
			}
			if changed {
				r := *n
				r.Value, r.Nodes = value, children
				result = append(result, &r)
			} else {
				result = append(result, n)
			}
		}
	}
	if result == nil {
		return nodes
	}
	return result
}

func valueCSS(nodes []*valueNode) string {
	var out strings.Builder
	writeValue(&out, nodes)
	return out.String()
}

func stripMixComments(args string) string {
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(args, "/*")
		_, after, closed := strings.Cut(rest, "*/")
		if !found || !closed {
			out.WriteString(args)
			return out.String()
		}
		out.WriteString(before)
		out.WriteByte(' ')
		args = after
	}
}

// The value parser groups punctuation with whitespace and leaves CR and FF
// in words. Check the actual bytes before treating a separator as whitespace.
func mixMethod(nodes []*valueNode) int {
	for i, n := range nodes {
		word := strings.TrimLeft(n.value, " \t\n\r\f")
		if word == "" && n.kind != 'f' {
			continue
		}
		if n.kind != 'w' || len(word) < 2 || !strings.EqualFold(word[:2], "in") {
			break
		}
		if len(word) > 2 {
			if cssSpace(word[2]) {
				return i
			}
		} else if i+1 < len(nodes) && nodes[i+1].kind == 's' && cssSpace(nodes[i+1].value[0]) {
			return i
		}
		break
	}
	return -1
}

// Outer mixes can inline theme values containing comments into nested mixes.
func hasMixComment(nodes []*valueNode) bool {
	for _, n := range nodes {
		if n.kind == 'c' || strings.Contains(n.value, "/*") || len(n.nodes) > 0 && hasMixComment(n.nodes) {
			return true
		}
	}
	return false
}

func (b *buildContext) colorFallback(value string) (string, bool) {
	nodes := parseValue(value)
	required := false
	// Reparsing can expose another reference to the same theme variable.
	withinBudget := func(depth int) bool {
		if depth > maxCSSNesting || b.expansion > maxExpansion {
			b.err = errThemeExpansion
		}
		return b.err == nil
	}
	var walk func([]*valueNode, int)
	walk = func(nodes []*valueNode, depth int) {
		if !withinBudget(depth) {
			return
		}
		for _, n := range nodes {
			if b.err != nil {
				return
			}
			if n.kind != 'f' {
				continue
			}
			if n.value != "color-mix" {
				walk(n.nodes, depth+1)
				continue
			}
			if hasMixComment(n.nodes) {
				args := valueCSS(n.nodes)
				b.expansion += len(args) + 256
				if !withinBudget(depth) {
					return
				}
				n.nodes = parseValue(stripMixComments(args))
			}
			method := mixMethod(n.nodes)
			if method < 0 {
				walk(n.nodes, depth+1)
				continue
			}
			unresolved, current := false, false
			var inline func([]*valueNode)
			inline = func(children []*valueNode) {
				for _, child := range children {
					if child.kind == 'w' && strings.EqualFold(child.value, "currentcolor") {
						required, current = true, true
					}
					if child.kind == 'f' && child.value == "var" && len(child.nodes) > 0 && child.nodes[0].kind == 'w' {
						required = true
						v := child
						seen := make(map[string]bool)
						for {
							key := v.nodes[0].value
							if seen[key] {
								unresolved = true
								break
							}
							seen[key] = true
							resolved := b.themeValue(key)
							if resolved == "" {
								unresolved = true
								break
							}
							if strings.EqualFold(resolved, "currentcolor") {
								current = true
								break
							}
							if strings.HasPrefix(resolved, "var(") {
								parsed := parseValue(resolved)
								if len(parsed[0].nodes) == 0 || parsed[0].nodes[0].kind != 'w' {
									break
								}
								v = parsed[0]
								continue
							}
							child.kind, child.value, child.nodes = 'w', resolved, nil
							break
						}
					} else {
						inline(child.nodes)
					}
				}
			}
			inline(n.nodes)
			if unresolved || current {
				for i, child := range n.nodes {
					if child.kind == 's' && strings.Contains(child.value, ",") && i+1 < len(n.nodes) {
						*n = *n.nodes[i+1]
						walk([]*valueNode{n}, depth+1)
						break
					}
				}
			} else if required && method+2 < len(n.nodes) {
				if c := n.nodes[method+2]; c.kind == 'w' && (c.value == "oklab" || c.value == "oklch" || c.value == "lab" || c.value == "lch") {
					c.value = "srgb"
				}
			}
			walk(n.nodes, depth+1)
		}
	}
	walk(nodes, 0)
	if b.err != nil {
		return "", false
	}
	return valueCSS(nodes), required
}

func (b *buildContext) polyfillColors(nodes []*Node, inside bool) []*Node {
	var result []*Node
	for i, n := range nodes {
		if n.Kind == "declaration" && !inside && strings.Contains(n.Value, "color-mix(") {
			fallback, needed := b.colorFallback(n.Value)
			if b.err != nil {
				return nil
			}
			if needed {
				if !cssValueFits(fallback, nil, strings.HasPrefix(n.Name, "--")) {
					b.err = fmt.Errorf("invalid color-mix fallback for %q", n.Name)
					return nil
				}
				if result == nil {
					result = make([]*Node, i, len(nodes)+1)
					copy(result, nodes[:i])
				}
				r := *n
				r.Value = fallback
				result = append(result, &r, withLocation(&Node{Kind: "at-rule", Name: "@supports", Value: "(color: color-mix(in lab, red, red))", Nodes: []*Node{n}}, location(n)))
				continue
			}
		}
		children := n.Nodes
		if len(children) > 0 {
			children = b.polyfillColors(children, inside || n.Name == "@keyframes" || n.Name == "@supports" && strings.Contains(n.Value, "color-mix("))
			if b.err != nil {
				return nil
			}
		}
		changed := !sameNodeSlice(children, n.Nodes)
		if changed || result != nil {
			if result == nil {
				result = make([]*Node, i, len(nodes))
				copy(result, nodes[:i])
			}
			if changed {
				r := *n
				r.Nodes = children
				result = append(result, &r)
			} else {
				result = append(result, n)
			}
		}
	}
	if result == nil {
		return nodes
	}
	return result
}

// Recursive transforms retain the original slice when no node changes.
func sameNodeSlice(a, b []*Node) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}
