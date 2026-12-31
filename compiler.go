package rocketwind

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type utilityDefinition struct {
	Color, Negative, Fractions, HasDefault bool
	Keys                                   []string
	Bare, Default                          string
	Template                               []*Node
	ZeroTemplate                           []*Node
	Static                                 map[string][]*Node
}

// Config controls [New], [Compile], and [NewWithPlugins].
//
// [New] returns no error and defers invalid Theme errors to [Compiler.Build],
// [Compiler.BuildWithSourceMap], [Builder.Build], [Builder.BuildWithSourceMap],
// [Compiler.Prepare], [Compiler.Render], and [Compiler.KnownCandidates].
// [Compile] and [NewWithPlugins] return them immediately.
type Config struct {
	// Compatibility selects older generated CSS. The default follows Tailwind 4.
	Compatibility Compatibility
	// DisablePolyfills is a bitmask of Tailwind 4 compatibility fallbacks to omit.
	// Zero enables both fallbacks.
	DisablePolyfills Polyfills
	// From identifies the input stylesheet in diagnostics and source maps.
	// Leave empty to skip source location tracking when maps are not needed.
	From string
	// Base is the directory used to resolve relative imports, configs, and plugins.
	Base string
	// LoadStylesheet resolves @import and @reference stylesheets. A nil loader
	// resolves only built-in Tailwind stylesheets.
	LoadStylesheet StylesheetLoader
	// LoadModule resolves @config and @plugin modules. A nil loader resolves only
	// built-in standard plugins.
	LoadModule ModuleLoader
	// Important marks generated utility declarations !important.
	Important bool
	// Theme contains CSS theme variables, for example --color-brand: #663399.
	// Values are checked for balanced CSS syntax and declaration boundaries.
	// With [New], [Compiler.Build], [Compiler.BuildWithSourceMap], [Builder.Build],
	// [Builder.BuildWithSourceMap], [Compiler.Prepare], [Compiler.Render], and
	// [Compiler.KnownCandidates] report validation errors.
	Theme map[string]string
	// NoDefaultTheme suppresses Tailwind 4's built-in default theme in [New] and
	// [NewWithPlugins], like @tailwind utilities alone.
	NoDefaultTheme bool
	// InlineTheme emits resolved values rather than theme variable references.
	InlineTheme bool
	// Prefix adds a class prefix (a Tailwind 4 prefix such as "tw" for tw:flex,
	// or a literal Tailwind 3 prefix such as "tw-").
	Prefix string
	// InternalVariablePrefix isolates Tailwind's reserved --tw-* properties
	// without changing class names or application-owned variables. For example,
	// "widget" turns --tw-shadow into --widget-tw-shadow. Use a CSS identifier.
	InternalVariablePrefix string
	// Variants registers custom functional Go variants. Callbacks run during
	// [Compiler.Build] and must be safe for concurrent use when a [Compiler] is shared.
	Variants []Variant
	// Plugins registers named Go plugins for @plugin directives in [Compile].
	// [New] and [NewWithPlugins] ignore it; pass plugins to [NewWithPlugins] as
	// arguments.
	Plugins map[string]Plugin
	// Aliases maps legacy utility prefixes to current utilities and optional value types.
	Aliases map[string]Alias
	// ExistingClasses suppresses helper rules supplied by another stylesheet.
	ExistingClasses ClassSet
}

// Compiler generates CSS from class names and a theme. It is safe for concurrent
// use across goroutines, provided any custom [Utility] or [Variant] callbacks
// registered on it are also safe for concurrent use.
type Compiler struct {
	configErr             error
	v3ConfigSources       []legacyConfigSource
	v3Prefix              string
	v3Layer, v3NextOrder  int
	v3AlwaysRules         []compiledRule
	features              Features
	root                  *SourceRoot
	hasUtilities          bool
	config                Config
	input                 []*Node
	inputCSS              string
	hasInput, themePlaced bool
	themeFlags            map[string]string
	themeSources          map[string]cssLocation
	themeSource           cssLocation
	utilitiesSource       cssLocation
	themeOrder            []string
	keyframes             []*Node
	custom                map[string][]*Node
	customFunctional      map[string][][]*Node
	customOrder           []string
	customVariants        map[string]variantDefinition
	breakpointVariants    map[string]variantDefinition
	variantOrder          []string
	pluginBase            []*Node
	sources               []Source
	inlineCandidates      []string
	expansion             expansionBudget
	excludedCandidates    map[string]bool
	matchingVariants      map[string]*Variant
	matchingUtilities     map[string][]*utilityMatcher
	functionalOrder       []string
	legacyTheme           ConfigObject
	legacyResolved        map[string]bool
	legacyResolving       map[string]bool
	legacyErr             error
	legacyConfig          ConfigObject
	legacyScreenCount     int
	blocklist             map[string]bool
	importantSelector     string
	legacyPending         bool
	legacyPendingTheme    ConfigObject
	legacyReplaced        map[string]bool
	legacyCSSCache        map[string][2]any
	legacyVariantValues   map[string]ConfigObject
	customGroups          map[string][]staticUtilityGroup
	customErrors          map[string]error
}

