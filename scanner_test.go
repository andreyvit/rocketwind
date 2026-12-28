package rocketwind

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type scannerFixtureFile struct {
	Path, Kind, Content, Target string
	Bytes                       []byte
	Mtime                       int
}
type scannerFixture struct {
	Test   string
	Roots  int
	States [][]scannerFixtureFile
	Steps  []struct {
		Method       string
		Args, Result json.RawMessage
		State        int
	}
}

func TestUpstreamScanner(t *testing.T) {
	checkScannerFixtures(t, "scanner", 89, 382)
}

func TestUpstreamScannerInternals(t *testing.T) {
	checkScannerFixtures(t, "scanner-internals", 27, 29)
}

func checkScannerFixtures(t *testing.T, name string, instances, calls int) {
	t.Helper()
	data, err := os.ReadFile("testdata/upstream/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []scannerFixture
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != instances {
		t.Fatalf("got %d instances, want %d", len(cases), instances)
	}
	var failures []any
	count := 0
	run := func(t *testing.T, index int, tt scannerFixture) {
		root := t.TempDir()
		root, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		var pairs []string
		for i := range tt.Roots {
			pairs = append(pairs, "$ROOT"+strconv.Itoa(i), filepath.Join(root, strconv.Itoa(i)))
		}
		replace := strings.NewReplacer(pairs...)
		var quoted, reverse []string
		for i := 0; i < len(pairs); i += 2 {
			encoded, err := json.Marshal(pairs[i+1])
			if err != nil {
				t.Fatal(err)
			}
			escaped := string(encoded[1 : len(encoded)-1])
			quoted = append(quoted, pairs[i], escaped)
			reverse = append(reverse, escaped, pairs[i])
		}
		args := strings.NewReplacer(quoted...)
		normalize := strings.NewReplacer(reverse...)
		var scanner *Scanner
		var previous []scannerFixtureFile
		for stepIndex, step := range tt.Steps {
			state := tt.States[step.State]
			applyScannerState(t, replace, previous, state)
			previous = state
			var got any
			switch step.Method {
			case "prepare_sources":
				var sources []Source
				decodeScannerArg(t, args, step.Args, &sources)
				prepared, _ := prepareScanSources(sources)
				items := []any{}
				for _, source := range prepared {
					items = append(items, map[string]any{"base": source.base, "pattern": source.pattern, "kind": source.kind})
				}
				got = items
			case "normalize_source":
				var source Source
				decodeScannerArg(t, args, step.Args, &source)
				v := normalizeScanSource(source)
				got = map[string]any{"base": v.base, "pattern": v.pattern, "negated": source.Negated}
			case "posix_path":
				var input string
				decodeScannerArg(t, args, step.Args, &input)
				got = filepath.ToSlash(input)
			case "new":
				var sources []Source
				decodeScannerArg(t, args, step.Args, &sources)
				scanner = NewScanner(sources)
			case "scan":
				got = scanner.Scan()
			case "files":
				got = scanner.Files()
			case "scanned_files":
				got = scanner.ScannedFiles()
			case "globs", "normalized_sources", "optimize_globs":
				var globs []Glob
				if step.Method == "optimize_globs" {
					decodeScannerArg(t, args, step.Args, &globs)
					globs = optimizeScanGlobs(globs)
				} else if step.Method == "globs" {
					globs = scanner.Globs()
				} else {
					globs = scanner.Sources()
				}
				items := []any{}
				for _, g := range globs {
					items = append(items, map[string]any{"base": g.Base, "pattern": g.Pattern})
				}
				got = items
			case "scan_content":
				var inputs []struct{ File, Content, Extension string }
				decodeScannerArg(t, args, step.Args, &inputs)
				var content []Content
				for _, v := range inputs {
					content = append(content, Content{Path: v.File, Text: v.Content, Extension: v.Extension})
				}
				got = scanner.ScanContent(content)
			case "positions":
				var input struct{ File, Content, Extension string }
				decodeScannerArg(t, args, step.Args, &input)
				items := []any{}
				for _, v := range scanner.Positions(Content{Path: input.File, Text: input.Content, Extension: input.Extension}) {
					items = append(items, []any{v.Value, v.Start})
				}
				got = items
			default:
				t.Fatal(step.Method)
			}
			encoded, _ := json.Marshal(got)
			if string(encoded) == "null" && step.Method != "new" {
				encoded = []byte("[]")
			}
			result := normalize.Replace(string(encoded))
			if runtime.GOOS == "windows" {
				switch step.Method {
				case "prepare_sources", "normalize_source", "files", "scanned_files", "globs", "normalized_sources", "optimize_globs":
					result = strings.ReplaceAll(result, `\\`, "/")
				}
			}
			if err := json.Unmarshal([]byte(result), &got); err != nil {
				t.Fatal(err)
			}
			var want any
			if err := json.Unmarshal(step.Result, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				failures = append(failures, map[string]any{"index": index, "step": stepIndex, "test": tt.Test, "method": step.Method, "got": got, "want": want})
			}
		}
	}
	for index, tt := range cases {
		count += len(tt.Steps)
		t.Run(strconv.Itoa(index), func(t *testing.T) { run(t, index, tt) })
	}
	if count != calls {
		t.Fatalf("got %d calls, want %d", count, calls)
	}
	if len(failures) > 0 {
		data, _ := json.MarshalIndent(failures, "", "  ")
		os.MkdirAll(".cache", 0755)
		file := ".cache/" + name + "-failures.json"
		os.WriteFile(file, data, 0644)
		sample, _ := json.MarshalIndent(failures[:min(5, len(failures))], "", "  ")
		t.Fatalf("%d/%d upstream scanner calls match; see %s\n%s", count-len(failures), count, file, sample)
	}
}

func decodeScannerArg(t *testing.T, replace *strings.Replacer, data []byte, out any) {
	t.Helper()
	if err := json.Unmarshal([]byte(replace.Replace(string(data))), out); err != nil {
		t.Fatal(err)
	}
}

func applyScannerState(t *testing.T, replace *strings.Replacer, previous, current []scannerFixtureFile) {
	t.Helper()
	local := func(path string) string { return filepath.FromSlash(replace.Replace(path)) }
	for _, file := range previous {
		if !slices.ContainsFunc(current, func(v scannerFixtureFile) bool { return v.Path == file.Path && v.Kind == file.Kind }) {
			if err := os.RemoveAll(local(file.Path)); err != nil {
				t.Fatal(err)
			}
		}
	}
	type link struct{ name, target string }
	var pending []link
	for _, file := range current {
		name := local(file.Path)
		if !strings.Contains(name, string(filepath.Separator)+"TestUpstreamScanner") {
			t.Fatalf("fixture path outside test tree: %s", name)
		}
		if slices.ContainsFunc(previous, func(v scannerFixtureFile) bool { return reflect.DeepEqual(v, file) }) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		var err error
		switch file.Kind {
		case "dir":
			err = os.MkdirAll(name, 0755)
		case "link":
			os.Remove(name)
			pending = append(pending, link{name, local(file.Target)})
		case "file":
			data := []byte(file.Content)
			if file.Bytes != nil {
				data = file.Bytes
			}
			err = os.WriteFile(name, data, 0644)
			if err == nil {
				when := time.Unix(1700000000+int64(file.Mtime), 0)
				err = os.Chtimes(name, when, when)
			}
		default:
			err = fmt.Errorf("unknown fixture kind %s", file.Kind)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// Windows infers a link's type from its target. Create chains from the
	// target outwards, leaving dangling links until no more targets resolve.
	dangling := false
	for len(pending) > 0 {
		next := pending[:0]
		for _, l := range pending {
			target := l.target
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(l.name), target)
			}
			if _, err := os.Stat(target); !dangling && err != nil {
				next = append(next, l)
				continue
			}
			if err := testSymlink(t, l.target, l.name); err != nil {
				t.Fatal(err)
			}
		}
		dangling = len(next) == len(pending)
		pending = next
	}
}

// Ported from crates/oxide/src/cursor.rs::test_cursor.
func TestUpstreamExtractionCursor(t *testing.T) {
	c := scanCursor{input: "hello world"}
	for _, step := range []struct {
		advance, pos     int
		prev, curr, next byte
	}{{0, 0, 0, 'h', 'e'}, {1, 1, 'h', 'e', 'l'}, {10, 11, 'd', 0, 0}, {1, 11, 'd', 0, 0}} {
		c.move(c.pos + step.advance)
		if c.pos != step.pos || c.prev() != step.prev || c.curr() != step.curr || c.next() != step.next {
			t.Fatalf("cursor at %d: %d %d %d", c.pos, c.prev(), c.curr(), c.next())
		}
	}
}

func TestStylesheetScanner(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"outside.gox": "flex", "views/widget.gox": "grid", "extra/template.pug": ".block.p-4"} {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		css  string
		want []string
	}{
		{`@tailwind utilities;`, []string{"block", "flex", "grid", "p-4"}},
		{`@tailwind utilities source(none); @source "./views";`, []string{"grid"}},
		{`@tailwind utilities source("./views"); @source "./extra";`, []string{"block", "grid", "p-4"}},
	} {
		c, err := Compile(tt.css, Config{Base: root})
		if err != nil {
			t.Fatal(err)
		}
		s := c.NewScanner(root)
		if got := s.Scan(); !slices.Equal(got, tt.want) {
			t.Fatalf("%s: %v", tt.css, got)
		}
		if got := s.Scan(); !slices.Equal(got, tt.want) || len(s.ScannedFiles()) != 0 {
			t.Fatalf("unchanged scan: %v (%v)", got, s.ScannedFiles())
		}
	}
	s := NewScanner(nil)
	if got := s.ScanContent([]Content{{Path: filepath.Join(root, "missing.html")}, {Path: filepath.Join(root, "outside.gox")}, {Text: "flex", Extension: "html"}}); !slices.Equal(got, []string{"flex"}) {
		t.Fatal(got)
	}
	if got := s.Positions(Content{Path: root}); len(got) != 0 {
		t.Fatal(got)
	}
	s.addContent(Content{Path: filepath.Join(root, "missing.html")}, false, nil, nil)
	if got := s.Scan(); !slices.Equal(got, []string{"flex"}) {
		t.Fatal(got)
	}
}

