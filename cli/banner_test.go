package cli

import (
	"testing"

	"github.com/andreyvit/rocketwind"
)

func TestBannerPreservesSourceMapsAndCachesOutput(t *testing.T) {
	var cache bannerCache
	input := ".flex {\n  display: flex;\n}\n"
	source := &rocketwind.SourceMap{Version: 3, Mappings: "AAAA;EAAA"}
	css, mapped := cache.run(rocketwind.Tailwind4Banner, input, source)
	if css != rocketwind.Tailwind4Banner+input || mapped == source || mapped.Mappings != ";AAAA;EAAA" || source.Mappings != "AAAA;EAAA" {
		t.Fatal(css, mapped, source)
	}
	if allocations := testing.AllocsPerRun(100, func() { _, _ = cache.run(rocketwind.Tailwind4Banner, input, source) }); allocations != 0 {
		t.Fatalf("unchanged output: %g allocations", allocations)
	}
	if plain, unchanged := cache.run("", input, source); plain != input || unchanged != source {
		t.Fatal(plain, unchanged)
	}
	_, again := cache.run(rocketwind.Tailwind4Banner, input, source)
	if again != mapped {
		t.Fatal("unchanged map was copied")
	}
	css, mapped = cache.run(rocketwind.Tailwind4Banner, input, nil)
	if css != rocketwind.Tailwind4Banner+input || mapped != nil {
		t.Fatal(css, mapped)
	}
	css, mapped = cache.run(rocketwind.Tailwind4Banner, "", nil)
	if css != rocketwind.Tailwind4Banner || mapped != nil {
		t.Fatal(css, mapped)
	}
}
