package rocketwind

import (
	"strings"
	"testing"
)

func TestV3TemplateImportantAndAliases(t *testing.T) {
	c := New(Config{Compatibility: Tailwind3, Aliases: map[string]Alias{"space": {Utility: "p"}}})
	child, err := c.Prepare("space-{size}", TemplateOptions{TypeOf: func(string) (ValueType, error) { return TypeLength, nil }})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := c.Prepare("!hover:{child} !space-2 focus:space-4!", TemplateOptions{TypeOf: func(string) (ValueType, error) { return TypeClasses, nil }})
	if err != nil {
		t.Fatal(err)
	}
	css, err := parent.CSS(".card", func(Parameter) (Value, error) {
		return Value{Classes: child, Resolve: func(Parameter) (Value, error) { return Value{CSS: "13px"}, nil }}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".card:hover", "padding: 13px !important;", "padding: 0.5rem !important;", ".card:focus", "padding: 1rem !important;"} {
		if !strings.Contains(css, want) {
			t.Fatalf("missing %q in %s", want, css)
		}
	}
	css, err = c.Build([]string{"!space-2", "-space-4"})
	if err != nil || !strings.Contains(css, "padding: 0.5rem !important;") {
		t.Fatalf("legacy alias: %s / %v", css, err)
	}
}

func TestV3ImportantRoundTrip(t *testing.T) {
	c := New(Config{Compatibility: Tailwind3})
	for _, class := range []string{"!flex", "hover:!flex"} {
		names := c.Canonicalize([]string{class}, CanonicalizeOptions{})
		css, err := c.Build(names)
		if err != nil || len(names) != 1 || names[0] != class || !strings.Contains(css, "display: flex !important;") {
			t.Fatalf("%s => %v: %s %v", class, names, css, err)
		}
	}
}

func TestV3TemplateChildOrder(t *testing.T) {
	c := New(Config{Compatibility: Tailwind3})
	for _, class := range []string{"*:first:flex", "first:*:flex", "[&:hover]:[&::before]:flex"} {
		want, err := c.Build([]string{class})
		if err != nil || want == "" {
			t.Fatal(class, err)
		}
		tpl, err := c.Prepare(class, TemplateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := tpl.CSS("."+Escape(class), nil)
		if err != nil || got != want {
			t.Fatalf("%s: %v\ngot %s\nwant %s", class, err, got, want)
		}
	}
}

func TestV3TemplateSelectorList(t *testing.T) {
	c, err := Compile("@tailwind utilities; @layer utilities { .a, .b { color: red; } }", Config{Compatibility: Tailwind3})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := c.Prepare("hover:a", TemplateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := tpl.CSS(".card", nil)
	if err != nil || !strings.Contains(css, ".card:hover") || strings.Contains(css, ".b") {
		t.Fatal(css, err)
	}
}
