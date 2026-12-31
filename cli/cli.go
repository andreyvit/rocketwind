// Package cli implements Rocketwind's command-line compiler. Applications can
// call Run with registered Go modules to build a compiler with their plugins.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andreyvit/rocketwind"
)

// Options configures [Run]. Nil Stdin, Stdout, and Stderr default to os.Stdin,
// os.Stdout, and os.Stderr. Setting StdinIsTTY or StdoutIsTTY true forces
// terminal detection; leaving them false still inspects *os.File descriptors.
// Columns <= 0 disables diagnostic line wrapping. Modules registers Go plugins
// and configurations by specifier.
type Options struct {
	Stdin                   io.Reader
	Stdout, Stderr          io.Writer
	Modules                 map[string]rocketwind.Module
	StdinIsTTY, StdoutIsTTY bool
	Columns                 int
	// ResolveModule can load application-specific Go modules and configuration.
	// Report absolute dependency filenames for watch mode. Returning nil, nil
	// falls back to Modules, built-in plugins and JSON files.
	ResolveModule func(id, base, kind string, dependency func(string)) (*rocketwind.Module, error)
}

type flags struct {
	input, output, cwd, config, watch string
	sourceMap                         string
	inlineMap                         bool
	content, exclude, classes         []string
	poll                              time.Duration
	silent, help, version             bool
	minify, optimize, scan, known     bool
	compatibility                     rocketwind.Compatibility
}

const usage = `Rocketwind — Tailwind CSS 4.3.5 compiler for Go

Usage: rocketwind [build|scan] [options]
       rocketwind canonicalize [options] [class lists...]

  -i, --input FILE     Input CSS; use - for stdin
  -o, --output FILE    Output file; defaults to stdout
  -w, --watch          Rebuild on changes until stdin closes; --watch=always keeps going
      --poll[=MS]      Poll interval in milliseconds (default: 250)
      --cwd DIR        Source search directory (default: current directory)
      --config FILE    JSON configuration
      --compat 3|4     Tailwind compatibility (default: 4; versions 3.4.17 / 4.3.5)
      --content GLOB   Explicit source pattern; may be repeated
      --exclude FILE   Omit helpers already defined in this CSS; may be repeated
      --classes LIST   Additional complete class names; may be repeated
      --known          For scan, keep only classes recognized by this configuration
  -m, --minify         Optimize and compact the output
      --optimize       Optimize while keeping readable output
      --map[=FILE]     Generate an inline source map, or write one to FILE
      --silent         Suppress progress messages
  -h, --help           Show this help
      --version        Show supported Tailwind version

Example:
  rocketwind -i src/input.css -o public/app.css --minify

scan writes sorted, unique class candidates, one per line, instead of CSS.
It includes safelists and inline sources; unknown names are kept for runtime builds.
canonicalize rewrites and sorts class lists; see rocketwind canonicalize --help.

Without --input, Rocketwind compiles @import "tailwindcss"; in Tailwind 4,
or @tailwind base; @tailwind components; @tailwind utilities; with --compat=3.
JavaScript configuration needs a JSON or Go equivalent; custom JavaScript
plugins need Go implementations.

CSS and class names go to stdout, or to FILE with -o. Help and --version
always go to stdout. Errors and progress go to stderr (--silent hides only
progress). Exit status: 0 on success, 1 on error. With --watch, a failed
first build exits 1; later errors print to stderr and watching continues.
Unrecognized options are ignored and may consume the following argument.
`

// Run executes the CLI command. Context cancellation stops --watch loops and
// canonicalize --stream; one-shot builds and -i - stdin reads do not observe
// cancellation. CSS and class names go to Stdout (unless -o writes a file);
// help and --version always go to Stdout; errors and progress go to Stderr.
// Run returns exit status 0 on success or 1 on error.
func Run(ctx context.Context, args []string, options Options) int {
	if options.Stdin == nil {
		options.Stdin = os.Stdin
	}
	if options.Stdout == nil {
		options.Stdout = os.Stdout
	}
	if options.Stderr == nil {
		options.Stderr = os.Stderr
	}
	if len(args) > 0 && args[0] == "canonicalize" {
		return canonicalizeCommand(ctx, args[1:], options)
	}
	f, err := parseFlags(args)
	if err != nil {
		fmt.Fprintln(options.Stderr, err)
		return 1
	}
	if f.help || (len(args) == 0 || len(args) == 1 && args[0] == "build") && (options.StdoutIsTTY || terminalFile(options.Stdout)) {
		fmt.Fprint(options.Stdout, usage)
		return 0
	}
	if f.version {
		fmt.Fprintln(options.Stdout, "Rocketwind (Tailwind CSS 4.3.5)")
		return 0
	}
	if err := build(ctx, f, options); err != nil {
		fmt.Fprintln(options.Stderr, formatError(err, options.Columns))
		return 1
	}
	return 0
}