// New prepares a compiler without an input stylesheet. It ignores the Plugins
// field on [Config]; use [NewWithPlugins] to register plugins directly or
// [Compile] to load them through @plugin directives.
func New(config Config) *Compiler {
	c := newCompiler(config)
	if c.configErr == nil && len(config.Theme) != 0 {
		b := buildContext{compiler: c, used: map[string]bool{}}
		for _, key := range slices.Sorted(maps.Keys(config.Theme)) {
			value := parseValue(config.Theme[key])
			if !b.evaluateFunctions(value, false, 0) {
				if b.err == errThemeDepth || b.err == errThemeExpansion {
					c.configErr = b.err
					break
				}
				// An unused reference may remain unresolved until build time.
				continue
			}
			if !validCSSValue(valueCSS(value)) {
				c.configErr = fmt.Errorf("invalid CSS value for theme %q after expansion", key)
				break
			}
		}
	}
	return c
}

// Compile validates expanded values after collecting the stylesheet's @theme rules.
func newCompiler(config Config) *Compiler {
	if config.Compatibility == Tailwind3 {
		config.NoDefaultTheme = true
	}
	config.Theme = maps.Clone(config.Theme)
	config.Aliases = maps.Clone(config.Aliases)
	config.ExistingClasses = maps.Clone(config.ExistingClasses)
	c := &Compiler{config: config, customVariants: map[string]variantDefinition{}, matchingVariants: map[string]*Variant{}}
	for _, key := range slices.Sorted(maps.Keys(config.Theme)) {
		if !validCSSValue(config.Theme[key]) {
			if c.configErr == nil {
				c.configErr = fmt.Errorf("invalid CSS value for theme %q", key)
			}
			delete(config.Theme, key)
		}
	}
	if config.Compatibility == Tailwind3 {
		c.v3Prefix, c.config.Prefix = config.Prefix, ""
		c.initializeLegacyTheme()
		_ = c.resolveAllLegacyTheme() // The generated default theme has no cycles.
	} else if !config.NoDefaultTheme {
		c.keyframes = slices.Clip(builtinKeyframes)
	}
	for _, variant := range config.Variants {
		c.addVariant(variant)
	}
	c.prepareBreakpoints()
	return c
}

// Candidates returns a sorted, unique manifest of potential class names,
// including inline sources and safelists, with configured exclusions removed.
// Unknown names are retained: Build ignores them, and a later configuration may
// define them. The returned slice is independent of the compiler and input.
func (c *Compiler) Candidates(classes []string) []string {
	result := make([]string, 0, len(classes)+len(c.inlineCandidates))
	result = append(result, classes...)
	result = append(result, c.inlineCandidates...)
	result = slices.DeleteFunc(result, func(name string) bool {
		return name == "" || c.blocklist[name] || c.excludedCandidates[name] || c.config.ExistingClasses.Contains(name)
	})
	slices.Sort(result)
	return slices.Compact(result)
}

// Build generates CSS for exactly these candidates. Calls are independent and
// may run concurrently. Use NewBuilder for incremental, cumulative builds.
func (c *Compiler) Build(candidates []string) (string, error) {
	css, _, err := c.build(candidates, false)
	return css, err
}

func (c *Compiler) build(candidates []string, track bool) (string, *decodedSourceMap, error) {
	if c.configErr != nil {
		return "", nil, c.configErr
	}
	if c.hasInput && c.features == 0 && c.config.Compatibility != Tailwind3 {
		if track {
			return c.inputCSS, c.identitySourceMap(), nil
		}
		return c.inputCSS, nil, nil
	}
	b := buildContext{compiler: c, used: make(map[string]bool), track: track}
	if len(c.inlineCandidates) > 0 {
		candidates = append(slices.Clone(candidates), c.inlineCandidates...)
	}
	var rules []compiledRule
	if !c.hasInput || c.hasUtilities {
		rules = b.compileRules(candidates)
	}
	result := b.renderRules(rules)
	var sourceMap *decodedSourceMap
	if track {
		sourceMap = createSourceMap(result, b.mappings)
	}
	return result, sourceMap, b.err
}

