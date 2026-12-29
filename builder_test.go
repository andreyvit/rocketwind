package rocketwind

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestSortClasses(t *testing.T) {
	c := New(Config{})
	input := []string{"hover:p-4", "unknown-10", "p-4", "flex", "unknown-2", "flex"}
	before := slices.Clone(input)
	got, err := c.SortClasses(input)
	if err != nil || !slices.Equal(got, []string{"unknown-2", "unknown-10", "flex", "flex", "p-4", "hover:p-4"}) {
		t.Fatal(got, err)
	}
	if !slices.Equal(input, before) {
		t.Fatal("input changed")
	}
	failure := errors.New("plugin failed")
	c, err = NewWithPlugins(Config{NoDefaultTheme: true}, func(api *PluginAPI) error {
		return api.MatchUtility(Utility{Name: "broken", Values: []NamedValue{{"x", "x"}}, CompileWithError: func(string, string) ([]*Node, error) { return nil, failure }})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SortClasses([]string{"broken-x"}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

func TestIncrementalBuilder(t *testing.T) {
	c := New(Config{})
	builder := c.NewBuilder()
	first, err := builder.Build([]string{"flex"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := builder.Build(nil)
	if err != nil || again != first {
		t.Fatalf("empty update: %s %v", again, err)
	}
	both, err := builder.Build([]string{"grid", "flex"})
	if err != nil || !strings.Contains(both, ".grid {") || !strings.Contains(both, ".flex {") {
		t.Fatalf("addition: %s %v", both, err)
	}
	want, err := c.Build([]string{"grid", "flex"})
	if err != nil || both != want {
		t.Fatal("incremental and full output differ")
	}
	invalid, err := builder.Build([]string{"not-a-utility"})
	if err != nil || invalid != both {
		t.Fatal("invalid candidate changed CSS")
	}
	grid, err := c.Build([]string{"grid"})
	if err != nil || strings.Contains(grid, ".flex {") {
		t.Fatal("stateless build leaked candidates")
	}
	builder.Reset()
	afterReset, err := builder.Build([]string{"grid"})
	if err != nil || afterReset != grid {
		t.Fatal("reset leaked candidates")
	}
	allocs := testing.AllocsPerRun(100, func() {
		css, err := builder.Build([]string{"grid", "grid"})
		if err != nil || css != grid {
			t.Fatal("cache changed CSS")
		}
	})
	if allocs != 0 {
		t.Fatalf("unchanged build allocated %g times", allocs)
	}
}

func TestIncrementalBuildOrderAndIndependence(t *testing.T) {
	c := New(Config{})
	classes := benchmarkCandidates()
	want, err := c.Build(classes)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(reverse bool) {
			defer wg.Done()
			builder := c.NewBuilder()
			ordered := slices.Clone(classes)
			if reverse {
				slices.Reverse(ordered)
			}
			var css string
			for begin := 0; begin < len(ordered); begin += 37 {
				var err error
				css, err = builder.Build(ordered[begin:min(begin+37, len(ordered))])
				if err != nil {
					t.Error(err)
					return
				}
			}
			if css != want {
				t.Error("batch/order dependent CSS")
			}
		}(i%2 == 0)
	}
	wg.Wait()
}

func TestIncrementalSourcesAndStaticStylesheet(t *testing.T) {
	c, err := Compile(`@source inline("flex"); @source not inline("grid"); @tailwind utilities;`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	builder := c.NewBuilder()
	css, err := builder.Build([]string{"grid"})
	if err != nil || !strings.Contains(css, ".flex {") || strings.Contains(css, ".grid {") {
		t.Fatalf("%s %v", css, err)
	}
	builder.Reset()
	fresh, err := builder.Build(nil)
	if err != nil || fresh != css {
		t.Fatal("reset lost inline sources")
	}
	static, err := Compile(`.card {display:block}`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	builder = static.NewBuilder()
	css, err = builder.Build([]string{"flex"})
	if err != nil || css != ".card {display:block}" {
		t.Fatalf("%s %v", css, err)
	}
	if again, err := builder.Build([]string{"grid"}); err != nil || again != css {
		t.Fatal("static stylesheet changed")
	}
}

func TestClassOrder(t *testing.T) {
	c, err := Compile(`@utility flex {color: red;} @tailwind utilities;`, Config{ExistingClasses: ClassSet{"flex": {}}})
	if err != nil {
		t.Fatal(err)
	}
	got := c.ClassOrder([]string{"unknown", "flex", "grid", "flex", "unknown"})
	if !slices.Equal(got, []int{-1, 0, 1, 0, -1}) {
		t.Fatal(got)
	}
}

func TestUpstreamClassOrder(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream/sort.test.ts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Test, Kind string
		Args       []json.RawMessage
		Result     [][]json.RawMessage
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 14 {
		t.Fatalf("got %d class order calls, want 14", len(cases))
	}
	for _, tt := range cases {
		var css string
		var classes []string
		if err := json.Unmarshal(tt.Args[0], &css); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(tt.Args[2], &classes); err != nil {
			t.Fatal(err)
		}
		c, err := Compile(css, Config{})
		if err != nil {
			t.Fatal(err)
		}
		order := c.ClassOrder(classes)
		for i, pair := range tt.Result {
			var expected *int
			if err := json.Unmarshal(pair[1], &expected); err != nil {
				t.Fatal(err)
			}
			want := -1
			if expected != nil {
				want = *expected
			}
			if order[i] != want {
				t.Errorf("%s: %s order %d, want %d", tt.Test, classes[i], order[i], want)
			}
		}
	}
}

func TestKnownCandidates(t *testing.T) {
	c, err := Compile(`@import "tailwindcss"; @source inline("grid unknown-inline"); @source not inline("block");`, Config{ExistingClasses: ClassSet{"hidden": {}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.KnownCandidates([]string{"p-4", "flex", "unknown", "hidden", "block", "flex", ""})
	if err != nil || !slices.Equal(got, []string{"flex", "grid", "p-4"}) {
		t.Fatal(got, err)
	}

	failure := errors.New("plugin failed")
	c, err = NewWithPlugins(Config{}, func(api *PluginAPI) error {
		return api.MatchUtility(Utility{Name: "boom", Values: []NamedValue{{"x", "x"}}, CompileWithError: func(string, string) ([]*Node, error) { return nil, failure }})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.KnownCandidates([]string{"flex", "boom-x", "p-4"}); got != nil || !errors.Is(err, failure) {
		t.Fatal(got, err)
	}
}

func TestCompilerBanner(t *testing.T) {
	if Tailwind4Banner != "/*! tailwindcss v4.3.5 | MIT License | https://tailwindcss.com */\n" ||
		Tailwind3Banner != "/*\n! tailwindcss v3.4.17 | MIT License | https://tailwindcss.com\n*/\n" {
		t.Fatal(Tailwind4Banner, Tailwind3Banner)
	}
	if got := New(Config{}).Banner(); got != Tailwind4Banner {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		input  string
		config Config
		want   string
	}{
		{`@import "tailwindcss";`, Config{}, Tailwind4Banner},
		{`.a { color: red }`, Config{}, ""},
		{`@tailwind base;`, Config{Compatibility: Tailwind3}, ""},
		{`@tailwind utilities;`, Config{Compatibility: Tailwind3}, ""},
	} {
		c, err := Compile(tc.input, tc.config)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.Banner(); got != tc.want {
			t.Errorf("%s: %q", tc.input, got)
		}
	}
}

func TestIncrementalSingleCandidateVariantOrder(t *testing.T) {
	c := New(Config{})
	builder := c.NewBuilder()
	// Each addition must retain its variant order for later merges.
	classes := []string{"lg:flex", "focus:flex", "sm:hover:flex", "hover:flex", "sm:flex", "flex"}
	for i, class := range classes {
		got, err := builder.Build([]string{class})
		if err != nil {
			t.Fatal(err)
		}
		want, err := c.Build(classes[:i+1])
		if err != nil || got != want {
			t.Fatalf("after adding %s: got %s, want %s (%v)", class, got, want, err)
		}
	}
}
