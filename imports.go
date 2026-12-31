package rocketwind

import (
	_ "embed"
	"fmt"
	"strings"
)

// Tailwind's published index.css has different quoting and line breaks from
// the individual stylesheets. Preserve both forms for unoptimized builds.
var (
	//go:embed data/index.css
	indexCSS string
	//go:embed data/theme.css
	themeCSS string
	//go:embed data/preflight.css
	preflightCSS string
)

// Stylesheet is an imported stylesheet. Base is used for its relative imports.
type Stylesheet struct{ Path, Base, Content string }

// StylesheetLoader resolves @import and @reference specifiers for the
// LoadStylesheet field on [Config]. A custom loader replaces built-in
// resolution as well, including "tailwindcss"; delegate to [Filesystem] to
// keep built-in stylesheets. A nil loader resolves built-ins only.
type StylesheetLoader func(id, base string) (Stylesheet, error)

func loadBuiltinStylesheet(id string) (Stylesheet, bool) {
	name := strings.TrimSuffix(id, ".css")
	var content string
	switch name {
	case "tailwindcss", "tailwindcss/index":
		name, content = "tailwindcss/index", indexCSS
	case "tailwindcss/theme":
		content = themeCSS
	case "tailwindcss/preflight":
		content = preflightCSS
	case "tailwindcss/utilities":
		return Stylesheet{Path: "rocketwind:tailwindcss/utilities.css", Content: "@tailwind utilities;"}, true
	default:
		return Stylesheet{}, false
	}
	return Stylesheet{Path: "rocketwind:" + name + ".css", Base: "rocketwind:tailwindcss", Content: content}, true
}

func importFeatures(nodes []*Node) Features {
	for _, n := range nodes {
		if n.Kind == "at-rule" && (n.Name == "@import" || n.Name == "@reference") {
			_, _, _, _, valid, _ := parseImportParams(n.Value)
			if valid {
				return FeatureImport
			}
		}
		if importFeatures(n.Nodes) != 0 {
			return FeatureImport
		}
	}
	return 0
}
func resolveImports(nodes []*Node, config Config, base string, depth int) ([]*Node, error) {
	var result []*Node
	for _, n := range nodes {
		n.base = base
		if n.Kind == "at-rule" && (strings.EqualFold(n.Name, "@import") || n.Name == "@reference") {
			uri, layer, media, supports, valid, err := parseImportParams(n.Value)
			if err != nil {
				return nil, err
			}
			if !valid || strings.HasPrefix(uri, "data:") || strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
				result = append(result, n)
				continue
			}
			if n.Name == "@reference" {
				media = "reference"
			}
			if depth > 100 {
				return nil, fmt.Errorf("Exceeded maximum recursion depth while resolving `%s` in `%s`)", uri, base)
			}
			var source Stylesheet
			if config.LoadStylesheet != nil {
				source, err = config.LoadStylesheet(uri, base)
			} else {
				var found bool
				source, found = loadBuiltinStylesheet(uri)
				if !found {
					err = fmt.Errorf("No `loadStylesheet` function provided to `compile`")
				}
			}
			if err != nil {
				return nil, err
			}
			from := ""
			if config.From != "" {
				from = source.Path
			}
			ast, err := ParseCSS(source.Content, from)
			if err != nil {
				return nil, err
			}
			ast, err = resolveImports(ast, config, source.Base, depth+1)
			if err != nil {
				return nil, err
			}
			if layer != nil {
				ast = []*Node{withLocation(&Node{Kind: "at-rule", Name: "@layer", Value: *layer, Nodes: ast}, location(n))}
			}
			if media != "" {
				ast = []*Node{withLocation(&Node{Kind: "at-rule", Name: "@media", Value: media, Nodes: ast, base: base}, location(n))}
			}
			if supports != "" {
				if !strings.HasPrefix(supports, "(") {
					supports = "(" + supports + ")"
				}
				ast = []*Node{withLocation(&Node{Kind: "at-rule", Name: "@supports", Value: supports, Nodes: ast}, location(n))}
			}
			result = append(result, ast...)
			continue
		}
		if n.Nodes != nil {
			var err error
			n.Nodes, err = resolveImports(n.Nodes, config, base, depth)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, n)
	}
	return result, nil
}
func parseImportParams(s string) (uri string, layer *string, media, supports string, valid bool, err error) {
	nodes := parseValue(s)
	for i, n := range nodes {
		if n.kind == 's' {
			continue
		}
		if n.kind == 'w' && uri == "" {
			if len(n.value) < 2 || n.value[0] != '\'' && n.value[0] != '"' {
				return
			}
			uri = n.value[1 : len(n.value)-1]
			continue
		}
		if n.kind == 'f' && strings.EqualFold(n.value, "url") {
			return
		}
		if uri == "" {
			return
		}
		if (n.kind == 'w' || n.kind == 'f') && strings.EqualFold(n.value, "layer") {
			if layer != nil && *layer != "" {
				return
			}
			if supports != "" {
				err = fmt.Errorf("`layer(…)` in an `@import` should come before any other functions or conditions")
				return
			}
			v := valueCSS(n.nodes)
			layer = &v
			continue
		}
		if n.kind == 'f' && strings.EqualFold(n.value, "supports") {
			if supports != "" {
				return
			}
			supports = valueCSS(n.nodes)
			continue
		}
		media = valueCSS(nodes[i:])
		break
	}
	valid = uri != ""
	return
}