func TestScannerGlobMatching(t *testing.T) {
	for _, tt := range []struct {
		pattern, path string
		want          bool
	}{
		{"*.html", "a/b.html", false}, {"**/*.html", "a/b.html", true}, {"**/*.html", "index.html", true},
		{"a/**", "a/b/c", true}, {"a/?x.html", "a/ax.html", true}, {"a/?x.html", "a/abx.html", false},
		{"a/[ab].html", "a/b.html", true}, {"a/[!ab].html", "a/c.html", true}, {"a/[!ab].html", "a/b.html", false},
		{"a/[a-z].html", "a/b.html", true}, {"a/[[", "a/[[", true}, {"a/[[", "a/other", false},
		{`a/\*.html`, "a/*.html", true}, {`a/\*.html`, "a/b.html", false}, {"a/\\", "a/\\", true}, {"[z-a]", "x", false},
	} {
		if got := newScanGlob(tt.pattern).match(tt.path); got != tt.want {
			t.Errorf("%q matches %q: %v", tt.pattern, tt.path, got)
		}
	}
	rules := newScanIgnores("", "# comment\n\n*.tmp   \r\n!keep.tmp\n\\#file\nname\\ \n{unbalanced\n", false)
	for path, want := range map[string]int{"a.tmp": 1, "keep.tmp": -1, "#file": 1, "name ": 1, "{unbalanced": 1, "normal": 0} {
		if got := scanIgnoreMatch(rules, path, false); got != want {
			t.Errorf("%q: %d, want %d", path, got, want)
		}
	}
}

