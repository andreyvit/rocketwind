package rocketwind_test

import (
	"fmt"
	"testing/fstest"

	"github.com/andreyvit/rocketwind"
)

func ExampleNew() {
	c := rocketwind.New(rocketwind.Config{})
	css, err := c.Build([]string{"flex"})
	if err != nil {
		panic(err)
	}
	fmt.Print(css)
	// Output:
	// .flex {
	//   display: flex;
	// }
}

func ExampleCompile() {
	c, err := rocketwind.Compile(`@theme inline { --color-brand: red; } @tailwind utilities;`, rocketwind.Config{})
	if err != nil {
		panic(err)
	}
	css, err := c.Build([]string{"text-brand"})
	if err != nil {
		panic(err)
	}
	fmt.Print(css)
	// Output:
	// .text-brand {
	//   color: red;
	// }
}

func ExampleCompiler_KnownCandidates() {
	c := rocketwind.New(rocketwind.Config{})
	names, err := c.KnownCandidates([]string{"grid", "my-card", "flex", "grid"})
	if err != nil {
		panic(err)
	}
	fmt.Println(names)
	// Output: [flex grid]
}

func ExampleFilesystem_Scan() {
	files := rocketwind.Filesystem{FS: fstest.MapFS{
		"views/index.html": {Data: []byte(`<div class="flex gap-2"></div>`)},
	}}
	c := rocketwind.New(rocketwind.Config{})
	candidates, err := files.Scan(c, "views")
	if err != nil {
		panic(err)
	}
	names, err := c.KnownCandidates(candidates)
	if err != nil {
		panic(err)
	}
	fmt.Println(names)
	// Output: [flex gap-2]
}

func ExampleOptimize() {
	css, err := rocketwind.Optimize(`.card{display:flex;&:hover{opacity:.8}}`, rocketwind.OptimizeOptions{})
	if err != nil {
		panic(err)
	}
	fmt.Print(css)
	// Output:
	// .card {
	//   display: flex;
	// }
	//
	// .card:hover {
	//   opacity: .8;
	// }
}

func ExampleCompiler_Prepare() {
	c := rocketwind.New(rocketwind.Config{})
	card, err := c.Prepare("flex gap-{gap}", rocketwind.TemplateOptions{
		TypeOf: func(name string) (rocketwind.ValueType, error) {
			return rocketwind.TypeLength, nil
		},
	})
	if err != nil {
		panic(err)
	}
	resolve := func(gap string) rocketwind.ResolveFunc {
		return func(p rocketwind.Parameter) (rocketwind.Value, error) {
			return rocketwind.Value{CSS: gap}, nil
		}
	}
	css, err := c.Render([]rocketwind.Rule{
		{Selector: ".card-sm", Template: card, Resolve: resolve("0.5rem")},
		{Selector: ".card-lg", Template: card, Resolve: resolve("1rem")},
	})
	if err != nil {
		panic(err)
	}
	fmt.Print(css)
	// Output:
	// .card-sm {
	//   display: flex;
	//   gap: 0.5rem;
	// }
	// .card-lg {
	//   display: flex;
	//   gap: 1rem;
	// }
}

func ExampleNewWithPlugins() {
	pill := func(api *rocketwind.PluginAPI) error {
		nodes, err := rocketwind.ParseCSS(`.pill { display: inline-flex; border-radius: 9999px; }`, "")
		if err != nil {
			return err
		}
		return api.AddUtilities(nodes)
	}
	c, err := rocketwind.NewWithPlugins(rocketwind.Config{}, pill)
	if err != nil {
		panic(err)
	}
	css, err := c.Build([]string{"pill"})
	if err != nil {
		panic(err)
	}
	fmt.Print(css)
	// Output:
	// .pill {
	//   display: inline-flex;
	//   border-radius: 9999px;
	// }
}