func (b *buildContext) renderRules(rules []compiledRule) string {
	if b.compiler.config.Compatibility == Tailwind3 {
		return b.renderV3Rules(rules)
	}
	c := b.compiler
	var nodes []*Node
	for _, r := range rules {
		nodes = append(nodes, r.node)
	}
	if c.importantSelector != "" && len(nodes) > 0 {
		nodes = []*Node{{Kind: "rule", Name: c.importantSelector, Nodes: nodes}}
	}
	if !c.hasInput && len(c.pluginBase) > 0 {
		nodes = append(slices.Clone(c.pluginBase), nodes...)
	}
	if c.hasInput {
		var expand func([]*Node) []*Node
		expand = func(input []*Node) []*Node {
			var result []*Node
			for _, n := range input {
				if n.Kind == "utilities" {
					result = append(result, nodes...)
				} else {
					copy := *n
					if n.Nodes != nil {
						copy.Nodes = expand(n.Nodes)
					}
					result = append(result, &copy)
				}
			}
			return result
		}
		nodes = expand(c.input)
	}
	return b.render(nodes)
}

func (b *buildContext) compileRules(candidates []string) []compiledRule {
	// Source scanners also return identifiers and prose. Keep only recognized
	// candidates here instead of sizing and filling a map for every source word.
	seen := make(map[string]bool, min(len(candidates), 1024))
	var rules []compiledRule
	for _, raw := range candidates {
		if b.compiler.blocklist[raw] {
			continue
		}
		if !b.inApply && (b.compiler.excludedCandidates[raw] || b.compiler.config.ExistingClasses.Contains(raw)) {
			continue
		}
		if seen[raw] {
			continue
		}
		if !b.inApply && strings.HasPrefix(raw, "--") {
			seen[raw] = true
			key := raw
			if prefix := b.compiler.config.Prefix; prefix != "" {
				key = "--" + key[min(len(key), len(prefix)+3):]
			}
			key = Unescape(key)
			if b.themeValue(key) != "" {
				b.externalVariables = append(b.externalVariables, key)
			}
			continue
		}
		b.compiler.parseInto(raw, func(candidate Candidate) bool {
			seen[raw] = true
			variants := make([]*parsedVariant, len(candidate.Variants))
			for i, variant := range candidate.Variants {
				variants[i] = b.compiledVariant(variant)
			}
			if b.compiler.config.Compatibility == Tailwind3 {
				slices.Reverse(variants)
			}
			key := slices.Clone(variants)
			slices.SortFunc(key, func(a, z *parsedVariant) int { return -b.compareParsedVariant(a, z) })
			key = slices.CompactFunc(key, func(a, z *parsedVariant) bool { return b.compareParsedVariant(a, z) == 0 })
			groups := b.candidateGroups(candidate)
			if b.err != nil {
				return false
			}
			for _, nodes := range groups {
				v3Order := 1 << 20
				v3Shared := false
				if len(nodes) > 0 && nodes[0].Kind == "v3-order" {
					v3Order, _ = strconv.Atoi(nodes[0].Value)
					v3Shared = nodes[0].v3Shared && len(variants) == 0 && !candidate.Important && !b.inApply
					nodes = nodes[1:]
				}
				if b.compiler.config.Compatibility == Tailwind3 && (len(variants) > 0 || candidate.Important || b.inApply) {
					nodes = v3FilterRules(nodes)
				}
				nodes = b.evaluateNodes(nodes)
				if b.err != nil {
					// Skip unresolved candidates, but propagate unsafe expansions and limits.
					if b.err == errThemeExpansion || b.err == errThemeDepth || errors.Is(b.err, errInvalidExpandedCSS) {
						return false
					}
					b.err = nil
					continue
				}
				if len(nodes) == 0 || b.compiler.config.Compatibility == Tailwind3 && !v3ParsableNodes(nodes) {
					continue
				}
				order, count := sortProperties(nodes)
				if b.compiler.config.Compatibility == Tailwind3 {
					order = []int{v3Order}
					count = 0
				}
				n := &Node{Kind: "rule", Name: "." + Escape(raw), Nodes: nodes}
				if b.compiler.config.Compatibility == Tailwind3 {
					n.Name = "." + v3Escape(raw)
					n.variant = len(variants) > 0
				}
				if b.compiler.config.Compatibility != Tailwind3 && (candidate.Important || b.compiler.config.Important && !b.inApply) {
					n = cloneNode(n, "", true)
				}
				valid := true
				for _, variant := range variants {
					n.Nodes, valid = b.applyVariant(n.Nodes, variant)
					if !valid {
						break
					}
				}
				if b.err == errVariantExpansion {
					return false
				}
				if !valid {
					continue
				}
				if b.compiler.config.Compatibility == Tailwind3 {
					component := v3Order < -1
					if candidate.Important || !component && b.compiler.config.Important && !b.inApply {
						n = v3ImportantNode(n)
					}
					if !component && !b.inApply && b.compiler.importantSelector != "" {
						n = &Node{Kind: "rule", Name: b.compiler.importantSelector, Nodes: []*Node{n}}
					}
				}
				if b.compiler.utilitiesSource.source != nil {
					n = cloneNode(n, "", false)
					setLocations([]*Node{n}, b.compiler.utilitiesSource, false)
				}
				rules = append(rules, compiledRule{raw: raw, node: n, order: order, count: count, variants: key, v3Shared: v3Shared})
			}
			return true
		})
		if b.err != nil {
			return rules
		}
	}
	slices.SortStableFunc(rules, b.compareRules)
	return rules
}