func BenchmarkScanner(b *testing.B) {
	b.Run("content-cached", func(b *testing.B) {
		s := NewScanner(nil)
		input := []Content{{Text: `<div class="flex p-4 hover:text-red-500" style="color:var(--color-brand)"></div>`, Extension: "html"}}
		s.ScanContent(input)
		b.ReportAllocs()
		for b.Loop() {
			s.ScanContent(input)
		}
	})
	b.Run("files-cached", func(b *testing.B) {
		root := b.TempDir()
		for i := range 1000 {
			name := filepath.Join(root, fmt.Sprint(i/50), fmt.Sprint(i)+".html")
			if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(name, []byte(`<div class="flex p-4 hover:text-red-500"></div>`), 0644); err != nil {
				b.Fatal(err)
			}
		}
		s := NewScanner([]Source{{Base: root, Pattern: "**/*"}})
		s.Scan()
		b.ReportAllocs()
		for b.Loop() {
			s.Scan()
		}
	})
}

func BenchmarkScannerLegacyBundledJavaScript(b *testing.B) {
	var source strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&source, `const component%d={view:"<div class='flex p-4 hover:text-red-500 w-[var(--card-width)]'> Card </div>",data:{id:%d,kind:"card"}}; `, i, i)
	}
	input := []Content{{Text: source.String(), Extension: "js"}}
	b.SetBytes(int64(source.Len()))
	b.ReportAllocs()
	for b.Loop() {
		scanner := NewScanner(nil, ScannerOptions{Compatibility: Tailwind3})
		scanner.ScanContent(input)
	}
}

