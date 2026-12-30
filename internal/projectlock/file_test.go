package projectlock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectLockRejectsUnportableFields(t *testing.T) {
	const valid = `{"version":1,"sources":{},"rules":[],"roles":{"default":{"all":true,"write":true}},"grants":{},"views":{".":{"default":{"write":true}}}}`
	if _, err := Decode([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, changed := range []string{
		strings.Replace(valid, `"version":1`, `"version":1,"version":1`, 1),
		strings.Replace(valid, `"rules":[]`, `"rules":[{"name":"r","directory":".","global":true}]`, 1),
		strings.Replace(valid, `"rules":[]`, `"rules":[{"name":"r","directory":".","env":{"SECRET":"private-value"}}]`, 1),
		strings.Replace(valid, `"rules":[]`, `"rules":[{"name":"r","directory":"/private-value"}]`, 1),
		strings.Replace(valid, `"rules":[]`, `"rules":[{"name":"r","directory":"../private-value"}]`, 1),
		strings.Replace(valid, `"sources":{}`, `"sources":{"garden":{"origin":"https://user:private-value@example.invalid"}}`, 1),
	} {
		if _, err := Decode([]byte(changed)); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("unsafe project lock supported or echoed: %v", err)
		}
	}
}

func TestProjectLockPathCannotFollowSymlinkOutside(t *testing.T) {
	root, err := Root(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePath(root, "link"); err == nil {
		t.Fatal("a symlink escaped the project")
	}
}

func TestProjectLockPreservesDefaultAndEmptyPackageSelections(t *testing.T) {
	for _, selection := range []string{"null", "[]"} {
		input := `{"version":1,"sources":{"garden":{"local":"garden","digest":"` + strings.Repeat("a", 64) +
			`","commits":[{"commit":"` + strings.Repeat("b", 40) + `"}],"chosen":` + selection +
			`}},"rules":[],"roles":{"default":{"all":true,"write":true}},"grants":{},"views":{".":{"default":{"write":true}}}}`
		before, err := Decode([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		data, err := before.Encode()
		if err != nil {
			t.Fatal(err)
		}
		after, err := Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := after.Sources["garden"].Chosen; (got == nil) != (selection == "null") || len(got) != 0 {
			t.Fatalf("selection %s changed to %#v", selection, got)
		}
	}
}
