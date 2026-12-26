package rocketwind

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUpstreamAssetURLs(t *testing.T) {
	data, err := os.ReadFile("testdata/upstream/urls.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ CSS, Base, Root, Result string }
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 {
		t.Fatalf("got %d calls, want 2", len(cases))
	}
	for _, tt := range cases {
		got, err := RewriteURLs(tt.CSS, tt.Base, tt.Root)
		if err != nil || got != tt.Result {
			t.Fatalf("%v\ngot:\n%s\nwant:\n%s", err, got, tt.Result)
		}
	}
}

func TestFilesystemStylesheetsAndModules(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"src/index.css":                     `@import "tailwindcss/utilities"; @import "../components/card"; @import "ui/colors"; @config "../theme.json"; @plugin "@tailwindcss/forms" {strategy:"class";}`,
		"components/card.css":               `.card {background:url(./card.png)}`,
		"node_modules/ui/package.json":      `{"exports":{"./colors":{"style":"./styles/colors.css"}}}`,
		"node_modules/ui/styles/colors.css": `@theme {--color-brand: red;}`,
		"theme.json":                        `{"theme":{"extend":{"spacing":{"big":"27rem"}}}}`,
	}
	for name, text := range files {
		writeTestSource(t, filepath.Join(root, name), text)
	}
	var dependencies []string
	fs := Filesystem{Root: filepath.Join(root, "src"), OnDependency: func(path string) { dependencies = append(dependencies, path) }}
	sheet, err := fs.LoadStylesheet("./index.css", filepath.Join(root, "src"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Compile(sheet.Content, Config{Base: sheet.Base, LoadStylesheet: fs.LoadStylesheet, LoadModule: fs.LoadModule})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"text-brand", "p-big", "form-input"})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"url(../components/card.png)", "27rem", ".text-brand", ".form-input"} {
		if !strings.Contains(css, text) {
			t.Fatalf("missing %s:\n%s", text, css)
		}
	}
	for name := range files {
		path, _ := filepath.EvalSymlinks(filepath.Join(root, name))
		if !slices.Contains(dependencies, path) {
			t.Errorf("missing dependency %s", name)
		}
	}
	fs.Modules = map[string]Module{"custom": {Theme: map[string]string{"--color-brand": "blue"}}}
	module, err := fs.LoadModule("custom", root, "config")
	if err != nil || module.Theme["--color-brand"] != "blue" {
		t.Fatal(module, err)
	}
	for _, input := range []struct{ id, kind string }{{"missing.json", "config"}, {"test.js", "config"}, {"test.js", "plugin"}} {
		if _, err := fs.LoadModule(input.id, root, input.kind); err == nil {
			t.Fatal(input)
		}
	}
	writeTestSource(t, filepath.Join(root, "invalid.json"), "{")
	if _, err := fs.LoadModule("./invalid.json", root, "config"); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	if _, err := fs.LoadStylesheet("./absent.css", root); err == nil {
		t.Fatal("missing import accepted")
	}
}

func writeTestSource(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestStylesheetPackageResolution(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"local.css":                              "local",
		"folder/index.css":                       "folder",
		"node_modules/plain/index.css":           "plain",
		"node_modules/styled/package.json":       `{"style":"./css/style.css"}`,
		"node_modules/styled/css/style.css":      "styled",
		"node_modules/@scope/ui/package.json":    `{"exports":{".":{"style":"./style.css"},"./colors/*":[false,{"style":"./colors/*.css"}],"./hidden":null}}`,
		"node_modules/@scope/ui/style.css":       "scoped",
		"node_modules/@scope/ui/colors/blue.css": "blue",
		"node_modules/ordered/package.json":      `{"exports":{"default":"./default.css","style":"./style.css"}}`,
		"node_modules/ordered/default.css":       "default",
		"node_modules/ordered/style.css":         "style",
		"node_modules/loop/package.json":         `{"style":"."}`,
		"node_modules/broken/package.json":       "{",
		"node_modules/broken/index.css":          "broken",
	} {
		writeTestSource(t, filepath.Join(root, name), text)
	}
	fs := Filesystem{}
	for id, want := range map[string]string{"./local": "local", "local": "local", filepath.Join(root, "local.css"): "local", "./folder": "folder", "plain": "plain", "styled": "styled", "@scope/ui": "scoped", "@scope/ui/colors/blue": "blue", "ordered": "default", "broken": "broken"} {
		sheet, err := fs.LoadStylesheet(id, root)
		if err != nil || sheet.Content != want {
			t.Errorf("%s: %+v %v", id, sheet, err)
		}
	}
	for _, id := range []string{"loop", "@scope/ui/hidden", "@scope/ui/unknown"} {
		if _, err := fs.LoadStylesheet(id, root); err == nil {
			t.Fatal(id)
		}
	}
	if _, err := fs.read(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing file read")
	}
}