func TestParallelDiskScan(t *testing.T) {
	root := t.TempDir()
	var contents []Content
	for i := range 100 {
		text := fmt.Sprintf(`<div class="flex hover:w-[%dpx]">%s</div>`, i, strings.Repeat("こんにちは ", i))
		name := filepath.Join(root, fmt.Sprintf("%03d.html", i))
		if err := os.WriteFile(name, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		contents = append(contents, Content{Text: text, Extension: "html"})
	}
	for _, procs := range []int{1, 4} {
		t.Run(strconv.Itoa(procs), func(t *testing.T) {
			previous := runtime.GOMAXPROCS(procs)
			defer runtime.GOMAXPROCS(previous)
			for _, compat := range []Compatibility{Tailwind3, Tailwind4} {
				s := NewScanner([]Source{{Base: root, Pattern: "**/*.html"}}, ScannerOptions{Compatibility: compat})
				want := NewScanner(nil, ScannerOptions{Compatibility: compat}).ScanContent(contents)
				if got := s.Scan(); !slices.Equal(got, want) {
					t.Fatalf("compatibility %d: %d != %d candidates", compat, len(got), len(want))
				}
				if got := s.Scan(); !slices.Equal(got, want) {
					t.Fatal("unchanged scan", got)
				}
				// A discovered file may disappear before a worker opens it.
				batch := scanBatch{scanner: s}
				s.scanDisk(append(contents, Content{Path: filepath.Join(root, "missing.html")}), &batch)
				batch.finish()
				if got := s.sortedCandidates(); !slices.Equal(got, want) {
					t.Fatal("missing input", got)
				}
			}
		})
	}
}

func BenchmarkScannerColdSourceTree(b *testing.B) {
	root := b.TempDir()
	for i := range 1000 {
		name := filepath.Join(root, fmt.Sprint(i/50), fmt.Sprint(i)+".go")
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			b.Fatal(err)
		}
		text := fmt.Sprintf("package page\nvar classes%d = `flex p-4 hover:text-red-500 w-[%dpx]`\n", i, i)
		if err := os.WriteFile(name, []byte(text), 0644); err != nil {
			b.Fatal(err)
		}
	}
	for _, compat := range []Compatibility{Tailwind3, Tailwind4} {
		b.Run(strconv.Itoa(int(compat)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s := NewScanner([]Source{{Base: root, Pattern: "**/*.go"}}, ScannerOptions{Compatibility: compat})
				s.Scan()
			}
		})
	}
}

func TestScanInventoryAndRetry(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "page.html")
	if err := os.WriteFile(name, []byte("flex"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, inventory := range []func(*Scanner){func(s *Scanner) { s.Files() }, func(s *Scanner) { s.Globs() }} {
		s := NewScanner([]Source{{Base: dir, Pattern: "**/*"}})
		inventory(s)
		if got := s.Scan(); !slices.Contains(got, "flex") {
			t.Fatal(got)
		}
	}
	s := NewScanner([]Source{{Base: dir, Pattern: "**/*"}})
	changed := s.discover(true)
	if err := os.Rename(name, name+".bak"); err != nil {
		t.Fatal(err)
	}
	batch := scanBatch{scanner: s}
	s.scanDisk(changed, &batch)
	batch.finish()
	if err := os.Rename(name+".bak", name); err != nil {
		t.Fatal(err)
	}
	if got := s.Scan(); !slices.Contains(got, "flex") {
		t.Fatal(got)
	}
	t.Chdir(t.TempDir())
	if scanIgnoredSource(".", ".") {
		t.Fatal("unexpected ignored source")
	}
}

func TestSourceLimits(t *testing.T) {
	for _, input := range []string{"@source inline(", "@tailwind utilities source(", "@tailwind utilities\tsource(", `@source inline("flex"`, `@tailwind utilities source("src"`} {
		if _, err := Compile(input, Config{}); err == nil {
			t.Fatal(input)
		}
	}
	for _, pattern := range []string{"{1..3000000}", strings.Repeat("{a,b}", 20), strings.Repeat("{x}", 101), "{1..1500000}"} {
		if _, err := Expand(pattern); err == nil {
			t.Fatal(pattern)
		}
	}
	c := New(Config{})
	c.expansion = maxExpansion - 24
	node := &Node{Value: `inline("flex")`}
	if err := c.addSource(node); err != nil {
		t.Fatal(err)
	}
	if err := c.addSource(node); err == nil {
		t.Fatal("budget reset")
	}
}

func TestNegatedSourceWhitespace(t *testing.T) {
	c, err := Compile("@source not\t\"page.html\";", Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Sources(); len(got) != 1 || !got[0].Negated || got[0].Pattern != "page.html" {
		t.Fatal(got)
	}
}