func (b *buildContext) compareRules(a, z compiledRule) int {
	if b.compiler.config.Compatibility == Tailwind3 && len(a.variants) > 0 && len(z.variants) > 0 {
		if v := cmp.Compare(boolInt(a.order[0] >= 0), boolInt(z.order[0] >= 0)); v != 0 {
			return v
		}
	}
	if v := b.compareVariantKeys(a.variants, z.variants); v != 0 {
		return v
	}
	for i := 0; i < max(len(a.order), len(z.order)); i++ {
		if i == len(a.order) {
			return 1
		}
		if i == len(z.order) {
			return -1
		}
		if v := cmp.Compare(a.order[i], z.order[i]); v != 0 {
			return v
		}
	}
	if v := cmp.Compare(z.count, a.count); v != 0 {
		return v
	}
	if b.compiler.config.Compatibility == Tailwind3 {
		return strings.Compare(a.raw, z.raw)
	}
	return naturalCompare(a.raw, z.raw)
}

type buildContext struct {
	expansion         int
	outputAST         *[]*Node
	track             bool
	mappings          []cssMapping
	features          Features
	err               error
	inApply           bool
	standalone        bool
	compiler          *Compiler
	used              map[string]bool
	applyStack        []string
	externalVariables []string
	v3Colors          map[string]ConfigObject
}

type compiledRule struct {
	v3Shared bool
	variants []*parsedVariant
	raw      string
	node     *Node
	order    []int
	count    int
}

func parseClass(raw, prefix string) (base string, variants []string, important, ok bool) {
	parts := slices.Collect(Segments(raw, ':'))
	if prefix != "" {
		if len(parts) < 2 || parts[0] != prefix {
			return
		}
		parts = parts[1:]
	}
	base = parts[len(parts)-1]
	variants = parts[:len(parts)-1]
	if strings.HasSuffix(base, "!") {
		important = true
		base = base[:len(base)-1]
	} else if strings.HasPrefix(base, "!") {
		important = true
		base = base[1:]
	}
	ok = base != ""
	return
}

func (b *buildContext) themeValue(key string) string {
	if value, ok := b.compiler.config.Theme[key]; ok {
		return value
	}
	if b.compiler.config.NoDefaultTheme {
		return ""
	}
	return builtinTheme[key]
}

func (b *buildContext) theme(key string) string {
	value := b.themeValue(key)
	if value == "" {
		if _, defined := b.compiler.config.Theme[key]; !defined {
			return ""
		}
	}
	flags := b.compiler.themeFlags[key]
	if b.compiler.config.InlineTheme || strings.Contains(flags, "inline") {
		return value
	}
	b.used[key] = true
	if p := b.compiler.config.Prefix; p != "" {
		key = "--" + p + "-" + key[2:]
	}
	if strings.Contains(flags, "reference") && value != "" {
		return "var(" + Escape(key) + ", " + value + ")"
	}
	return "var(" + Escape(key) + ")"
}

