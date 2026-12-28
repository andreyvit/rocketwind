package rocketwind

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestEditableCSS(t *testing.T) {
	for _, s := range []string{"", "calc(100% - 1rem)", "rgb(0 0 0 / 0.5)", `"Segoe UI", sans-serif`, "var(--x, fallback)", "url(data:image/png;base64,abc)", "url('foo')", "foo/*ok*/", `a\;b`, "[a]", "f({x})", "'a\\\r\nb'"} {
		if !validCSSValue(s) {
			t.Error(s)
		}
	}
	c := New(Config{})
	prepare := func(src string) *Template {
		tpl, err := c.Prepare(src, TemplateOptions{TypeOf: templateTypes(map[string]ValueType{"x": TypeLength})})
		if err != nil {
			t.Fatal(err)
		}
		return tpl
	}
	render := func(tpl *Template, s string) (string, error) {
		return tpl.CSS(".demo", func(Parameter) (Value, error) { return Value{CSS: s}, nil })
	}
	width := prepare("w-{x}")
	for _, s := range []string{"1rem} body{display:none", "x {} html:has(&) body {display:none}", "/*", "'", "var(--unclosed", "a;b", "a\\", "[)", "'a\nb'", "data:x;color:red"} {
		if _, err := render(width, s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := render(prepare("w-[calc({x})]"), "data:a;b"); err == nil {
		t.Error("data outside url")
	}
	image := prepare("bg-[url({x})]")
	if css, err := render(image, "images/logo.svg?v=1;dark"); err != nil || !strings.Contains(css, "url(images/logo.svg?v=1;dark)") {
		t.Fatal(css, err)
	}
	if css, err := render(image, "data:image/png;base64,abc"); err != nil || !strings.Contains(css, "url(data:image/png;base64,abc)") {
		t.Fatalf("%s %v", css, err)
	}
	for _, s := range []string{"a);color:red;(b", "data:a);color:red;(b", "a(b)"} {
		if _, err := render(image, s); err == nil {
			t.Error(s)
		}
	}
	if _, err := render(prepare("[--label:'hello_{x}']"), "'oops'"); err == nil {
		t.Fatal("closed surrounding string")
	}
}
func TestThemeValidation(t *testing.T) {
	cfg := Config{Theme: map[string]string{"--z": "x;", "--a": "var(--unclosed"}}
	check := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "--a") {
			t.Fatal(err)
		}
	}
	c := New(cfg)
	if len(c.config.Theme) != 0 || len(cfg.Theme) != 2 {
		t.Fatal("invalid preview or mutated config")
	}
	_, err := Compile("", cfg)
	check(err)
	_, err = NewWithPlugins(cfg)
	check(err)
	_, err = c.KnownCandidates(nil)
	check(err)
	_, err = c.Prepare("", TemplateOptions{})
	check(err)
	_, err = c.Render(nil)
	check(err)
	_, _, err = c.BuildWithSourceMap(nil)
	check(err)
	_, err = c.NewBuilder().Build(nil)
	check(err)
	cfg.Compatibility = Tailwind3
	_, err = Compile("", cfg)
	check(err)
}
func TestCSSLimits(t *testing.T) {
	for _, s := range []string{strings.Repeat(".a{", 1000000), strings.Repeat("(", 257), strings.Repeat("[", 257), "--x:" + strings.Repeat("[", 257)} {
		if _, err := ParseCSS(s, ""); err == nil || !strings.Contains(err.Error(), "nesting") {
			t.Fatal(err)
		}
	}
	if validArbitrary(strings.Repeat("(", 257) + strings.Repeat(")", 257)) {
		t.Fatal("deep arbitrary")
	}
	check := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "expansion exceeds") {
			t.Fatal(err)
		}
	}
	nested := strings.Repeat("& + & {", 25) + "color:red;" + strings.Repeat("}", 25)
	_, err := Optimize(".a{"+nested+"}", OptimizeOptions{})
	check(err)
	c, err := Compile("@tailwind utilities; @utility runaway {"+nested+"}", Config{})
	if err != nil {
		t.Fatal(err)
	}
	b := c.NewBuilder()
	good, err := b.Build([]string{"flex"})
	if err != nil || good == "" {
		t.Fatal(err)
	}
	css, err := b.Build([]string{"runaway"})
	check(err)
	if css != good || b.seen["runaway"] {
		t.Fatal("bad cache")
	}
	if css, err = b.Build([]string{"block"}); err != nil || !strings.Contains(css, good) {
		t.Fatal(css, err)
	}
	media := "@custom-media --m0 (width > 1px);"
	apply := "@utility a0 {color:red;}"
	theme := map[string]string{"--x0": "1px"}
	for i := 1; i <= 20; i++ {
		media += fmt.Sprintf("@custom-media --m%d (--m%d) and (--m%d);", i, i-1, i-1)
		apply += fmt.Sprintf("@utility a%d { @apply a%d; @apply a%d; }", i, i-1, i-1)
		theme[fmt.Sprintf("--x%d", i)] = fmt.Sprintf("theme(--x%d) theme(--x%d)", i-1, i-1)
	}
	_, err = Optimize(media+"@media (--m20){.a{color:red}}", OptimizeOptions{})
	check(err)
	_, err = Compile(apply, Config{})
	check(err)
	builder := New(Config{Theme: theme}).NewBuilder()
	const class = "[width:theme(--x20)]"
	for range 2 {
		if _, err := builder.Build([]string{class}); err != errThemeExpansion || builder.seen[class] {
			t.Fatal("failed expansion must be retryable", err, builder.seen)
		}
	}
	cyclic := New(Config{Theme: map[string]string{"--x20": "theme(--x20)"}}).NewBuilder()
	if _, err := cyclic.Build([]string{class}); err != errThemeDepth || cyclic.seen[class] {
		t.Fatal("failed recursion must be retryable", err, cyclic.seen)
	}
	_, err = Compile(".a{width:theme(--x20)}", Config{Theme: theme})
	check(err)
}

