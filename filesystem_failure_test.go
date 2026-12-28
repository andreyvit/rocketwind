package rocketwind

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFilesystemUnreadableDependencies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod cannot deny read access on Windows")
	}
	root := t.TempDir()
	for _, name := range []string{"theme.css", "theme.json"} {
		path := filepath.Join(root, name)
		writeTestSource(t, path, "{}")
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
	}
	fs := Filesystem{}
	if _, err := fs.LoadStylesheet("./theme.css", root); !os.IsPermission(err) {
		t.Fatalf("stylesheet: %v", err)
	}
	if _, err := fs.LoadModule("./theme.json", root, "config"); !os.IsPermission(err) {
		t.Fatalf("configuration: %v", err)
	}
}

func TestFilesystemUnavailableWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	writeTestSource(t, filepath.Join(root, "theme.css"), ".a{color:red}")
	cwd := filepath.Join(root, "removed")
	if err := os.Mkdir(cwd, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	unavailable := os.IsPermission
	switch runtime.GOOS {
	case "windows":
		t.Skip("Windows locks the working directory")
	case "linux":
		// Linux can still resolve a directory without search permission.
		if err := os.Remove(cwd); err != nil {
			t.Fatal(err)
		}
		unavailable = os.IsNotExist
	default:
		if err := os.Chmod(cwd, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(cwd, 0755)
	}
	for _, pair := range [][2]string{{".", root}, {root, "."}} {
		if _, err := RewriteURLs(".a { background:url(a.png) }", pair[0], pair[1]); !unavailable(err) {
			t.Fatalf("relative URL directories: %v", err)
		}
	}
	if _, err := (Filesystem{}).LoadStylesheet("./theme.css", ""); !unavailable(err) {
		t.Fatalf("relative load: %v", err)
	}
	if _, err := (Filesystem{Root: "."}).LoadStylesheet("./theme.css", root); !unavailable(err) {
		t.Fatalf("relative asset root: %v", err)
	}
}