func (b *buildContext) resolve(value string, keys []string) string {
	for _, key := range keys {
		namespace := key
		if value != "" {
			key += "-" + value
		}
		if ignoredThemeKey(key, namespace) {
			continue
		}
		if v := b.theme(key); v != "" {
			return v
		}
		if strings.Contains(value, ".") {
			if v := b.theme(strings.ReplaceAll(key, ".", "_")); v != "" {
				return v
			}
		}
	}
	return ""
}

func (b *buildContext) candidateGroups(candidate Candidate) [][]*Node {
	modifier := ""
	modifierArbitrary := false
	if candidate.Modifier != nil {
		modifier, modifierArbitrary = candidate.Modifier.Value, candidate.Modifier.Kind == "arbitrary"
	}
	switch candidate.Kind {
	case "static":
		if err := b.compiler.customErrors[candidate.Root]; err != nil {
			b.err = err
			return nil
		}
		var result [][]*Node
		if groups := b.compiler.customGroups[candidate.Root]; len(groups) > 0 {
			for _, group := range groups {
				nodes := group.nodes
				if group.fromAddUtilities {
					nodes = replaceUtilityReferences(nodes, candidate.Root, candidate.Raw)
				}
				result = append(result, nodes)
			}
		} else if nodes := b.compiler.custom[candidate.Root]; len(nodes) > 0 {
			result = append(result, nodes)
		}
		if b.compiler.config.Compatibility == Tailwind3 {
			result = append(result, b.v3Static(candidate.Root)...)
		} else if candidate.Root == "container" {
			result = append(result, b.container())
		} else if nodes := builtinStatic[candidate.Root]; len(nodes) > 0 {
			result = append(result, nodes)
		}
		return result
	case "arbitrary":
		if b.compiler.config.Compatibility == Tailwind3 && !strings.HasPrefix(candidate.Property, "--") {
			candidate.Property = cssPropertyName(candidate.Property)
		}
		value := candidate.Value.Value
		if modifier != "" {
			value = b.colorAlpha(value, modifier, modifierArbitrary)
			if value == "" {
				return nil
			}
		}
		return [][]*Node{declarations(candidate.Property, value)}
	default: // Parse yields only static, arbitrary, or functional candidates.
		value, dataType, arbitrary := "", "", false
		if candidate.Value != nil {
			value, dataType, arbitrary = candidate.Value.Value, candidate.Value.DataType, candidate.Value.Kind == "arbitrary"
		}
		groups := b.functionalGroups(candidate.Root, value, modifier, dataType, arbitrary, modifierArbitrary)
		for _, fallback := range []bool{false, true} {
			if fallback && len(groups) > 0 {
				break
			}
			for _, matcher := range b.compiler.matchingUtilities[candidate.Root] {
				if (len(matcher.Types) > 1 && slices.Contains(matcher.Types, TypeAny)) != fallback {
					continue
				}
				nodes, stop := b.matchUtility(matcher, candidate)
				if stop {
					return groups
				}
				if len(nodes) > 0 {
					groups = append(groups, nodes)
				}
			}
		}
		return groups
	}
}

func (b *buildContext) functionalGroups(root, value, mod, dataType string, arbitrary, modArbitrary bool) [][]*Node {
	var result [][]*Node
	if b.compiler.config.Compatibility == Tailwind3 {
		result = b.v3Functional(root, value, mod, dataType, arbitrary, modArbitrary)
	} else if nodes := b.functional(root, value, mod, dataType, arbitrary, modArbitrary); len(nodes) > 0 {
		result = append(result, nodes)
	}
	for _, definition := range b.compiler.customFunctional[root] {
		if nodes := b.customUtility(definition, value, mod, dataType, arbitrary, modArbitrary); len(nodes) > 0 {
			result = append(result, nodes)
		}
	}
	return result
}

