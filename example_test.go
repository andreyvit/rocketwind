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