func parseFlags(args []string) (flags, error) {
	f := flags{output: "-", cwd: ".", poll: 250 * time.Millisecond}
	f.scan = len(args) > 0 && args[0] == "scan"
	explicitBuild := f.scan || len(args) > 0 && args[0] == "build"
	if explicitBuild {
		args = args[1:]
	}
	raw, positional := rawArguments(args)
	values := typedArguments(map[string]argDefinition{
		"--input":    {Type: "string", Alias: "-i"},
		"--output":   {Type: "string", Alias: "-o", Default: "-", HasDefault: true},
		"--cwd":      {Type: "string", Default: ".", HasDefault: true},
		"--watch":    {Type: "boolean | string", Alias: "-w"},
		"--poll":     {Type: "boolean | number", Default: false, HasDefault: true},
		"--map":      {Type: "boolean | string", Default: false, HasDefault: true},
		"--silent":   {Type: "boolean"},
		"--help":     {Type: "boolean", Alias: "-h"},
		"--version":  {Type: "boolean"},
		"--config":   {Type: "string"},
		"--compat":   {Type: "string"},
		"--minify":   {Type: "boolean", Alias: "-m"},
		"--optimize": {Type: "boolean"},
		"--known":    {Type: "boolean"},
	}, raw, positional)
	str := func(key string) string { value, _ := values[key].(string); return value }
	enabled := func(key string) bool { return values[key] == true }
	f.input, f.output, f.cwd, f.config = str("--input"), str("--output"), str("--cwd"), str("--config")
	f.silent, f.help, f.version = enabled("--silent"), enabled("--help"), enabled("--version")
	f.minify, f.optimize = enabled("--minify"), enabled("--optimize")
	f.known = enabled("--known")
	switch str("--compat") {
	case "", "4", "4.3.4", "4.3.5":
	case "3", "3.4.17":
		f.compatibility = rocketwind.Tailwind3
	default:
		return f, errors.New("Use --compat=3 (3.4.17) or --compat=4 (4.3.5).")
	}
	if !explicitBuild && len(args) > 0 && !strings.HasPrefix(args[0], "-") && !f.help {
		return f, fmt.Errorf("invalid command %q; use --help", args[0])
	}
	if watch := values["--watch"]; watch == true || str("--watch") != "" {
		f.watch = "stdin"
		if watch == "always" {
			f.watch = "always"
		}
	}
	switch poll := values["--poll"].(type) {
	case bool: // The Go watcher polls in either mode.
	case float64:
		if poll <= 0 || math.IsInf(poll, 0) || poll >= float64(math.MaxInt64)/float64(time.Millisecond) {
			return f, errors.New("Specified polling interval must be a positive number.")
		}
		f.poll = time.Duration(poll * float64(time.Millisecond))
	default:
		return f, errors.New("Use --poll with a non-zero value in milliseconds.")
	}
	f.inlineMap = enabled("--map")
	f.sourceMap = str("--map")
	if f.scan && (f.inlineMap || f.sourceMap != "") {
		return f, errors.New("Source maps are only available for CSS builds.")
	}
	if f.sourceMap == "-" {
		return f, errors.New("Use --map without a value to inline the source map.")
	}
	for _, value := range raw["content"] {
		for pattern := range rocketwind.Segments(argumentString(value), ',') {
			f.content = append(f.content, pattern)
		}
	}
	for _, value := range raw["exclude"] {
		f.exclude = append(f.exclude, argumentString(value))
	}
	for _, value := range raw["classes"] {
		f.classes = append(f.classes, strings.Fields(argumentString(value))...)
	}
	return f, nil
}

type stamp struct {
	time   time.Time
	size   int64
	exists bool
}

func fileStamp(name string) stamp {
	info, err := os.Stat(name)
	if err != nil {
		return stamp{}
	}
	return stamp{info.ModTime(), info.Size(), true}
}