func (b *buildContext) functional(root, value, mod, dataType string, arbitrary, modArbitrary bool) []*Node {
	negative := strings.HasPrefix(root, "-")
	name := strings.TrimPrefix(root, "-")
	for _, d := range builtinFunctional[name] {
		if negative && !d.Negative {
			continue
		}
		resolved := ""
		if d.Color {
			if value == "" {
				continue
			}
			if arbitrary {
				resolved = value
			} else {
				resolved = b.resolveColor(value, d.Keys)
			}
			resolved = b.colorAlpha(resolved, mod, modArbitrary)
		} else if arbitrary {
			if mod != "" {
				continue
			}
			resolved = value
		} else if value == "" {
			if mod != "" {
				continue
			}
			if d.HasDefault {
				resolved = d.Default
			} else {
				resolved = b.resolve("", d.Keys)
			}
		} else {
			fraction := ""
			if mod != "" && !modArbitrary {
				fraction = value + "/" + mod
			}
			key := value
			if fraction != "" {
				key = fraction
			}
			resolved = b.resolve(key, d.Keys)
			if resolved != "" && mod != "" && fraction == "" {
				continue
			}
			if resolved == "" && d.Fractions && fraction != "" && positiveInteger(value) && positiveInteger(mod) {
				resolved = "calc(" + value + " / " + mod + " * 100%)"
			}
			if resolved == "" {
				resolved = b.bare(d.Bare, value, fraction, negative)
				if !strings.Contains(resolved, "/") && mod != "" {
					continue
				}
				if resolved != "" && (d.Bare == "spacing" || d.Bare == "angle") && negative {
					return instantiate(d, resolved)
				}
			}
			if resolved == "" && !negative && mod == "" {
				if nodes := d.Static[value]; nodes != nil {
					return nodes
				}
			}
		}
		if resolved == "" {
			continue
		}
		if negative {
			resolved = formatMath("calc(" + resolved + " * -1)")
		}
		return instantiate(d, resolved)
	}
	return b.manual(root, value, mod, dataType, arbitrary, modArbitrary)
}

func instantiate(d utilityDefinition, value string) []*Node {
	if d.ZeroTemplate != nil && zeroLength(value) {
		return cloneNodes(d.ZeroTemplate, value, false)
	}
	return cloneNodes(d.Template, value, false)
}

func zeroLength(s string) bool {
	if strings.HasPrefix(s, "calc(") && strings.HasSuffix(s, " * -1)") {
		s = s[5 : len(s)-6]
	}
	i := 0
	for i < len(s) && (digit(s[i]) || strings.ContainsRune("+-.eE", rune(s[i]))) {
		i++
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	return err == nil && n == 0 && (i == len(s) || isLength(s))
}

func (b *buildContext) bare(kind, value, fraction string, negative bool) string {
	switch kind {
	case "spacing":
		if !quarterNumber(value) {
			return ""
		}
		spacing := b.theme("--spacing")
		if spacing == "" {
			return ""
		}
		if value == "0" {
			return "0px"
		}
		if value == "1" && !negative {
			return spacing
		}
		if negative {
			value = "-" + value
		}
		return "calc(" + spacing + " * " + value + ")"
	case "ratio":
		if a, z, ok := strings.Cut(fraction, "/"); ok && quarterNumber(a) && quarterNumber(z) {
			return fraction
		}
	case "grid":
		if positiveInteger(value) && value != "0" {
			return "repeat(" + value + ", minmax(0, 1fr))"
		}
	case "stretch":
		if strings.HasSuffix(value, "%") {
			n, err := strconv.Atoi(value[:len(value)-1])
			if err == nil && n >= 50 && n <= 200 {
				return value
			}
		}
	case "angle":
		if positiveInteger(value) {
			if negative && value != "0" {
				value = "-" + value
			}
			if value == "0" || value == "1" || value == "-1" {
				return value + "deg"
			}
			return "calc(1deg * " + value + ")"
		}
	case "opacity":
		if quarterNumber(value) {
			return value + "%"
		}
	default:
		if strings.HasPrefix(kind, "integer") && positiveInteger(value) {
			return value + kind[len("integer"):]
		}
	}
	return ""
}

func positiveInteger(s string) bool {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !digit(s[i]) {
			return false
		}
	}
	return true
}

func quarterNumber(s string) bool {
	n, err := strconv.ParseFloat(s, 64)
	return err == nil && n >= 0 && n*4 == float64(int64(n*4)) && strconv.FormatFloat(n, 'f', -1, 64) == s
}

func (b *buildContext) resolveColor(s string, keys []string) string {
	switch s {
	case "inherit", "transparent":
		return s
	case "current":
		return "currentcolor"
	}
	return b.resolve(s, keys)
}