func TestJSONGoPlugins(t *testing.T) {
	root := t.TempDir()
	writeTestSource(t, filepath.Join(root, "theme.json"), `{"presets":[{"plugins":["@tailwindcss/line-clamp"]}],"plugins":["@tailwindcss/forms","custom"]}`)
	fs := Filesystem{Modules: map[string]Module{"custom": {Theme: map[string]string{"--color-brand": "red"}, Legacy: ConfigObject{{"theme", ConfigObject{{"extend", ConfigObject{{"spacing", ConfigObject{{"special", "42rem"}}}}}}}}, Plugins: []Plugin{func(api *PluginAPI) error {
		return api.AddUtilities([]*Node{{Kind: "rule", Name: ".custom", Nodes: declarations("color", "blue")}})
	}}}}}
	c, err := Compile(`@config "./theme.json"; @tailwind utilities;`, Config{Base: root, LoadModule: fs.LoadModule})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"form-input", "line-clamp-2", "custom", "bg-brand", "p-special"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".form-input {", ".line-clamp-2 {", ".custom {", "background-color: red", "42rem"} {
		if !strings.Contains(css, want) {
			t.Fatalf("missing %s", want)
		}
	}
	fs.Modules["failure"] = Module{Configure: func(map[string]any) (Plugin, error) { return nil, errors.New("bad options") }}
	for _, body := range []string{`{"plugins":42}`, `{"plugins":[{}]}`, `{"plugins":["missing"]}`, `{"plugins":["failure"]}`, `{"presets":[{"plugins":["missing"]}]}`} {
		writeTestSource(t, filepath.Join(root, "theme.json"), body)
		if _, err := fs.LoadModule("./theme.json", root, "config"); err == nil {
			t.Fatal(body)
		}
	}
}

func TestPublishedStylesheetImports(t *testing.T) {
	for _, tc := range []struct{ id, font string }{
		{"tailwindcss", `"Liberation Mono",`},
		{"tailwindcss/index.css", `"Liberation Mono",`},
		{"tailwindcss/theme.css", `'Liberation Mono',`},
		{"tailwindcss/preflight.css", `'Liberation Mono',`},
	} {
		sheet, err := (Filesystem{}).LoadStylesheet(tc.id, ".")
		if err != nil || !strings.Contains(sheet.Content, tc.font) {
			t.Errorf("import %q: got %v, expected %s in stylesheet", tc.id, err, tc.font)
		}
	}
}

func TestPublishedIndexUnoptimizedOutput(t *testing.T) {
	c, err := Compile(`@import "tailwindcss";`, Config{})
	if err != nil {
		t.Fatal(err)
	}
	css, err := c.Build([]string{"font-sans", "font-mono", "p-4"})
	if err != nil {
		t.Fatal(err)
	}
	if css != publishedIndexUnoptimized {
		t.Fatalf("unoptimized published index output differs\ngot:\n%s\nwant:\n%s", css, publishedIndexUnoptimized)
	}
}

