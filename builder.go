package rocketwind

import "slices"

// Builder accumulates candidates and compiles only additions. Keep one per
// stylesheet or watch session. Construct a Builder with [Compiler.NewBuilder];
// do not use a zero value directly. A Builder is not safe for concurrent use;
// independent builders can share their immutable [Compiler].
type Builder struct {
	compiler          *Compiler
	seen              map[string]bool
	rules             []compiledRule
	css               string
	sourceMap         *SourceMap
	built             bool
	externalVariables []string
}

// NewBuilder creates an incremental [Builder] that compiles only newly seen
// classes and returns cached CSS when nothing changed. Additions accumulate
// until [Builder.Reset]. Each [Builder] belongs to one caller; independent
// builders may share a [Compiler] concurrently.
func (c *Compiler) NewBuilder() *Builder { return &Builder{compiler: c, seen: make(map[string]bool)} }

// Build adds candidates and returns the complete stylesheet. Repeating an
// unchanged candidate set returns the cached CSS without allocating. If an
// addition fails, Build rolls it back and returns the last valid CSS alongside
// the error (unlike [Compiler.Build], whose CSS must be discarded on error).
func (builder *Builder) Build(candidates []string) (string, error) {
	return builder.build(candidates, false)
}

func (builder *Builder) build(candidates []string, track bool) (string, error) {
	c := builder.compiler
	if c.configErr != nil {
		return "", c.configErr
	}
	if c.hasInput && c.features == 0 && c.config.Compatibility != Tailwind3 {
		return c.inputCSS, nil
	}
	var local [64]string
	added := local[:0]
	add := func(candidates []string) {
		for _, raw := range candidates {
			if builder.seen[raw] {
				continue
			}
			builder.seen[raw] = true
			added = append(added, raw)
		}
	}
	add(candidates)
	if !builder.built {
		add(c.inlineCandidates)
	}
	if len(added) == 0 && builder.built {
		return builder.css, nil
	}
	b := buildContext{compiler: c, used: map[string]bool{}, track: track}
	var rules []compiledRule
	if !c.hasInput || c.hasUtilities {
		rules = b.compileRules(added)
	}
	if b.err != nil {
		for _, class := range added {
			delete(builder.seen, class)
		}
		return builder.css, b.err
	}
	if len(rules) == 0 && len(b.externalVariables) == 0 && builder.built {
		return builder.css, nil
	}
	b.externalVariables = append(builder.externalVariables, b.externalVariables...)
	merged := append(builder.rules, rules...)
	slices.SortStableFunc(merged, b.compareRules)
	css := b.renderRules(merged)
	if b.err != nil {
		for _, class := range added {
			delete(builder.seen, class)
		}
		// Stable sorting preserved the order of the previously committed rules.
		builder.rules = slices.DeleteFunc(merged, func(r compiledRule) bool { return !builder.seen[r.raw] })
		return builder.css, b.err
	}
	builder.rules, builder.externalVariables, builder.css = merged, b.externalVariables, css
	builder.sourceMap = nil
	if track {
		builder.sourceMap = createSourceMap(builder.css, b.mappings).encode()
	}
	builder.built = true
	return builder.css, nil
}

// Reset starts a fresh stylesheet while retaining candidate storage capacity.
func (builder *Builder) Reset() {
	clear(builder.seen)
	clear(builder.rules)
	builder.rules = builder.rules[:0]
	clear(builder.externalVariables)
	builder.externalVariables = builder.externalVariables[:0]
	builder.css = ""
	builder.sourceMap = nil
	builder.built = false
}

// KnownCandidates returns the sorted, unique names from Candidates that
// generate rules. It reports configuration and plugin errors. It drops
// --variable references, so pass the full scan results to [Compiler.Build].
func (c *Compiler) KnownCandidates(classes []string) ([]string, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	names := c.Candidates(classes)
	order, err := c.classOrder(names)
	if err != nil {
		return nil, err
	}
	known := names[:0]
	for i, name := range names {
		if order[i] >= 0 {
			known = append(known, name)
		}
	}
	return known, nil
}

// ClassOrder returns each class's position in Tailwind's generated rule order.
// Unknown classes have order -1. Duplicates receive the same position. Existing
// stylesheet exclusions do not affect ordering.
func (c *Compiler) ClassOrder(classes []string) []int {
	order, _ := c.classOrder(classes)
	return order
}

func (c *Compiler) classOrder(classes []string) ([]int, error) {
	b := buildContext{compiler: c, used: map[string]bool{}, inApply: true}
	rules := b.compileRules(classes)
	positions := make(map[string]int, len(rules))
	for _, rule := range rules {
		if _, exists := positions[rule.raw]; !exists {
			positions[rule.raw] = len(positions)
		}
	}
	result := make([]int, len(classes))
	for i, class := range classes {
		position, known := positions[class]
		if !known {
			position = -1
		}
		result[i] = position
	}
	return result, b.err
}

// SortClasses returns classes in CSS order, with unknown classes first.
// Ties use Tailwind's natural name ordering. The input is left untouched.
func (c *Compiler) SortClasses(classes []string) ([]string, error) {
	order, err := c.classOrder(classes)
	if err != nil {
		return nil, err
	}
	indices := make([]int, len(classes))
	for i := range indices {
		indices[i] = i
	}
	slices.SortStableFunc(indices, func(a, b int) int {
		if order[a] != order[b] {
			return order[a] - order[b]
		}
		return naturalCompare(classes[a], classes[b])
	})
	result := make([]string, len(classes))
	for i, index := range indices {
		result[i] = classes[index]
	}
	return result, nil
}