func build(ctx context.Context, f flags, options Options) error {
	base, err := filepath.Abs(f.cwd)
	if err != nil {
		return err
	}
	if info, err := os.Stat(base); err != nil || !info.IsDir() {
		return fmt.Errorf("source directory %q does not exist", base)
	}
	resolve := func(name string) string {
		if name == "" || name == "-" || filepath.IsAbs(name) {
			return name
		}
		return filepath.Join(base, name)
	}
	f.input, f.output, f.config = resolve(f.input), resolve(f.output), resolve(f.config)
	f.sourceMap = resolve(f.sourceMap)
	for i := range f.exclude {
		f.exclude[i] = resolve(f.exclude[i])
	}
	if f.input != "" && f.input != "-" {
		if _, err := os.Stat(f.input); err != nil {
			return fmt.Errorf("Specified input file `%s` does not exist.", relativePath(f.input, base, true))
		}
	}
	inputs := append([]string{f.input, f.config}, f.exclude...)
	checkDestinations := func(inputs []string, deps map[string]stamp) error {
		if samePath(f.sourceMap, f.output) {
			return fmt.Errorf("source map file %q must differ from CSS output", f.sourceMap)
		}
		for _, name := range inputs {
			if samePath(f.output, name) {
				if name == f.input {
					return fmt.Errorf("Specified input file `%s` and output file `%s` are identical.", relativePath(f.input, base, true), relativePath(f.output, base, true))
				}
				return fmt.Errorf("output file %q would overwrite %q", f.output, name)
			}
			if samePath(f.sourceMap, name) {
				return fmt.Errorf("source map file %q would overwrite %q", f.sourceMap, name)
			}
		}
		for name := range deps {
			if samePath(f.output, name) {
				return fmt.Errorf("output file %q would overwrite an input dependency %q", f.output, name)
			}
			if samePath(f.sourceMap, name) {
				return fmt.Errorf("source map file %q would overwrite an input dependency", f.sourceMap)
			}
		}
		return nil
	}
	if err := checkDestinations(inputs, nil); err != nil {
		return err
	}
	input := `@import "tailwindcss";`
	if f.compatibility == rocketwind.Tailwind3 {
		input = "@tailwind base; @tailwind components; @tailwind utilities;"
	}
	if f.input == "-" {
		data, err := io.ReadAll(options.Stdin)
		if err != nil {
			return err
		}
		input = string(data)
	}
	var compiler *rocketwind.Compiler
	var builder *rocketwind.Builder
	var scanner *rocketwind.Scanner
	dependencies := map[string]stamp{}
	var protected []string
	var lastCSS, lastMap string
	written := false
	optimizer := optimizationCache{options: rocketwind.OptimizeOptions{Minify: f.minify, From: f.output}}
	var banner bannerCache
	compile := func() error {
		deps := map[string]stamp{}
		dependency := func(path string) { deps[path] = fileStamp(path) }
		entryBase := base
		text := input
		if f.input != "" && f.input != "-" {
			dependency(f.input)
			data, err := os.ReadFile(f.input)
			if err != nil {
				return err
			}
			text = string(data)
			entryBase = filepath.Dir(f.input)
		}
		if f.config != "" {
			text = "@config " + strconv.Quote(f.config) + ";\n" + text
		}
		var existing []string
		for _, name := range f.exclude {
			dependency(name)
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			existing = append(existing, string(data))
		}
		classes, err := rocketwind.DefinedClasses(existing...)
		if err != nil {
			return err
		}
		fs := rocketwind.Filesystem{Compatibility: f.compatibility, Root: entryBase, Modules: options.Modules, OnDependency: dependency}
		loadModule := options.moduleLoader(fs, dependency)
		from := f.input
		if from == "" || from == "-" {
			from = "<stdin>"
		}
		compiled, err := rocketwind.Compile(text, rocketwind.Config{Compatibility: f.compatibility, From: from, Base: entryBase, LoadStylesheet: fs.LoadStylesheet, LoadModule: loadModule, ExistingClasses: classes})
		if err != nil {
			return err
		}
		var sources []rocketwind.Source
		root := compiled.Root()
		if len(f.content) > 0 {
			for _, pattern := range f.content {
				sources = append(sources, rocketwind.Source{Base: base, Pattern: pattern})
			}
		} else if root == nil {
			sources = append(sources, rocketwind.Source{Base: base, Pattern: "**/*"})
		} else if !root.Disabled {
			// Tailwind reports a missing automatic root instead of silently emitting no helpers.
			static := root.Pattern
			if at := strings.IndexAny(static, "*{"); at >= 0 {
				static = static[:strings.LastIndexAny(static[:at], "/\\")+1]
			}
			if !filepath.IsAbs(static) {
				static = filepath.Join(root.Base, static)
			}
			if _, err := os.Stat(static); err != nil {
				return fmt.Errorf("source path %q does not exist", static)
			}
			sources = append(sources, rocketwind.Source{Base: root.Base, Pattern: root.Pattern})
		}
		if f.compatibility != rocketwind.Tailwind3 || len(f.content) == 0 {
			sources = append(sources, compiled.Sources()...)
		}
		// Protect explicitly named inputs before excluding outputs from globs.
		named := inputs[:len(inputs):len(inputs)]
		for _, source := range sources {
			if source.Negated || strings.ContainsAny(source.Pattern, "*?{") {
				continue
			}
			name := source.Pattern
			if !filepath.IsAbs(name) {
				name = filepath.Join(source.Base, name)
			}
			named = append(named, name)
		}
		if err := checkDestinations(named, deps); err != nil {
			return err
		}
		for _, output := range []string{f.output, f.sourceMap} {
			if output != "" && output != "-" {
				sources = append(sources, rocketwind.Source{Base: filepath.Dir(output), Pattern: filepath.Base(output), Negated: true})
			}
		}
		if f.compatibility != rocketwind.Tailwind3 && f.input != "" && f.input != "-" {
			sources = append(sources, rocketwind.Source{Base: filepath.Dir(f.input), Pattern: filepath.Base(f.input)})
		}
		if executable, err := os.Executable(); err == nil {
			sources = append(sources, rocketwind.Source{Base: filepath.Dir(executable), Pattern: filepath.Base(executable), Negated: true})
		}
		compiler = compiled
		builder = compiled.NewBuilder()
		scanner = rocketwind.NewScanner(sources, rocketwind.ScannerOptions{Base: base, Compatibility: f.compatibility})
		dependencies = deps
		protected = named
		return nil
	}
	emit := func() error {
		start := time.Now()
		classes := append(scanner.Scan(), f.classes...)
		var css, rawMap string
		var err error
		if f.scan {
			var names []string
			if f.known {
				names, err = compiler.KnownCandidates(classes)
				if err != nil {
					return err
				}
			} else {
				names = compiler.Candidates(classes)
			}
			if len(names) > 0 {
				css = strings.Join(names, "\n") + "\n"
			}
		} else if f.inlineMap || f.sourceMap != "" {
			var sourceMap *rocketwind.SourceMap
			css, sourceMap, err = builder.BuildWithSourceMap(classes)
			if err == nil {
				css, sourceMap = banner.run(compiler.Banner(), css, sourceMap)
			}
			if err == nil && (f.minify || f.optimize) {
				css, sourceMap, err = optimizer.run(css, sourceMap)
			}
			if err == nil {
				if f.inlineMap {
					css += "\n" + sourceMap.Inline()
				} else {
					data, _ := json.Marshal(sourceMap)
					rawMap = string(data)
					outputBase := base
					if f.output != "-" {
						outputBase = filepath.Dir(f.output)
					}
					var url string
					url, err = filepath.Rel(outputBase, f.sourceMap)
					css += "\n" + sourceMap.Comment(filepath.ToSlash(url))
				}
			}
		} else {
			css, err = builder.Build(classes)
			if err == nil {
				css, _ = banner.run(compiler.Banner(), css, nil)
			}
			if err == nil && (f.minify || f.optimize) {
				css, _, err = optimizer.run(css, nil)
			}
		}
		if err != nil {
			return err
		}
		if written && css == lastCSS && rawMap == lastMap {
			return nil
		}
		// A watch destination can be retargeted without changing any dependency.
		if err := checkDestinations(protected, dependencies); err != nil {
			return err
		}
		if f.sourceMap != "" && (!written || rawMap != lastMap) {
			if err := outputFile(f.sourceMap, rawMap); err != nil {
				return err
			}
		}
		if !written || css != lastCSS {
			if f.output == "-" {
				_, err = io.WriteString(options.Stdout, css)
			} else {
				err = outputFile(f.output, css)
			}
		}
		if err != nil {
			return err
		}
		lastCSS, lastMap = css, rawMap
		written = true
		if !f.silent {
			fmt.Fprintf(options.Stderr, "Done in %s\n", formatNanoseconds(time.Since(start).Nanoseconds()))
		}
		return nil
	}
	if err := compile(); err != nil {
		return err
	}
	if err := emit(); err != nil {
		return err
	}
	if f.watch == "" {
		return nil
	}
	var closed <-chan struct{}
	if f.watch != "always" {
		done := make(chan struct{})
		closed = done
		go func() { io.Copy(io.Discard, options.Stdin); close(done) }()
	}
	ticker := time.NewTicker(f.poll)
	defer ticker.Stop()
	lastError := ""
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-closed:
			return nil
		case <-ticker.C:
			start := time.Now()
			var err error
			for name, old := range dependencies {
				if fileStamp(name) != old {
					err = compile()
					break
				}
			}
			if err == nil {
				err = emit()
			}
			if err != nil {
				if err.Error() != lastError {
					fmt.Fprintln(options.Stderr, formatError(err, options.Columns))
					if !f.silent {
						fmt.Fprintf(options.Stderr, "Done in %s\n", formatNanoseconds(time.Since(start).Nanoseconds()))
					}
					lastError = err.Error()
				}
			} else {
				lastError = ""
			}
		}
	}
}