func (b *buildContext) colorAlpha(value, mod string, arbitrary bool) string {
	if b.compiler.config.Compatibility == Tailwind3 {
		if mod == "" {
			return strings.ReplaceAll(value, "<alpha-value>", "1")
		}
		if !arbitrary {
			mod = themeString(configObject(b.compiler.themeLookup("opacity")).Get(mod))
			if mod == "" {
				return ""
			}
		}
		return v3WithAlpha(value, mod, "")
	}
	if value == "" || mod == "" {
		return value
	}
	alpha := mod
	if !arbitrary {
		alpha = b.resolve(mod, []string{"--opacity"})
		if alpha == "" {
			if !quarterNumber(mod) {
				return ""
			}
			alpha = mod + "%"
		}
	}
	if n, err := strconv.ParseFloat(alpha, 64); err == nil {
		alpha = strconv.FormatFloat(n*100, 'f', -1, 64) + "%"
	}
	if alpha == "100%" {
		return value
	}
	return "color-mix(in oklab, " + value + " " + alpha + ", transparent)"
}

func declarations(property, value string) []*Node {
	return []*Node{{Kind: "declaration", Name: property, Value: value}}
}

func cloneNode(n *Node, value string, important bool) *Node {
	r := *n
	r.Value = strings.ReplaceAll(r.Value, "__ROCKETWIND_VALUE__", value)
	if r.Kind == "declaration" && !strings.HasPrefix(r.Name, "--tw-sort") {
		r.Important = r.Important || important
	}
	if n.Kind == "at-root" {
		important = false
	}
	if n.Nodes != nil {
		r.Nodes = cloneNodes(n.Nodes, value, important)
	}
	return &r
}

func cloneNodes(nodes []*Node, value string, important bool) []*Node {
	result := make([]*Node, len(nodes))
	for i, n := range nodes {
		result[i] = cloneNode(n, value, important)
	}
	return result
}

func sortProperties(nodes []*Node) ([]int, int) {
	var order []int
	count := 0
	seenSort := false
	queue := slices.Clone(nodes)
	for i := 0; i < len(queue); i++ {
		n := queue[i]
		if n.Kind == "declaration" {
			count++
			if seenSort {
				continue
			}
			if n.Name == "--tw-sort" {
				if p, ok := propertyOrder[n.Value]; ok {
					order = append(order, p)
					seenSort = true
				}
				continue
			}
			if p, ok := propertyOrder[n.Name]; ok {
				order = append(order, p)
			}
		} else if n.Kind == "rule" || n.Kind == "at-rule" {
			queue = append(queue, n.Nodes...)
		}
	}
	slices.Sort(order)
	return slices.Compact(order), count
}

// Tailwind compares digit runs numerically, including runs after decimal points.
func naturalCompare(a, z string) int {
	for i := 0; i < min(len(a), len(z)); i++ {
		if digit(a[i]) && digit(z[i]) {
			aEnd, zEnd := i+1, i+1
			for aEnd < len(a) && digit(a[aEnd]) {
				aEnd++
			}
			for zEnd < len(z) && digit(z[zEnd]) {
				zEnd++
			}
			x, _ := strconv.ParseFloat(a[i:aEnd], 64)
			y, _ := strconv.ParseFloat(z[i:zEnd], 64)
			if v := cmp.Compare(x, y); v != 0 {
				return v
			}
			if v := strings.Compare(a[i:aEnd], z[i:zEnd]); v != 0 {
				return v
			}
			i = aEnd - 1
		} else if v := cmp.Compare(a[i], z[i]); v != 0 {
			return v
		}
	}
	return cmp.Compare(len(a), len(z))
}

func ignoredThemePrefixes(namespace string) []string {
	switch namespace {
	case "--font":
		return []string{"--font-weight", "--font-size"}
	case "--inset":
		return []string{"--inset-shadow", "--inset-ring"}
	case "--text":
		return []string{"--text-color", "--text-decoration-color", "--text-decoration-thickness", "--text-indent", "--text-shadow", "--text-underline-offset"}
	case "--grid-column":
		return []string{"--grid-column-start", "--grid-column-end"}
	case "--grid-row":
		return []string{"--grid-row-start", "--grid-row-end"}
	}
	return nil
}

func ignoredThemeKey(key, namespace string) bool {
	for _, prefix := range ignoredThemePrefixes(namespace) {
		if key == prefix || strings.HasPrefix(key, prefix+"-") {
			return true
		}
	}
	return false
}
