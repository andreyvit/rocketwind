package rocketwind

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Source identifies files to scan, relative to the stylesheet which declared it.
type Source struct {
	Base, Pattern string
	Negated       bool
}

// Sources returns the compiler's configured explicit [Source] rules, including
// negations. Inline candidates and the automatic [SourceRoot] are excluded.
func (c *Compiler) Sources() []Source { return slices.Clone(c.sources) }

// SourceRoot controls automatic file discovery. Disabled corresponds to
// source(none); otherwise Pattern is relative to Base.
type SourceRoot struct {
	Base, Pattern string
	Disabled      bool
}

// Root returns nil when the stylesheet leaves automatic discovery unspecified.
func (c *Compiler) Root() *SourceRoot {
	if c.root == nil {
		return nil
	}
	root := *c.root
	return &root
}

// Features identifies Tailwind directives used by a compiled stylesheet.
type Features uint32

// Feature flags identify directives and CSS functions present in a stylesheet.
const (
	FeatureApply         Features = 1 << iota // @apply directive.
	FeatureImport                             // @import or @reference directive.
	FeaturePlugin                             // @plugin or @config directive (Tailwind 4 only).
	FeatureThemeFunction                      // theme(), --theme(), --spacing(), or --alpha() function.
	FeatureUtilities                          // @tailwind utilities directive (or any @tailwind layer in [Tailwind3]).
	FeatureVariants                           // @variant directive (not @custom-variant).
	FeatureTheme                              // @theme directive.
)

// Features returns the [Features] bitmask detected in the compiled stylesheet.
func (c *Compiler) Features() Features { return c.features }

func directiveFeatures(nodes []*Node) Features {
	var features Features
	for _, node := range nodes {
		if node.Kind == "at-rule" {
			switch node.Name {
			case "@apply":
				features |= FeatureApply
			case "@variant":
				features |= FeatureVariants
			}
		}
		if node.Kind == "declaration" || node.Name == "@media" || node.Name == "@custom-media" || node.Name == "@container" || node.Name == "@supports" {
			for _, name := range []string{"theme(", "--spacing(", "--alpha("} {
				if strings.Contains(node.Value, name) {
					features |= FeatureThemeFunction
					break
				}
			}
		}
		features |= directiveFeatures(node.Nodes)
	}
	return features
}

func (c *Compiler) setSourceRoot(value, base string) error {
	for part := range classWords(value) {
		if !strings.HasPrefix(part, "source(") {
			continue
		}
		if !strings.HasSuffix(part, ")") {
			return fmt.Errorf("unterminated source(…)")
		}
		path := part[7 : len(part)-1]
		if path == "none" {
			c.root = &SourceRoot{Disabled: true}
			continue
		}
		if len(path) < 2 || path[0] != '"' && path[0] != '\'' || path[len(path)-1] != path[0] {
			return fmt.Errorf("`source(…)` paths must be quoted.")
		}
		c.root = &SourceRoot{Base: base, Pattern: path[1 : len(path)-1]}
	}
	return nil
}

func forwardSourceRoot(nodes []*Node, source, base string) {
	for _, n := range nodes {
		if n.Kind == "at-rule" && n.Name == "@tailwind" && n.Value == "utilities" {
			n.Value += " " + source
			if n.context == nil {
				n.context = map[string]any{}
			}
			n.context["sourceBase"] = base
		} else {
			forwardSourceRoot(n.Nodes, source, base)
		}
	}
}

func (c *Compiler) addSource(node *Node) error {
	path := node.Value
	negated := len(path) > 3 && strings.HasPrefix(path, "not") && cssSpace(path[3])
	if negated {
		path = strings.TrimLeft(path[3:], " \t\n\r\f")
	}
	inline := strings.HasPrefix(path, "inline(")
	if inline {
		if !strings.HasSuffix(path, ")") {
			return fmt.Errorf("unterminated @source inline(…)")
		}
		path = strings.TrimSpace(path[7 : len(path)-1])
	}
	if len(path) < 2 || path[0] != '"' && path[0] != '\'' || path[len(path)-1] != path[0] {
		return fmt.Errorf("`@source` paths must be quoted.")
	}
	path = path[1 : len(path)-1]
	if !inline {
		c.sources = append(c.sources, Source{node.base, path, negated})
		return nil
	}
	for pattern := range Segments(path, ' ') {
		candidates, err := c.expansion.expand(pattern, 0)
		if err != nil {
			return err
		}
		if negated {
			if c.excludedCandidates == nil {
				c.excludedCandidates = make(map[string]bool)
			}
			for _, candidate := range candidates {
				c.excludedCandidates[candidate] = true
			}
		} else {
			c.inlineCandidates = append(c.inlineCandidates, candidates...)
		}
	}
	return nil
}

// Expand applies Tailwind's brace expansion, including numerical sequences.
func Expand(pattern string) ([]string, error) {
	var budget expansionBudget
	return budget.expand(pattern, 0)
}

const maxExpansion = 32 << 20

type expansionBudget int64

var errExpansion = fmt.Errorf("brace expansion exceeds limit")

func (b *expansionBudget) expand(pattern string, level int) ([]string, error) {
	*b += expansionBudget(len(pattern)) + 16
	if level > 100 || *b > maxExpansion {
		return nil, errExpansion
	}
	start := strings.IndexByte(pattern, '{')
	if start < 0 {
		return []string{pattern}, nil
	}
	end, depth := -1, 0
	for i := start; i < len(pattern); i++ {
		switch pattern[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("The pattern `%s` is not balanced.", pattern)
	}
	inside := pattern[start+1 : end]
	parts := Segments(inside, ',')
	if seq := strings.SplitN(inside, "..", 4); len(seq) == 2 || len(seq) == 3 {
		first, e1 := strconv.Atoi(seq[0])
		last, e2 := strconv.Atoi(seq[1])
		step := 1
		var e3 error
		if len(seq) == 3 {
			step, e3 = strconv.Atoi(seq[2])
		}
		if e1 == nil && e2 == nil && e3 == nil {
			if step == 0 {
				return nil, fmt.Errorf("Step cannot be zero in sequence expansion.")
			}
			if step < 0 {
				step = -step
			}
			if first > last {
				step = -step
			}
			// Unsigned differences also handle MinInt..MaxInt and MinInt steps.
			distance, stride := uint(last)-uint(first), uint(step)
			if first > last {
				distance, stride = -distance, -stride
			}
			intervals := distance / stride
			if intervals >= uint((maxExpansion-*b)/16) {
				return nil, errExpansion
			}
			*b += expansionBudget(intervals+1) * 16
			parts = func(yield func(string) bool) {
				for n := range intervals + 1 {
					if !yield(strconv.Itoa(first + int(n)*step)) {
						return
					}
				}
			}
		}
	}
	var expanded []string
	for part := range parts {
		values, err := b.expand(part, level+1)
		if err != nil {
			return nil, err
		}
		expanded = append(expanded, values...)
	}
	tails, err := b.expand(pattern[end+1:], level+1)
	if err != nil {
		return nil, err
	}
	// Charge the entire Cartesian product before allocating it.
	var row expansionBudget
	for _, part := range expanded {
		row += expansionBudget(start + len(part) + 16)
	}
	for _, tail := range tails {
		*b += row + expansionBudget(len(tail))*expansionBudget(len(expanded))
		if *b > maxExpansion {
			return nil, errExpansion
		}
	}
	result := make([]string, 0, len(expanded)*len(tails))
	for _, tail := range tails {
		for _, part := range expanded {
			result = append(result, pattern[:start]+part+tail)
		}
	}
	return result, nil
}
