package rocketwind

import (
	"strings"
	"testing"
)

func TestColorMixFallback(t *testing.T) {
	b := buildContext{compiler: New(Config{Theme: map[string]string{"--color-red-500": "red"}})}
	for _, tt := range []struct{ args, want string }{
		{" in oklab, currentcolor 50%, transparent", "currentcolor"},
		{" in oklab, var(--color-red-500), transparent", "color-mix( in srgb, red, transparent)"},
		{"in/**/oklab, var(--color-red-500), transparent", "color-mix(in srgb, red, transparent)"},
		{"IN oklab, currentcolor 50%, transparent", "currentcolor"},
		{"in\foklab, currentcolor 50%, transparent", "currentcolor"},
		{"\r \tin\nlch, currentcolor, blue", "currentcolor"},
		{"/* a */in/* b,\nc */oklab, currentcolor, blue", "currentcolor"},
		{"color-mix(in oklab, currentcolor 50%, transparent), blue", "color-mix(currentcolor, blue)"},
		{"in, red, blue", ""},
		{", in oklab, red, blue", ""},
		{"indigo 50%, blue", ""},
		{"inside oklab, currentcolor, blue", ""},
		{"in, currentcolor, blue", ""},
		{", in oklab, currentcolor, blue", ""},
		{"/* unclosed in oklab, currentcolor 50%, transparent", ""},
		{"currentcolor 50%, transparent", ""},
		{"var(--unknown), red", ""},
		{"var(--color-red-500) 50%, transparent", ""},
	} {
		input := "color-mix(" + tt.args + ")"
		got, required := b.colorFallback(input)
		if required != (tt.want != "") || required && got != tt.want || !required && got != input {
			t.Errorf("%q: got %q, required=%v, want fallback %q", input, got, required, tt.want)
		}
	}
	const siblings = "color-mix(in oklab, var(--color-red-500) 50%, transparent) color-mix(in )"
	if got, ok := b.colorFallback(siblings); !ok || got != "color-mix(in srgb, red 50%, transparent) color-mix(in )" {
		t.Fatal(got, ok)
	}
}

func TestColorMixDeclarations(t *testing.T) {
	css, err := New(Config{}).Build([]string{"bg-[color-mix(var(--color-red-500))]"})
	if err != nil || !strings.Contains(css, "background-color: color-mix(var(--color-red-500));") || strings.Contains(css, "@supports") {
		t.Fatal(css, err)
	}
	for _, comment := range []string{"/* tint */", "/* tint, blue */"} {
		original := "--tint: color-mix(" + comment + " in oklab, currentcolor 50%, transparent);"
		c, err := Compile("@tailwind utilities; .foo { "+original+" }", Config{})
		if err != nil {
			t.Fatal(err)
		}
		css, err := c.Build(nil)
		if err != nil || !strings.Contains(css, "--tint: currentcolor;\n  @supports (color: color-mix(in lab, red, red)) {\n    "+original) {
			t.Fatal(css, err)
		}
	}
}

func TestColorMixThemeComments(t *testing.T) {
	c, err := Compile(`@theme { --color-ink: currentcolor /* ink */; }
 .a { color: color-mix(in oklab, color-mix(in oklab, var(--color-ink) 50%, transparent) 50%, transparent); }`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build(nil)
	if err != nil || !strings.Contains(css, "color: color-mix(in srgb, currentcolor 50%, transparent);") {
		t.Fatal(css, err)
	}
}

func TestColorMixExpansionLimits(t *testing.T) {
	for _, second := range []string{"transparent", "var(--color-loop)"} {
		c, err := Compile(`@theme { --color-loop: color-mix(/* x */ in oklab, var(--color-loop) 50%, `+second+`); }
 .a { color: color-mix(in oklab, color-mix(in oklab, var(--color-loop) 50%, transparent) 50%, transparent); }`, Config{})
		if err != nil {
			t.Fatal(err)
		}
		for _, build := range []func([]string) (string, error){c.Build, c.NewBuilder().Build} {
			if css, err := build(nil); err != errThemeExpansion || css != "" {
				t.Fatalf("second color %q: got %q, %v", second, css, err)
			}
		}
	}
	b := buildContext{compiler: New(Config{}), expansion: maxExpansion - 256}
	b.colorFallback("color-mix(/* x */ in oklab, red, blue)")
	if b.err != errThemeExpansion {
		t.Fatal(b.err)
	}
}
