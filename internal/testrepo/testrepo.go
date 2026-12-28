// Package testrepo makes Git repositories for tests. Only tests import it.
package testrepo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/sourcecheck"
)

// ScanMarker lets a test commit request a warning or a refusal from the test scanner.
const ScanMarker = ".beech-test-scan"

// Only test binaries import testrepo. Their Git fixtures use a scanner with no external dependency.
func init() {
	sourcecheck.Scan = fixtureScan
}

func fixtureScan(ctx context.Context, root string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	markets := filepath.Join(root, "marketplaces")
	entries, err := os.ReadDir(markets)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		marker, err := os.ReadFile(filepath.Join(markets, entry.Name(), ScanMarker))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		switch strings.TrimSpace(string(marker)) {
		case "warn":
			return []string{"fixture scan warning"}, nil
		case "refuse":
			return nil, errors.New("fixture scan refused this source")
		default:
			return nil, errors.New("unknown fixture scan marker")
		}
	}
	return nil, nil
}

// Isolate keeps a test away from the real home folder and returns the Beech home, which does not exist yet.
func Isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	// Snapshots are read-only, so the folders must be opened again before the test removes them.
	t.Cleanup(func() {
		_ = filepath.WalkDir(home, func(name string, found fs.DirEntry, err error) error {
			if err == nil && found.IsDir() {
				return os.Chmod(name, 0o700)
			}
			return nil
		})
	})
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	beech := filepath.Join(home, "beech")
	t.Setenv("BEECH_HOME", beech)
	return beech
}

// Dir is a temporary folder with its links resolved, as Beech shows a directory.
func Dir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Read returns the content of a file, or nothing when it does not exist.
func Read(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// Git runs Git in dir and returns its output. input is its standard input.
func Git(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{
		"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid",
		"-c", "init.defaultBranch=main", "-c", "core.autocrlf=false",
		// A repository of a test needs no upkeep and need not outlive a power cut. Both take most of the time.
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.fsync=none",
	}, args...)...)
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_") {
			command.Env = append(command.Env, value)
		}
	}
	command.Env = append(command.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	command.Stdin = strings.NewReader(input)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(output))
}

// Write makes the files below dir.
func Write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Commit makes dir a repository, if it is none, and commits all its files.
func Commit(t *testing.T, dir string) {
	t.Helper()
	Git(t, dir, "", "init", "--quiet")
	Git(t, dir, "", "add", "--all", "--force")
	Git(t, dir, "", "commit", "--quiet", "--message", "test")
}

// New makes a repository with the files.
func New(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	Write(t, dir, files)
	Commit(t, dir)
	return dir
}

// Example makes a repository from testdata/example. The caller must be a package two folders below the root.
func Example(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "testdata", "example"))); err != nil {
		t.Fatal(err)
	}
	Commit(t, dir)
	return dir
}

// Market is the smallest marketplace with one package, "a", that has one skill.
func Market(name string) map[string]string {
	return map[string]string{
		".claude-plugin/marketplace.json": `{"name": "` + name + `", "plugins": [{"name": "a", "source": "./a"}]}`,
		"a/skills/s/SKILL.md":             "---\ndescription: one\n---\nText.\n",
	}
}
