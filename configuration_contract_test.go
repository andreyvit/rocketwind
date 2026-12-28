package rocketwind

import (
	"errors"
	"strings"
	"testing"
)

func TestConfiguredVariantWithoutStylesheet(t *testing.T) {
	c := New(Config{Variants: []Variant{{Name: "when", Values: []NamedValue{{"open", "open"}}, Match: func(value, modifier string) string { return "&[data-state=" + value + "]" }}}})
	css, err := c.Build([]string{"when-open:flex"})
	if err != nil || !strings.Contains(css, "[data-state=open]") || !strings.Contains(css, "display: flex") {
		t.Fatalf("%v\n%s", err, css)
	}
}

func TestModuleConfigurationContracts(t *testing.T) {
	called := false
	c, err := Compile(`@theme {--color-brand:blue;} @config "config"; @tailwind utilities;`, Config{LoadModule: func(id, base, kind string) (Module, error) {
		if id != "config" || kind != "config" {
			t.Fatalf("load %q (%s)", id, kind)
		}
		return Module{Theme: map[string]string{"--color-brand": "red"}, Plugin: func(api *PluginAPI) error {
			called = true
			api.AddUtility("registered", declarations("color", "green"))
			plugins := api.ConfigValue("plugins").([]any)
			// Plugin metadata includes the standard dark-mode registration.
			handler := configObject(plugins[len(plugins)-1]).Get("handler").(Plugin)
			return handler(api)
		}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"registered", "bg-brand", "dark:flex"})
	if err != nil || !called || !strings.Contains(css, "--color-brand: blue") || !strings.Contains(css, "color: green") || !strings.Contains(css, "prefers-color-scheme: dark") {
		t.Fatalf("%v\n%s", err, css)
	}
	boom := errors.New("invalid plugin option")
	_, err = Compile(`@plugin "configured" { option: bad; }`, Config{LoadModule: func(id, base, kind string) (Module, error) {
		return Module{Configure: func(options map[string]any) (Plugin, error) {
			if options["option"] != "bad" {
				t.Fatal(options)
			}
			return nil, boom
		}}, nil
	}})
	if !errors.Is(err, boom) {
		t.Fatalf("lost option error: %v", err)
	}
}

func TestPluginCannotHideThemeCycle(t *testing.T) {
	plugin := func(api *PluginAPI) error {
		// A plugin may ignore its configuration callback's return value. The
		// compiler must still reject the unresolved configuration at the end.
		_ = Legacy(ConfigObject{{"theme", ConfigObject{{"recursive", ThemeFunc(func(theme ThemeResolver) any { return theme("recursive") })}}}})(api)
		return nil
	}
	_, err := NewWithPlugins(Config{}, plugin)
	if err == nil || !strings.Contains(err.Error(), "Circular theme configuration") {
		t.Fatal(err)
	}
	_, err = Compile(`@plugin "cycle";`, Config{Plugins: map[string]Plugin{"cycle": plugin}})
	if err == nil || !strings.Contains(err.Error(), "Circular theme configuration") {
		t.Fatal(err)
	}
}

func TestStylesheetThemeUnwrapsNamespaceDefaults(t *testing.T) {
	c, err := Compile(`@config "settings"; .card { max-width: theme("measure"); box-shadow: theme("boxShadow"); }`, Config{
		LoadModule: func(_, _, _ string) (Module, error) {
			return Module{Legacy: ConfigObject{{"theme", ConfigObject{
				{"measure", "60ch"},
				{"boxShadow", ConfigObject{{"DEFAULT", "0 1px 2px #0003"}, {"large", "0 2px 4px #0003"}}},
			}}}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	want := ".card {\n  max-width: 60ch;\n  box-shadow: 0 1px 2px #0003;\n}\n"
	if err != nil || css != want {
		t.Fatalf("%v\n%s", err, css)
	}
	if value := configObject(c.themeLookup("boxShadow")).Get("DEFAULT"); value != "0 1px 2px #0003" {
		t.Fatalf("plugin namespace lost its object shape: %#v", value)
	}
}

func TestCSSThemeTuplesThroughPluginAPI(t *testing.T) {
	_, err := NewWithPlugins(Config{NoDefaultTheme: true, Theme: map[string]string{
		"--text-caption": "1rem", "--text-caption--line-height": "1.4", "--text-caption--letter-spacing": ".1em",
		"--text-missing--line-height": "2", "--text-blank": "",
	}}, func(api *PluginAPI) error {
		if value := api.ThemeValue("", "fallback"); value != "fallback" {
			t.Fatalf("empty lookup: %#v", value)
		}
		values := configObject(api.ThemeValue("fontSize"))
		caption := values.Get("caption").([]any)
		if caption[0] != "1rem" || configObject(caption[1]).Get("lineHeight") != "1.4" || configObject(caption[1]).Get("letterSpacing") != ".1em" {
			t.Fatalf("caption: %#v", caption)
		}
		if values.Get("missing") != nil || values.Get("blank") != nil {
			t.Fatalf("incomplete tokens: %#v", values)
		}
		caption[0] = "changed"
		if api.ThemeValue("fontSize.caption").([]any)[0] != "1rem" {
			t.Fatal("lookup leaked mutable state")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPluginVariantCompatibility(t *testing.T) {
	c, err := NewWithPlugins(Config{}, func(api *PluginAPI) error {
		if err := api.AddVariantFormats("ignored", ":merge(.parent) &"); err != nil {
			return err
		}
		if err := api.AddVariantFormats("empty"); err != nil {
			return err
		}
		return api.AddVariantFormats("active", "", "&:active")
	})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"ignored:flex", "empty:flex", "active:flex"})
	if err != nil || !strings.Contains(css, ":active") || strings.Contains(css, "ignored") || strings.Contains(css, "empty") {
		t.Fatalf("%v\n%s", err, css)
	}
}

func TestThemeFunctionCycle(t *testing.T) {
	_, err := Compile(`@theme { --color-loop:theme(--color-loop); } .a { color:theme(--color-loop); }`, Config{})
	if err == nil || !strings.Contains(err.Error(), "Circular theme function reference") {
		t.Fatalf("cycle: %v", err)
	}
}

func TestThemeOrderAfterReset(t *testing.T) {
	c, err := Compile(`
		@theme static {
			--font-sans: old;
			--font-weight-bold: 600;
			--color-black: black;
			--spacing: 1rem;
			--font-serif: old;
		}
		@theme static {
			--font-*: initial;
			--color-black: initial;
			--font-serif: serif;
			--font-sans: sans-serif;
			--color-black: #111;
			--font-weight-bold: 700;
		}
	`, Config{From: "app.css"})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	want := `:root, :host {
  --font-weight-bold: 700;
  --spacing: 1rem;
  --font-serif: serif;
  --font-sans: sans-serif;
  --color-black: #111;
}
`
	if err != nil || css != want {
		t.Fatalf("%v\ngot %q, want %q", err, css, want)
	}
}

func TestThemeResetWithoutRedefinition(t *testing.T) {
	c, err := Compile(`@theme static { --color-a: red; --color-a: initial; }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	if err != nil || css != "" || strings.Contains(css, "--color-a") {
		t.Fatalf("static reset: %v\n%s", err, css)
	}

	c, err = Compile(`@theme { --color-a: red; --color-a: initial; } .a { color: var(--color-a); }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err = c.Build(nil)
	if err != nil || strings.Contains(css, "--color-a:") || !strings.Contains(css, "color: var(--color-a)") {
		t.Fatalf("referenced reset: %v\n%s", err, css)
	}
}

func TestBareNamespaceWildcardReset(t *testing.T) {
	c, err := Compile(`@theme { --spacing: 0.25rem; --spacing-*: initial; } @tailwind utilities;`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"p-4"})
	if err != nil || strings.Contains(css, ".p-4") || strings.Contains(css, "padding") {
		t.Fatalf("spacing reset: %v\n%s", err, css)
	}

	c, err = Compile(`@theme { --shadow: 0 1px #000; --shadow-*: initial; } @tailwind utilities;`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err = c.Build([]string{"shadow"})
	if err != nil || strings.Contains(css, ".shadow") {
		t.Fatalf("shadow reset: %v\n%s", err, css)
	}
}

func TestWildcardResetRawPrefixMatching(t *testing.T) {
	c, err := Compile(`@theme static { --color-red: red; --colorway: pink; --font-weight-bold: 700; --font-weighty: 1; --color-*: initial; }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	if err != nil || strings.Contains(css, "--color-red") || strings.Contains(css, "--colorway") || !strings.Contains(css, "--font-weight-bold: 700") || !strings.Contains(css, "--font-weighty: 1") {
		t.Fatalf("color prefix: %v\n%s", err, css)
	}

	c, err = Compile(`@theme static { --font-sans: sans-serif; --font-weight-bold: 700; --font-weighty: 1; --font-*: initial; }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err = c.Build(nil)
	if err != nil || strings.Contains(css, "--font-sans") || !strings.Contains(css, "--font-weight-bold: 700") || !strings.Contains(css, "--font-weighty: 1") {
		t.Fatalf("font prefix: %v\n%s", err, css)
	}

	c, err = Compile(`@theme static { --color-red: red; --spacing: 1rem; --font-sans: sans-serif; --*: initial; }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err = c.Build(nil)
	if err != nil || css != "" {
		t.Fatalf("star reset: %v\n%s", err, css)
	}
}

func TestRepeatedThemeResetAndRedefinition(t *testing.T) {
	c, err := Compile(`@theme static { --fn: theme; --x: blue; --a: theme(--x); --a: initial; --x: green; --a: theme(--x); --a: initial; --x: red; --a: theme(--fn)(--x); }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	want := `:root, :host {
  --fn: theme;
  --x: red;
  --a: theme(--x);
}
`
	if err != nil || css != want {
		t.Fatalf("%v\ngot %q, want %q", err, css, want)
	}
}

func TestThemeOverwriteEvaluatesOnce(t *testing.T) {
	c, err := Compile(`@theme static { --fn: theme; --x: red; --a: old; --a: theme(--fn)(--x); }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	if err != nil || !strings.Contains(css, "--a: theme(--x);") || strings.Contains(css, "--a: red;") || strings.Contains(css, "--a: old;") {
		t.Fatalf("%v\n%s", err, css)
	}
}

func TestStandaloneAnimations(t *testing.T) {
	p, err := NewWithPlugins(Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Compiler{New(Config{}), p} {
		for _, name := range []string{"spin", "ping", "pulse", "bounce"} {
			css, err := c.Build([]string{"animate-" + name})
			if err != nil || strings.Count(css, "@keyframes ") != 1 || !strings.Contains(css, "@keyframes "+name) {
				t.Fatal(css, err)
			}
		}
	}
	if len(New(Config{NoDefaultTheme: true}).keyframes) != 0 {
		t.Fatal("unexpected keyframes")
	}
}

func TestCompiledConfigTheme(t *testing.T) {
	for _, input := range []string{`@import "tailwindcss";`, `@tailwind utilities;`, `@charset "UTF-8"; @tailwind utilities;`, `@theme {--color-z: green;} @tailwind utilities;`} {
		c, err := Compile(input, Config{Theme: map[string]string{"--color-brand": "red", "--color-red-500": "blue"}})
		if err != nil {
			t.Fatal(err)
		}
		classes := []string{"bg-brand", "text-red-500"}
		if strings.Contains(input, "--color-z") {
			classes = append(classes, "border-z")
		}
		tmpl, err := c.Prepare(strings.Join(classes, " "), TemplateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		check := func(css string, err error) {
			if err != nil || !strings.Contains(css, ":root, :host") || strings.Count(css, "--color-brand: red") != 1 || strings.Count(css, "--color-red-500: blue") != 1 || strings.Index(css, "--color-z: green") > strings.Index(css, "--color-brand: red") {
				t.Fatal(input, css, err)
			}
		}
		check(c.Build(classes))
		check(c.NewBuilder().Build(classes))
		check(tmpl.CSS(".card", nil))
	}
}

func TestCompiledThemeAfterImports(t *testing.T) {
	c, err := Compile(`@layer base, utilities; @import url("base.css"); @tailwind utilities;`, Config{Theme: map[string]string{"--color-brand": "red"}})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"bg-brand"})
	_, after, ok := strings.Cut(css, `@import url("base.css");`)
	if err != nil || !ok || !strings.Contains(after, ":root, :host {\n  --color-brand: red;\n}") {
		t.Fatal(css, err)
	}
}

func TestThemeHeaderOrder(t *testing.T) {
	const input = `@CHARSET "UTF-8"; @LAYER base, utilities; @IMPORT url("base.css"); @namespace svg url("http://www.w3.org/2000/svg"); @tailwind utilities;`
	c, err := Compile(input, Config{Theme: map[string]string{"--color-brand": "red"}})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"bg-brand"})
	_, after, ok := strings.Cut(css, `@namespace svg url("http://www.w3.org/2000/svg");`)
	if err != nil || !ok || !strings.Contains(after, ":root, :host") || !strings.Contains(css, `@IMPORT url("base.css");`) {
		t.Fatal(css, err)
	}
}

func TestDirectiveWhitespaceAndThemeComments(t *testing.T) {
	c, err := Compile("@import \"tailwindcss\" source(none)\timportant;", Config{Theme: map[string]string{"--color-brand": "red /* previously theme(--missing) */"}})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"bg-brand"})
	if err != nil || c.Root() == nil || !c.Root().Disabled || !strings.Contains(css, "!important") || !strings.Contains(css, "red /* previously theme(--missing) */") {
		t.Fatal(css, err)
	}
	c, err = Compile("@tailwind utilities\tsource(\"my pages\");", Config{})
	if err != nil || c.Root() == nil || c.Root().Pattern != "my pages" {
		t.Fatal(c, err)
	}
}

func TestEscapedCRLFMapping(t *testing.T) {
	const input = ".a{content:'a\\\r\nb';color:red}"
	css, m, err := OptimizeWithSourceMap(input, OptimizeOptions{}, nil)
	if err != nil || !strings.Contains(css, "color: red") {
		t.Fatal(css, err)
	}
	points, err := m.decode()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range points {
		if p.Original != nil && p.Original.Line == 2 && p.Original.Column == 3 {
			return
		}
	}
	t.Fatal(css, m.Mappings)
}
