package rocketwind

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestScanEmbeddedFrontendAssets(t *testing.T) {
	for _, compat := range []Compatibility{Tailwind3, Tailwind4} {
		scanner := NewScanner(nil, ScannerOptions{Compatibility: compat})
		views := fstest.MapFS{
			"views/page.html":               {Data: []byte(`<div class="flex w-[179px]"></div>`)},
			"views/ignored.css":             {Data: []byte("z-[712]")},
			"node_modules/vendor/card.html": {Data: []byte("z-[713]")},
			"image.png":                     {Data: []byte("z-[714]")},
		}
		scripts := fstest.MapFS{"components/card.js": {Data: []byte(`element.classList.add('grid-cols-3')`)}}
		names, err := scanner.ScanFS(views, scripts)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"flex", "w-[179px]", "grid-cols-3"} {
			if !slices.Contains(names, name) {
				t.Fatal(name, names)
			}
		}
		for _, name := range names {
			if strings.HasPrefix(name, "z-[71") {
				t.Fatal("scanned excluded file", name)
			}
		}
		views["views/new.html"] = &fstest.MapFile{Data: []byte(`<aside class="p-9"></aside>`)}
		again, err := scanner.ScanFS(views)
		if err != nil || !slices.Contains(again, "p-9") || !slices.Contains(again, "grid-cols-3") {
			t.Fatal(again, err)
		}
	}
}

type unreadableScanFS struct{ fs.FS }

func (f unreadableScanFS) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

func TestScanFSReportsInputErrors(t *testing.T) {
	scanner := NewScanner(nil)
	for _, files := range []fs.FS{
		unreadableScanFS{fstest.MapFS{"page.html": {Data: []byte("flex")}}},
		failingScanRoot{},
	} {
		if _, err := scanner.ScanFS(files); !errors.Is(err, fs.ErrPermission) {
			t.Fatal(err)
		}
	}
}

type failingScanRoot struct{}

func (failingScanRoot) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func TestLargeScanMatchesSequentialExtraction(t *testing.T) {
	for _, procs := range []int{1, 4} {
		before := runtime.GOMAXPROCS(procs)
		for _, compat := range []Compatibility{Tailwind3, Tailwind4} {
			files := fstest.MapFS{}
			var contents []Content
			for i := range 1500 {
				text := fmt.Sprintf(`<article class="flex hover:bg-red-500 w-[%dpx]"><p class="sm:prose">こんにちは</p></article>`, i)
				files[fmt.Sprintf("views/%04d.html", i)] = &fstest.MapFile{Data: []byte(text)}
				contents = append(contents, Content{Text: text, Extension: "html"})
			}
			s := NewScanner(nil, ScannerOptions{Compatibility: compat})
			want := NewScanner(nil, ScannerOptions{Compatibility: compat}).ScanContent(contents)
			got, err := s.ScanFS(files)
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("GOMAXPROCS=%d, compatibility=%d: %d != %d candidates, %v", procs, compat, len(got), len(want), err)
			}
			if got, err := s.ScanFS(files); err != nil || !slices.Equal(got, want) {
				t.Fatal("repeated scan", err)
			}
			if _, err := s.ScanFS(files, failingScanRoot{}); !errors.Is(err, fs.ErrPermission) {
				t.Fatal("partial scan", err)
			}
			if got := s.ScanContent([]Content{{Text: "z-[12345]"}}); !slices.Contains(got, "z-[12345]") {
				t.Fatal("incremental scan", got)
			}
		}
		runtime.GOMAXPROCS(before)
	}
}

func TestFilesystemUpstreamScanner(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream/scanner.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []scannerFixture
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	replace := strings.NewReplacer("$ROOT", "root")
	count := 0
	for i, tt := range cases {
		c := New(Config{})
		c.root = &SourceRoot{Disabled: true}
		var seen []string
		for _, step := range tt.Steps {
			if step.Method == "new" {
				decodeScannerArg(t, replace, step.Args, &c.sources)
				seen = nil
				// Absolute fixture roots become relative to MapFS.
				for j := range c.sources {
					if strings.HasPrefix(c.sources[j].Pattern, "root0") {
						c.sources[j].Base = "."
					}
				}
			}
			if step.Method == "scan_content" {
				var inputs []struct{ Content, Extension string }
				decodeScannerArg(t, replace, step.Args, &inputs)
				for _, input := range inputs {
					seen = append(seen, NewScanner(nil).ScanContent([]Content{{Text: input.Content, Extension: input.Extension}})...)
				}
			}
			if step.Method != "scan" {
				continue
			}
			state := tt.States[step.State]
			if slices.ContainsFunc(state, func(item scannerFixtureFile) bool { return item.Kind == "link" }) {
				continue
			}
			files := fstest.MapFS{}
			for _, item := range state {
				file := &fstest.MapFile{Data: []byte(item.Content)}
				if item.Bytes != nil {
					file.Data = item.Bytes
				}
				if item.Kind == "dir" {
					file.Mode = fs.ModeDir
				}
				files[replace.Replace(item.Path)] = file
			}
			got, err := (Filesystem{FS: files}).Scan(c, "")
			seen = append(seen, got...)
			slices.Sort(seen)
			seen = slices.Compact(seen)
			var want []string
			decodeScannerArg(t, replace, step.Result, &want)
			if err != nil || !slices.Equal(seen, want) {
				t.Errorf("%d %s got %q want %q (%v)", i, tt.Test, seen, want, err)
			}
			count++
		}
	}
	if count != 84 {
		t.Fatal(count)
	}
}

