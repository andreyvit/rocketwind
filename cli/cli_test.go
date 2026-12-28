package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andreyvit/rocketwind"
)

func TestCompileFilesAndExclusions(t *testing.T) {
	root := t.TempDir()
	write(t, root, "src/input.css", `@import "tailwindcss"; @import "./card.css";`)
	write(t, root, "src/card.css", `.card {background:url(./card.png)}`)
	write(t, root, "views/template.gox", `<div class="flex p-big hover:text-brand"></div>`)
	write(t, root, "admin.css", `.flex {display:flex}`)
	write(t, root, "theme.json", `{"theme":{"extend":{"spacing":{"big":"27rem"},"colors":{"brand":"purple"}}}}`)
	var out, stderr bytes.Buffer
	args := []string{"build", "--cwd", root, "-i", "src/input.css", "-o", "dist/result.css", "--config", "theme.json", "--exclude", "admin.css", "--content", "views/**/*", "--classes", "grid"}
	if code := Run(context.Background(), args, Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &stderr}); code != 0 {
		t.Fatal(code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "dist/result.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	for _, want := range []string{".grid {", ".p-big {", "27rem", "purple", ".hover\\:text-brand", "url(./card.png)", `"Liberation Mono",`} {
		if !strings.Contains(css, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(css, ".flex {") || out.Len() != 0 || !strings.Contains(stderr.String(), "Done in") {
		t.Fatal(css, out.String(), stderr.String())
	}
}

func TestStdinStdoutAndProgrammaticPlugins(t *testing.T) {
	root := t.TempDir()
	write(t, root, "index.html", `<div class="flex brand"></div>`)
	var out, stderr bytes.Buffer
	modules := map[string]rocketwind.Module{"custom": {Plugin: func(api *rocketwind.PluginAPI) error {
		return api.AddUtilities([]*rocketwind.Node{{Kind: "rule", Name: ".brand", Nodes: []*rocketwind.Node{{Kind: "declaration", Name: "color", Value: "red"}}}})
	}}}
	if code := Run(context.Background(), []string{"--cwd", root, "--input=-", "--output=-", "--silent"}, Options{Stdin: strings.NewReader(`@plugin "custom"; @tailwind utilities;`), Stdout: &out, Stderr: &stderr, Modules: modules}); code != 0 {
		t.Fatal(code, stderr.String())
	}
	if !strings.Contains(out.String(), ".flex {") || !strings.Contains(out.String(), "color: red") || stderr.Len() != 0 {
		t.Fatal(out.String(), stderr.String())
	}
	for _, args := range [][]string{{"--help"}, {"build", "-h"}, {"--version"}} {
		out.Reset()
		stderr.Reset()
		if code := Run(context.Background(), args, Options{Stdout: &out, Stderr: &stderr}); code != 0 || !strings.Contains(out.String(), "Rocketwind") {
			t.Fatal(code, out.String(), stderr.String())
		}
	}
}

func TestCommandErrors(t *testing.T) {
	root := t.TempDir()
	write(t, root, "input.css", `@tailwind utilities;`)
	write(t, root, "bad.css", `@theme {color:red}`)
	write(t, root, "bad-existing.css", `.invalid {`)
	for _, args := range [][]string{
		{"-i"}, {"--poll=0"}, {"--poll=foo"},
		{"--input", "missing.css"}, {"--input", "input.css", "--output", "./input.css"},
		{"--input", "bad.css"}, {"--exclude", "missing.css"}, {"--cwd", filepath.Join(root, "missing")},
		{"--exclude", "bad-existing.css"},
		{"--input", "input.css", "--output", "input.css/child"},
	} {
		var out, stderr bytes.Buffer
		if code := Run(context.Background(), append([]string{"--cwd", root}, args...), Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &stderr}); code == 0 || stderr.Len() == 0 {
			t.Fatal(args, code, stderr.String())
		}
	}
	write(t, root, "root.css", `@tailwind utilities source("./absent");`)
	var out, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"--cwd", root, "-i", "root.css"}, Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "source path") {
		t.Fatal(code, stderr.String())
	}
	stderr.Reset()
	if code := Run(context.Background(), []string{"--cwd", root, "-i", "-"}, Options{Stdin: failedIO{}, Stdout: &out, Stderr: &stderr}); code == 0 {
		t.Fatal("stdin error lost")
	}
	stderr.Reset()
	if code := Run(context.Background(), []string{"--cwd", root, "--classes", "flex"}, Options{Stdin: strings.NewReader(""), Stdout: failedIO{}, Stderr: &stderr}); code == 0 {
		t.Fatal("stdout error lost")
	}
}

func TestWatchRebuildsContentAndDependencies(t *testing.T) {
	root := t.TempDir()
	write(t, root, "input.css", `@import "./theme.css"; @tailwind utilities;`)
	write(t, root, "theme.css", `@theme {--color-brand: red}`)
	write(t, root, "index.gox", `<div class="flex text-brand"></div>`)
	write(t, root, "admin.css", `.grid {display:grid}`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"--cwd", root, "-i", "input.css", "-o", "out.css", "--exclude", "admin.css", "--watch=always", "--poll=10"}, Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &stderr})
	}()
	defer func() {
		cancel()
		if code := <-done; code != 0 {
			t.Error(code, stderr.String())
		}
	}()
	read := func() string { data, _ := os.ReadFile(filepath.Join(root, "out.css")); return string(data) }
	await(t, func() bool { return strings.Contains(read(), ".flex {") })
	write(t, root, "new.gox", `<div class="block grid"></div>`)
	await(t, func() bool { return strings.Contains(read(), ".block {") })
	if strings.Contains(read(), ".grid {") {
		t.Fatal("existing grid emitted")
	}
	before := read()
	write(t, root, "input.css", `@import "./out.css";`)
	await(t, func() bool { return strings.Contains(stderr.String(), "would overwrite an input dependency") })
	if read() != before {
		t.Fatal("new import replaced prior CSS")
	}
	write(t, root, "input.css", `@import "./theme.css"; @tailwind utilities;`)
	write(t, root, "theme.css", `@theme {color:red}`)
	await(t, func() bool { return strings.Contains(stderr.String(), "@theme") })
	if read() != before {
		t.Fatal("failed rebuild replaced prior CSS")
	}
	write(t, root, "theme.css", `@theme {--color-brand: blue}`)
	await(t, func() bool { return strings.Contains(read(), "--color-brand: blue") })
	write(t, root, "admin.css", ``)
	await(t, func() bool { return strings.Contains(read(), ".grid {") })
	first, _ := os.Stat(filepath.Join(root, "out.css"))
	write(t, root, "index.gox", `<div class="flex text-brand"><!-- unrelated edit --></div>`)
	// Wait for a later scan without requiring an output write.
	await(t, func() bool { return time.Since(first.ModTime()) > 50*time.Millisecond })
	last, _ := os.Stat(filepath.Join(root, "out.css"))
	if !first.ModTime().Equal(last.ModTime()) {
		t.Fatal("unchanged CSS was rewritten")
	}
	before = read()
	if err := os.Remove(filepath.Join(root, "input.css")); err != nil {
		t.Fatal(err)
	}
	missing := missingFileMessage(t)
	await(t, func() bool { return strings.Contains(stderr.String(), missing) })
	if read() != before {
		t.Fatal("removed input replaced the last successful output")
	}
	write(t, root, "input.css", `@tailwind utilities; @source inline("justify-center");`)
	await(t, func() bool { return strings.Contains(read(), ".justify-center") })
}

