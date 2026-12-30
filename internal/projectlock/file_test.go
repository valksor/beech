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