func TestFilesystemCompilerScan(t *testing.T) {
	files := fstest.MapFS{
		".git":              {Data: []byte("gitdir: elsewhere")},
		".gitignore":        {Data: []byte("bad.html")},
		"views/.ignore":     {Data: []byte("hidden.html")},
		"views/a.html":      {Data: []byte("flex")},
		"views/hidden.html": {Data: []byte("hidden")},
		"views/bad.html":    {Data: []byte("block")},
		"views/drop.html":   {Data: []byte("grid")},
		"views/a.css":       {Data: []byte(".flexible {color:var(--brand)}")},
		"views/pipe":        {Mode: fs.ModeNamedPipe},
		"views/link":        {Mode: fs.ModeSymlink, Data: []byte("../other.html")},
		"other.html":        {Data: []byte("italic")},
	}
	var deps []string
	f := Filesystem{FS: files, OnDependency: func(name string) { deps = append(deps, name) }}
	c, err := Compile(`@tailwind utilities source(none); @source "../views"; @source "../views/{a,missing}.html"; @source not "../views/drop*.html"; @source "../hugo_stats.json"; @source "../views/link"; @source not "../../escape";`, Config{Base: "styles"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.Scan(c, "")
	slices.Sort(deps)
	if err != nil || !slices.Equal(got, []string{"--brand", "flex"}) || !slices.Equal(deps, []string{".gitignore", "views/.ignore", "views/a.css", "views/a.html"}) {
		t.Fatal(got, err, deps)
	}
	c, err = Compile(`@tailwind utilities source("views");`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.Scan(c, ""); err != nil || !slices.Equal(got, []string{"--brand", "flex", "grid"}) {
		t.Fatal(got, err)
	}
	c, err = Compile(`@tailwind utilities source(".");`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.Scan(c, ""); err != nil || !slices.Equal(got, []string{"--brand", "flex", "grid", "italic"}) {
		t.Fatal(got, err)
	}
	if rel, ok := scanRelative("/", "/a/b"); !ok || rel != "a/b" {
		t.Fatal(rel)
	}
	if runtime.GOOS == "windows" {
		if rel, ok := scanRelative(`C:\`, `C:\a\b`); !ok || rel != "a/b" {
			t.Fatal(rel)
		}
	}
}

func TestFilesystemScanErrors(t *testing.T) {
	c := New(Config{})
	f := Filesystem{FS: fstest.MapFS{}}
	if _, err := (Filesystem{}).Scan(c, ""); err == nil {
		t.Fatal("nil FS")
	}
	if _, err := f.Scan(nil, ""); err == nil {
		t.Fatal("nil compiler")
	}
	for _, pattern := range []string{"../outside", "/abs", `C:\abs`, "{unbalanced", "file?.html"} {
		c.sources = []Source{{Pattern: pattern}}
		_, err := f.Scan(c, "")
		if (err == nil) != (pattern == "file?.html") {
			t.Fatal(pattern, err)
		}
	}
	c.sources = nil
	for _, files := range []fs.FS{failingScanRoot{}, unreadableScanFS{fstest.MapFS{".ignore": {}}}, unreadableScanFS{fstest.MapFS{"a/index.html": {}}}} {
		for _, base := range []string{"", "a"} {
			if _, err := (Filesystem{FS: files}).Scan(c, base); !errors.Is(err, fs.ErrPermission) {
				t.Fatal(base, err)
			}
		}
	}
}

func TestFilesystemLiteralBase(t *testing.T) {
	files := fstest.MapFS{
		"pages/i/a.html": {Data: []byte("flex")},
		"pages/d/b.html": {Data: []byte("block")},
	}
	f := Filesystem{FS: files}
	c := New(Config{})
	if got, err := f.Scan(c, "pages/[id]"); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	files["pages/[id]/index.html"] = &fstest.MapFile{Data: []byte("grid")}
	if got, err := f.Scan(c, "pages/[id]"); err != nil || !slices.Equal(got, []string{"grid"}) {
		t.Fatal(got, err)
	}
	c.sources = []Source{{Base: "pages/[id]", Pattern: "../i/*.html"}}
	if got, err := f.Scan(c, "missing"); err != nil || !slices.Equal(got, []string{"flex"}) {
		t.Fatal(got, err)
	}
}