// Captured from tailwindcss@4.3.4 compile().build(), without its license banner.
const publishedIndexUnoptimized = `@layer theme, base, components, utilities;
@layer theme {
  :root, :host {
    --font-sans: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue",
      "Noto Sans", Arial, sans-serif, "Apple Color Emoji", "Segoe UI Emoji",
      "Segoe UI Symbol", "Noto Color Emoji";
    --font-mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono",
      "Courier New", monospace;
    --spacing: 0.25rem;
    --default-font-family: var(--font-sans);
    --default-mono-font-family: var(--font-mono);
  }
}
@layer base {
  *, ::after, ::before, ::backdrop, ::file-selector-button {
    box-sizing: border-box;
    margin: 0;
    padding: 0;
    border: 0 solid;
  }
  html, :host {
    line-height: 1.5;
    -webkit-text-size-adjust: 100%;
    tab-size: 4;
    font-family: var(--default-font-family, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", "Noto Sans", Arial, sans-serif, "Apple Color Emoji", "Segoe UI Emoji", "Segoe UI Symbol", "Noto Color Emoji");
    font-feature-settings: var(--default-font-feature-settings, normal);
    font-variation-settings: var(--default-font-variation-settings, normal);
    -webkit-tap-highlight-color: transparent;
  }
  hr {
    height: 0;
    color: inherit;
    border-top-width: 1px;
  }
  abbr:where([title]) {
    -webkit-text-decoration: underline dotted;
    text-decoration: underline dotted;
  }
  h1, h2, h3, h4, h5, h6 {
    font-size: inherit;
    font-weight: inherit;
  }
  a {
    color: inherit;
    -webkit-text-decoration: inherit;
    text-decoration: inherit;
  }
  b, strong {
    font-weight: bolder;
  }
  code, kbd, samp, pre {
    font-family: var(--default-mono-font-family, ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace);
    font-feature-settings: var(--default-mono-font-feature-settings, normal);
    font-variation-settings: var(--default-mono-font-variation-settings, normal);
    font-size: 1em;
  }
  small {
    font-size: 80%;
  }
  sub, sup {
    font-size: 75%;
    line-height: 0;
    position: relative;
    vertical-align: baseline;
  }
  sub {
    bottom: -0.25em;
  }
  sup {
    top: -0.5em;
  }
  table {
    text-indent: 0;
    border-color: inherit;
    border-collapse: collapse;
  }
  :-moz-focusring:where(:not(iframe)) {
    outline: auto;
  }
  progress {
    vertical-align: baseline;
  }
  summary {
    display: list-item;
  }
  ol, ul, menu {
    list-style: none;
  }
  img, svg, video, canvas, audio, iframe, embed, object {
    display: block;
    vertical-align: middle;
  }
  img, video {
    max-width: 100%;
    height: auto;
  }
  button, input, select, optgroup, textarea, ::file-selector-button {
    font: inherit;
    font-feature-settings: inherit;
    font-variation-settings: inherit;
    letter-spacing: inherit;
    color: inherit;
    border-radius: 0;
    background-color: transparent;
    opacity: 1;
  }
  :where(select:is([multiple], [size])) optgroup {
    font-weight: bolder;
  }
  :where(select:is([multiple], [size])) optgroup option {
    padding-inline-start: 20px;
  }
  ::file-selector-button {
    margin-inline-end: 4px;
  }
  ::placeholder {
    opacity: 1;
  }
  @supports (not (-webkit-appearance: -apple-pay-button))  or (contain-intrinsic-size: 1px) {
    ::placeholder {
      color: currentcolor;
      @supports (color: color-mix(in lab, red, red)) {
        color: color-mix(in oklab, currentcolor 50%, transparent);
      }
    }
  }
  textarea {
    resize: vertical;
  }
  ::-webkit-search-decoration {
    -webkit-appearance: none;
  }
  ::-webkit-date-and-time-value {
    min-height: 1lh;
    text-align: inherit;
  }
  ::-webkit-datetime-edit {
    display: inline-flex;
  }
  ::-webkit-datetime-edit-fields-wrapper {
    padding: 0;
  }
  ::-webkit-datetime-edit, ::-webkit-datetime-edit-year-field, ::-webkit-datetime-edit-month-field, ::-webkit-datetime-edit-day-field, ::-webkit-datetime-edit-hour-field, ::-webkit-datetime-edit-minute-field, ::-webkit-datetime-edit-second-field, ::-webkit-datetime-edit-millisecond-field, ::-webkit-datetime-edit-meridiem-field {
    padding-block: 0;
  }
  ::-webkit-calendar-picker-indicator {
    line-height: 1;
  }
  :-moz-ui-invalid {
    box-shadow: none;
  }
  button, input:where([type="button"], [type="reset"], [type="submit"]), ::file-selector-button {
    appearance: button;
  }
  ::-webkit-inner-spin-button, ::-webkit-outer-spin-button {
    height: auto;
  }
  [hidden]:where(:not([hidden="until-found"])) {
    display: none !important;
  }
}
@layer utilities {
  .p-4 {
    padding: calc(var(--spacing) * 4);
  }
  .font-mono {
    font-family: var(--font-mono);
  }
  .font-sans {
    font-family: var(--font-sans);
  }
}
`