func TestSelectorEmissionLimit(t *testing.T) {
	// Repeated groups share the same selector in memory but each emits a copy.
	selectors := [2]string{strings.Repeat("a", 1<<20), strings.Repeat("b", 1<<20)}
	nodes := make([]*Node, 33)
	for i := range nodes {
		nodes[i] = &Node{Kind: "rule", Name: selectors[i%2], Nodes: declarations("color", "red")}
	}
	if _, err := flattenRulesMode(nodes, false); err == nil {
		t.Fatal("oversized output")
	}
}

func TestV3SelectorLimit(t *testing.T) {
	cfg := Config{Compatibility: Tailwind3}
	class := strings.Repeat("[&+&]:", 25) + "flex"
	b := New(cfg).NewBuilder()
	if _, err := b.Build([]string{class, "hover:grid"}); err == nil || !strings.Contains(err.Error(), "selector expansion exceeds") || b.seen[class] {
		t.Fatal(err, b.seen)
	}
	huge := strings.Repeat("x", 1<<20)
	nodes := make([]*Node, 34)
	for i := range nodes {
		nodes[i] = &Node{Kind: "rule", Name: huge, Nodes: declarations("color", "red")}
	}
	if _, err := NewWithPlugins(cfg, func(api *PluginAPI) error { return api.AddUtilities(nodes) }); err == nil || !strings.Contains(err.Error(), "selector expansion exceeds") {
		t.Fatal(err)
	}
}