func samePath(a, b string) bool {
	if a == "" || a == "-" || b == "" || b == "-" {
		return false
	}
	if a == b {
		return true
	}
	ai, ae := os.Stat(a)
	bi, be := os.Stat(b)
	if os.IsNotExist(ae) && os.IsNotExist(be) {
		ap, at := resolvedDestination(a)
		bp, bt := resolvedDestination(b)
		// On macOS EvalSymlinks can preserve different spellings of one directory.
		ai, ae = os.Stat(ap)
		bi, be = os.Stat(bp)
		return at == bt && (ap == bp || ae == nil && be == nil && os.SameFile(ai, bi))
	}
	return ae == nil && be == nil && os.SameFile(ai, bi)
}

// Resolve each link before interpreting the next "..". EvalSymlinks alone
// cannot follow a dangling link to a destination that does not exist yet.
func resolvedDestination(name string) (prefix, tail string) {
	parts := func(path string) []string {
		return strings.FieldsFunc(path[len(filepath.VolumeName(path)):], func(r rune) bool {
			return r == '/' || r == filepath.Separator
		})
	}
	cur := filepath.VolumeName(name) + string(filepath.Separator)
	pending := parts(name)
	hops := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		if info, err := os.Lstat(next); err == nil && info.Mode()&os.ModeSymlink != 0 && hops < 40 {
			if target, err := os.Readlink(next); err == nil {
				hops++
				if filepath.IsAbs(target) {
					cur = filepath.VolumeName(target) + string(filepath.Separator)
				}
				pending = append(parts(target), pending...)
				continue
			}
		}
		cur = next
	}
	// Normalize the existing prefix (including Windows short names). Keep
	// the missing tail separate so we can compare parents by file identity.
	for cur != filepath.Dir(cur) {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return real, tail
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = filepath.Dir(cur)
	}
	return cur, tail
}

func outputFile(name, css string) error {
	return outputFileUsing(name, css, func(dir, pattern string) (outputTemp, error) { return os.CreateTemp(dir, pattern) })
}

type outputTemp interface {
	io.Writer
	Name() string
	Chmod(os.FileMode) error
	Close() error
}

// Keep the temporary-file operations together so failures at any stage leave
// the last successful stylesheet intact. The creator also permits deterministic
// I/O failure tests without racing the real filesystem.
func outputFileUsing(name, css string, create func(string, string) (outputTemp, error)) error {
	if info, err := os.Lstat(name); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, err := filepath.EvalSymlinks(name); err == nil {
			name = target
		} else {
			return os.WriteFile(name, []byte(css), 0644)
		}
	}
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	file, err := create(filepath.Dir(name), ".rocketwind-*.css")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	mode := os.FileMode(0644)
	if info, err := os.Stat(name); err == nil {
		mode = info.Mode().Perm()
	}
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := io.WriteString(file, css); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), name)
}