func TestWatchStopsWhenStdinCloses(t *testing.T) {
	root := t.TempDir()
	write(t, root, "index.html", `<div class="flex"></div>`)
	for _, args := range [][]string{{"--watch"}, {"--watch", "true"}} {
		if len(args) > 1 {
			args = []string{"--watch=true"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		var out, stderr bytes.Buffer
		code := Run(ctx, append([]string{"--cwd", root, "--poll", "20"}, args...), Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &stderr})
		if ctx.Err() != nil || code != 0 {
			t.Error(code, stderr.String(), ctx.Err())
		}
		cancel()
	}
}

func TestOutputPreservesSymlinksAndPermissions(t *testing.T) {
	root := t.TempDir()
	write(t, root, "actual.css", "old")
	actual, link := filepath.Join(root, "actual.css"), filepath.Join(root, "linked.css")
	if err := os.Chmod(actual, 0600); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, actual, link); err != nil {
		t.Fatal(err)
	}
	if err := outputFile(link, "new"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(actual)
	if err != nil || string(data) != "new" {
		t.Fatal(string(data), err)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("output symlink replaced", err)
	}
	info, err = os.Stat(actual)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("permissions changed", err)
	}
	if err := os.Remove(actual); err != nil {
		t.Fatal(err)
	}
	if err := outputFile(link, "restored"); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(actual)
	if err != nil || string(data) != "restored" {
		t.Fatal(string(data), err)
	}
}