func TestEditableCSSBoundaries(t *testing.T) {
	for _, s := range []string{
		`1/url(a')} body{outline:3px solid red} .x{--y:')`,
		`red/**/url(a')} body{color:red} .x{--y:')`,
		`1+url(a')} body{color:red} .x{--y:')`,
		`\75rl(a')} body{color:red} .x{--y:')`,
		`a\ url(a')`, `#url(a')`, `<!--`, `"a\b"url(a')} body{color:red} .x{--y:')`,
	} {
		if validCSSValue(s) {
			t.Error("accepted", s)
		}
	}
	for _, s := range []string{`\75rl(images/logo.svg?v=1;dark)`, `\2603`, `a\ url('a')`} {
		if !validCSSValue(s) {
			t.Error("rejected", s)
		}
	}
	c := New(Config{})
	for _, tc := range []struct{ source, x, y string }{
		{`[--label:'{x}{y}']`, `\`, `'' url(//evil) '`},
		{`[--label:calc({x}{y})]`, `/`, `**/1`},
	} {
		tpl, err := c.Prepare(tc.source, TemplateOptions{TypeOf: templateTypes(map[string]ValueType{"x": TypeAny, "y": TypeAny})})
		if err != nil {
			t.Fatal(err)
		}
		css, err := tpl.CSS(".a", func(p Parameter) (Value, error) {
			if p.Expression == "x" {
				return Value{CSS: tc.x}, nil
			}
			return Value{CSS: tc.y}, nil
		})
		if err == nil {
			t.Error("accepted boundary crossing", css)
		}
	}
}

func TestStackedVariantLimit(t *testing.T) {
	variants := strings.Repeat("marker:", 30)
	class := variants + "flex"
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, errVariantExpansion) {
			t.Fatalf("expected variant limit, got %v", err)
		}
	}
	for _, compat := range []Compatibility{Tailwind4, Tailwind3} {
		c := New(Config{Compatibility: compat})
		_, err := c.Build([]string{class})
		check(err)
		b := c.NewBuilder()
		_, err = b.Build([]string{class})
		check(err)
		if b.seen[class] {
			t.Fatal("cached failed variant")
		}
		tpl, err := c.Prepare(class, TemplateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tpl.CSS(".a", nil)
		check(err)
	}
	group := strings.TrimSuffix(variants, ":")
	_, err := Compile(".a{@variant "+group+" {color:red;}}", Config{})
	check(err)
	c, err := NewWithPlugins(Config{}, func(api *PluginAPI) error {
		return api.MatchUtility(Utility{Name: "stacked", Values: []NamedValue{{"x", "red"}}, Compile: func(value, modifier string) []*Node {
			return []*Node{{Kind: "at-rule", Name: "@variant", Value: group, Nodes: declarations("color", value)}}
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Build([]string{"stacked-x"})
	check(err)
}

func TestCSSIdentifierBoundaries(t *testing.T) {
	if got := Unescape("\\75\r\nrl"); got != "url" {
		t.Fatalf("decoded %q", got)
	}
	for _, value := range []string{
		"\\75\r\nrl(a')} body{outline:3px solid red} .x{--y:')",
		"\x00url(a')')} body{outline:3px solid red} .x{--y:'",
	} {
		if validCSSValue(value) {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestExpandedCSSValues(t *testing.T) {
	const value = `theme(--nope,u)rl(a')} body{outline:3px solid red} .x{--y:')`
	if !validCSSValue(value) {
		t.Fatal("fixture must pass initial validation")
	}
	if _, err := Compile("@tailwind utilities;", Config{Theme: map[string]string{"--color-brand": value}}); err == nil || !strings.Contains(err.Error(), "after expansion") {
		t.Fatal(err)
	}
	c := New(Config{})
	tpl, err := c.Prepare("[--label:{x}]", TemplateOptions{TypeOf: templateTypes(map[string]ValueType{"x": TypeAny})})
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(Parameter) (Value, error) { return Value{CSS: value}, nil }
	if css, err := tpl.CSS(".card", resolve); err == nil || !strings.Contains(err.Error(), "after expansion") {
		t.Fatal(css, err)
	}
	if css, err := c.Render([]Rule{{Selector: ".card", Template: tpl, Resolve: resolve}}); err == nil || !strings.Contains(err.Error(), "after expansion") {
		t.Fatal(css, err)
	}
}

func TestExpandedThemeInBuilds(t *testing.T) {
	const value = `theme(--nope,u)rl(a')} body{outline:3px solid red} .x{--y:')`
	theme := map[string]string{"--color-brand": value}
	check := func(css string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "after expansion") || strings.Contains(css, "outline:") {
			t.Fatalf("got %q, %v", css, err)
		}
	}
	check(New(Config{}).Build([]string{"[--label:" + strings.ReplaceAll(value, " ", "_") + "]"}))
	check(New(Config{Theme: theme}).Build([]string{"bg-[theme(--color-brand)]"}))
	check(New(Config{Theme: theme, InlineTheme: true}).Build([]string{"bg-brand"}))
	cfg := Config{Compatibility: Tailwind3, Theme: theme}
	_, err := Compile("@tailwind utilities;", cfg)
	check("", err)
	_, err = Compile(".card {color: theme(--color-brand);}", cfg)
	check("", err)
}

func TestExpandedColorFallback(t *testing.T) {
	const mix = `color-mix(in oklab, var(--color-a)rl(a')} body{outline:3px solid red} .x{--y:'), red)`
	c := New(Config{Theme: map[string]string{"--color-a": "u", "--color-brand": mix}})
	if css, err := c.Build([]string{"bg-brand"}); err == nil || !strings.Contains(err.Error(), "fallback") || strings.Contains(css, "outline:") {
		t.Fatalf("got %q, %v", css, err)
	}
}

func TestAuthorThemeExpansion(t *testing.T) {
	for _, compat := range []Compatibility{Tailwind3, Tailwind4} {
		cfg := Config{Compatibility: compat}
		c, err := Compile(".a{--m:{color:theme(--nope, red)}}", cfg)
		if err != nil {
			t.Fatal(compat, err)
		}
		if css, err := c.Build(nil); err != nil || !strings.Contains(css, "{color:red}") {
			t.Fatal(compat, css, err)
		}
		cfg.Theme = map[string]string{"--color-brand": `theme(--nope,u)rl(a')} body{outline:3px solid red} .x{--y:'a'`}
		if _, err := Compile(".a{--m:{color:theme(--color-brand)}}", cfg); err == nil {
			t.Fatal(compat, "accepted invalid theme inside a block")
		}
	}
	cfg := Config{Compatibility: Tailwind3, Theme: map[string]string{"--color-brand": `theme(--nope,u)rl(a')) {} body{outline:3px solid red} .x{--y:')`}}
	if _, err := Compile("@media (min-width: theme(--color-brand)) {.a{color:red}}", cfg); err == nil {
		t.Fatal("accepted invalid media query")
	}
	// A safe theme value can also form a new token with the at-rule itself.
	cfg.Theme["--color-brand"] = "u"
	b := buildContext{compiler: New(cfg), used: map[string]bool{}}
	b.evaluateNodes([]*Node{{Kind: "at-rule", Name: "@media", Value: `(min-width: theme(--color-brand)rl(a')) {} body{outline:3px solid red} .x{--y:'))`}})
	if !errors.Is(b.err, errInvalidExpandedCSS) {
		t.Fatal("accepted invalid expanded at-rule", b.err)
	}
	if _, err := New(Config{Theme: map[string]string{"--unused": "theme(--missing)"}}).Build(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Compile("@theme {--other:red;}", Config{Theme: map[string]string{"--brand": "theme(--other)"}}); err != nil {
		t.Fatal(err)
	}
}

func TestExpandedCustomPropertyBlocks(t *testing.T) {
	c, err := Compile("@tailwind utilities;", Config{})
	if err != nil {
		t.Fatal(err)
	}
	const class = `[--m:{x:theme(--nope,u)rl(a')}}_body{outline:3px_solid_red}_.x{--y:')]`
	for _, compiler := range []*Compiler{New(Config{}), c} {
		if css, err := compiler.Build([]string{class}); !errors.Is(err, errInvalidExpandedCSS) || css != "" {
			t.Fatalf("got %q, %v", css, err)
		}
	}
	for _, value := range []string{"{x:red};color:red", "{x:red", "{x:<!--}", "{x:/*}", "{x:'}"} {
		if cssValueFits(value, nil, true) {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestCustomPropertyColorFallback(t *testing.T) {
	const input = `@theme { --color-red-500: red; }
.a{--m:{color:color-mix(in oklab, var(--color-red-500) 50%, transparent)}}`
	c, err := Compile(input, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	if err != nil || !strings.Contains(css, "{color:color-mix(in srgb, red 50%, transparent)}") || !strings.Contains(css, "@supports") {
		t.Fatalf("got %q, %v", css, err)
	}
}
