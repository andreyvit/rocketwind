package rocketwind

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ScanFS scans text assets in embedded or virtual filesystems without reading
// the host filesystem. It applies Tailwind's default file exclusions, including
// binary assets, CSS, lockfiles and dependency directories. Sources configured
// for disk scanning do not apply. Results include all previously seen candidates.
func (s *Scanner) ScanFS(filesystems ...fs.FS) ([]string, error) {
	batch := scanBatch{scanner: s}
	err := s.scanFS(&batch, filesystems)
	batch.finish()
	if err != nil {
		return nil, err
	}
	return s.sortedCandidates(), nil
}

func (s *Scanner) scanFS(batch *scanBatch, filesystems []fs.FS) error {
	for _, files := range filesystems {
		err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path.Ext(name) == ".css" || scanIgnoreMatch(scanDefaultIgnores, name, entry.IsDir()) == 1 {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			data, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			s.addContent(Content{Text: string(data), Extension: strings.TrimPrefix(path.Ext(name), ".")}, true, nil, batch)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Scan returns sorted candidates from the compiler's sources inside FS.
// Base is the slash-separated default search directory, relative to FS.
// Each call starts fresh and reports each file read once to OnDependency.
func (f Filesystem) Scan(c *Compiler, base string) ([]string, error) {
	if f.FS == nil {
		return nil, fmt.Errorf("Filesystem.Scan requires FS; use Compiler.NewScanner for disk scanning")
	}
	if c == nil {
		return nil, fmt.Errorf("Filesystem.Scan requires a compiler")
	}
	if base == "" {
		base = "."
	}
	v := virtualScan{files: f, dirs: map[string]*virtualDir{}}
	v.scanner.compatibility = c.config.Compatibility
	v.scanner.candidates = map[string]bool{}
	for _, source := range c.scanSources(base) {
		patterns, err := Expand(source.Pattern)
		if err != nil {
			return nil, err
		}
		for _, pattern := range patterns {
			root := path.Clean(filepath.ToSlash(source.Base))
			pattern = filepath.ToSlash(pattern)
			name := path.Join(root, pattern)
			if !virtualPath(root) || !virtualPath(pattern) || !fs.ValidPath(name) {
				if source.Negated {
					continue
				}
				return nil, fmt.Errorf("source %q from %q must stay within FS", pattern, root)
			}
			if err := v.source(root, path.Clean(pattern), source.Negated); err != nil {
				return nil, err
			}
		}
	}
	s := &v.scanner
	s.sources, s.rules = scanSourceRules(s.sources)
	batch := scanBatch{scanner: s}
	for _, src := range s.sources {
		if src.kind != "ignored" {
			if err := v.walk(src.base, &batch); err != nil {
				batch.finish()
				return nil, err
			}
		}
	}
	batch.finish()
	return s.sortedCandidates(), nil
}

func virtualPath(name string) bool {
	return !path.IsAbs(name) && !strings.Contains(name, "\\") && !(len(name) >= 2 && name[1] == ':')
}

type virtualScan struct {
	files   Filesystem
	scanner Scanner
	dirs    map[string]*virtualDir
}
type virtualDir struct {
	entries []fs.DirEntry
	rules   scanDiskRules
	walked  bool
}

// Resolve static components one directory at a time so even an explicit
// source cannot cause an FS implementation to follow a symlink.
func (v *virtualScan) source(root, name string, negative bool) error {
	// Resolve parent references before interpreting any glob characters.
	for name == ".." || strings.HasPrefix(name, "../") {
		root = path.Dir(root)
		_, name, _ = strings.Cut(name, "/")
	}
	if root == "." {
		root = ""
	}
	base := ""
	external := false
	if name == "." || name == "" {
		name = "**/*"
	}
	for {
		literal := root != ""
		part, rest, _ := strings.Cut(name, "/")
		if literal {
			part, root, _ = strings.Cut(root, "/")
			rest = name
		} else if strings.Contains(part, "*") {
			break
		}
		dir, err := v.directory(base)
		if err != nil {
			return err
		}
		i, ok := slices.BinarySearchFunc(dir.entries, part, func(e fs.DirEntry, p string) int { return strings.Compare(e.Name(), p) })
		if !ok {
			if !literal && strings.ContainsAny(part, "?[") {
				break
			}
			return nil
		}
		entry := dir.entries[i]
		if !entry.IsDir() {
			if rest != "" || !entry.Type().IsRegular() {
				return nil
			}
			break
		}
		base = path.Join(base, part)
		external = external || slices.Contains(scanIgnoredDirectories, part) || scanIgnoreMatch(dir.rules.git, base, true) == 1
		name = rest
		if name == "" {
			name = "**/*"
		}
	}
	kind := "pattern"
	if negative {
		kind = "ignored"
	} else if name == "**/*" {
		kind = "auto"
		if external {
			kind = "external"
		}
	}
	v.scanner.sources = append(v.scanner.sources, scannedSource{base, "/" + name, kind, newScanGlob(name)})
	return nil
}

func (v *virtualScan) directory(base string) (*virtualDir, error) {
	if d := v.dirs[base]; d != nil {
		return d, nil
	}
	entries, err := fs.ReadDir(v.files.FS, path.Clean(base))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	d := &virtualDir{entries: entries}
	v.dirs[base] = d
	if base != "" {
		parent, _ := path.Split(base)
		d.rules = v.dirs[strings.TrimSuffix(parent, "/")].rules
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			d.rules.git = nil
		}
		if !e.Type().IsRegular() || e.Name() != ".gitignore" && e.Name() != ".ignore" {
			continue
		}
		name := path.Join(base, e.Name())
		data, err := v.files.read(name)
		if err != nil {
			return nil, err
		}
		rules := &d.rules.git
		if e.Name() == ".ignore" {
			rules = &d.rules.ignore
		}
		*rules = append(slices.Clone(*rules), newScanIgnores(base, string(data), false)...)
	}
	return d, nil
}

func (v *virtualScan) walk(base string, batch *scanBatch) error {
	d, err := v.directory(base)
	if err != nil {
		return err
	}
	if d.walked {
		return nil
	}
	d.walked = true
	for _, e := range d.entries {
		name := path.Join(base, e.Name())
		if e.Name() == ".git" || e.Name() == ".gitignore" || e.Name() == ".ignore" || v.scanner.ignored(name, e.IsDir(), d.rules) {
			continue
		}
		if e.IsDir() {
			if err := v.walk(name, batch); err != nil {
				return err
			}
		} else if e.Type().IsRegular() && v.scanner.accepts(name) {
			data, err := v.files.read(name)
			if err != nil {
				return err
			}
			ext := strings.TrimPrefix(path.Ext(name), ".")
			v.scanner.addText(Preprocess(string(data), ext), ext, true, nil, batch)
		}
	}
	return nil
}