type failedIO struct{}

func (failedIO) Read([]byte) (int, error)  { return 0, errors.New("read failure") }
func (failedIO) Write([]byte) (int, error) { return 0, errors.New("write failure") }

type lockedBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}
func (b *lockedBuffer) String() string { b.Lock(); defer b.Unlock(); return b.Buffer.String() }
func (b *lockedBuffer) WriteString(s string) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.WriteString(s)
}
func write(t *testing.T, root, name, text string) {
	t.Helper()
	name = filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}
func await(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for rebuild")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOutputProtectsInputs(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"input.css":   `@import "./card.css"; @tailwind utilities;`,
		"card.css":    ".card { color: red }\n",
		"config.json": "{}\n",
		"exclude.css": ".flex { display: flex }\n",
		"output.map":  "old map",
	}
	for name, data := range files {
		write(t, root, name, data)
	}
	for _, output := range []string{"input.css", "card.css", "config.json", "exclude.css", "alias.css"} {
		t.Run(output, func(t *testing.T) {
			if output == "alias.css" {
				if err := testSymlink(t, "card.css", filepath.Join(root, output)); err != nil {
					t.Fatal(err)
				}
			}
			var stderr bytes.Buffer
			args := []string{"--cwd", root, "-i", "input.css", "--exclude", "exclude.css", "--config", "config.json", "--map=output.map", "-o", output}
			if code := Run(context.Background(), args, Options{Stdout: io.Discard, Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "output file") || !strings.Contains(stderr.String(), output) {
				t.Fatal(code, stderr.String())
			}
			for name, want := range files {
				if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v", name, got, err)
				}
			}
			if _, err := os.Readlink(filepath.Join(root, output)); output == "alias.css" && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestKnownScanReportsPluginFailure(t *testing.T) {
	var out, stderr bytes.Buffer
	modules := map[string]rocketwind.Module{"custom": {Plugin: func(api *rocketwind.PluginAPI) error {
		return api.MatchUtility(rocketwind.Utility{Name: "boom", Values: []rocketwind.NamedValue{{Name: "x", Value: "x"}}, CompileWithError: func(string, string) ([]*rocketwind.Node, error) { return nil, errors.New("boom failed") }})
	}}}
	args := []string{"scan", "--known", "--cwd", t.TempDir(), "-i", "-", "--classes", "flex boom-x p-4"}
	code := Run(context.Background(), args, Options{Stdin: strings.NewReader(`@plugin "custom"; @tailwind utilities;`), Modules: modules, Stdout: &out, Stderr: &stderr})
	if code == 0 || !strings.Contains(stderr.String(), "boom failed") || out.Len() != 0 {
		t.Fatal(code, stderr.String(), out.String())
	}
}

func TestWatchRechecksDestinationSymlinks(t *testing.T) {
	for _, tc := range []struct{ link, target, other string }{
		{"out.css", "input.css", "out.map"},
		{"out.map", "theme.css", "out.css"},
	} {
		t.Run(tc.link, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "input.css", `@import "./theme.css"; @tailwind utilities;`)
			write(t, root, "theme.css", `@theme { --color-brand: red; }`)
			write(t, root, "index.html", `<div class="flex"></div>`)
			write(t, root, "original", "")
			link := filepath.Join(root, tc.link)
			if err := testSymlink(t, "original", link); err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				data, err := os.ReadFile(filepath.Join(root, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			target := read(tc.target)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var stderr lockedBuffer
			done := make(chan int, 1)
			go func() {
				done <- Run(ctx, []string{"--cwd", root, "-i", "input.css", "-o", "out.css", "--map=out.map", "--content=*.html", "--watch=always", "--poll=10"}, Options{Stdout: io.Discard, Stderr: &stderr})
			}()
			defer func() {
				cancel()
				if code := <-done; code != 0 {
					t.Error(code, stderr.String())
				}
			}()
			await(t, func() bool { return strings.Contains(stderr.String(), "Done in") })
			other := read(tc.other)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := testSymlink(t, tc.target, link); err != nil {
				t.Fatal(err)
			}
			write(t, root, "index.html", `<div class="flex grid"></div>`)
			await(t, func() bool {
				return strings.Contains(stderr.String(), tc.link) && strings.Count(stderr.String(), "Done in") >= 2
			})
			if read(tc.target) != target || read(tc.other) != other {
				t.Fatal("watch wrote files after a destination became an input", stderr.String())
			}
		})
	}
}

func testSymlink(t *testing.T, target, link string) error {
	t.Helper()
	err := os.Symlink(target, link)
	if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
		t.Skip("Windows symlink privilege unavailable")
	}
	return err
}

func TestLiteralSourceDestinations(t *testing.T) {
	root := t.TempDir()
	write(t, root, "page.html", "flex")
	write(t, root, "input.css", `@tailwind utilities; @source "page.html";`)
	for _, args := range [][]string{
		{"scan", "--content", "page.html", "-o", "page.html"},
		{"--content", filepath.Join(root, "page.html"), "--map=page.html"},
		{"-i", "input.css", "-o", "page.html"},
		{"-i", "input.css", "--map=page.html"},
	} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), append(args, "--cwd", root), Options{Stdout: io.Discard, Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "overwrite") {
			t.Fatal(args, code, stderr.String())
		}
		if data, err := os.ReadFile(filepath.Join(root, "page.html")); err != nil || string(data) != "flex" {
			t.Fatal(string(data), err)
		}
	}
	for _, glob := range []string{"*.html", "**/*"} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), []string{"scan", "--cwd", root, "--content", glob, "-o", "out.html"}, Options{Stderr: &stderr}); code != 0 {
			t.Fatal(glob, stderr.String())
		}
	}
}

func TestMissingDestinationsWithSharedParent(t *testing.T) {
	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	if err := os.Mkdir(dist, 0755); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, dist, filepath.Join(root, "public")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.css", "nested/app.css"} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), []string{"--cwd", root, "-o", "dist/" + name, "--map=public/" + name}, Options{Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "must differ") {
			t.Fatal(code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(dist, name)); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if samePath("left", "right") {
		t.Fatal("distinct paths")
	}
}

func TestBracketedLiteralDestination(t *testing.T) {
	root := t.TempDir()
	const page = "pages/[id]/page.html"
	write(t, root, page, "flex")
	var stderr bytes.Buffer
	if code := Run(context.Background(), []string{"scan", "--cwd", root, "--content", page, "-o", page}, Options{Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "overwrite") {
		t.Fatal(code, stderr.String())
	}
	if data, err := os.ReadFile(filepath.Join(root, page)); err != nil || string(data) != "flex" {
		t.Fatal(string(data), err)
	}
}

func TestDanglingDestinations(t *testing.T) {
	root := t.TempDir()
	// Windows determines the link type from the target at creation.
	dist := filepath.Join(root, "dist")
	if err := os.Mkdir(dist, 0755); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, dist, filepath.Join(root, "public")); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, "public", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dist); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, "./target.css", filepath.Join(root, "dangling.css")); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"public/app.css", "dist/app.css"}, {"dangling.css", "target.css"}, {"alias/app.css", "dist/app.css"}} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), []string{"--cwd", root, "-o", pair[0], "--map=" + pair[1]}, Options{Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "must differ") {
			t.Fatal(pair, code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(root, pair[1])); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestRelativeDanglingLinkBelowSymlink(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "real", "deep")
	if err := os.MkdirAll(deep, 0755); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, deep, filepath.Join(root, "public")); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, "../target.css", filepath.Join(deep, "app.css")); err != nil {
		t.Fatal(err)
	}
	if err := testSymlink(t, "public/../target.css", filepath.Join(root, "app.css")); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{"public/app.css", "app.css"} {
		var stderr bytes.Buffer
		if code := Run(context.Background(), []string{"--cwd", root, "-o", output, "--map=real/target.css"}, Options{Stderr: &stderr}); code == 0 || !strings.Contains(stderr.String(), "must differ") {
			t.Fatal(output, code, stderr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "real", "target.css")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestMissingDestinationParentCase(t *testing.T) {
	root := t.TempDir()
	dist, alias := filepath.Join(root, "dist"), filepath.Join(root, "Dist")
	if err := os.Mkdir(dist, 0755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dist)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.Stat(alias)
	want := err == nil && os.SameFile(info, other)
	if got := samePath(filepath.Join(dist, "app.css"), filepath.Join(alias, "app.css")); got != want {
		t.Fatalf("samePath = %v, want %v", got, want)
	}
}
