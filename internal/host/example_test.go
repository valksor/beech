package host

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var (
	durations = regexp.MustCompile(`"duration_ms":\d+`)
	revisions = regexp.MustCompile(`"revision":"[0-9a-f]{40}"`)
	folders   = regexp.MustCompile(`Folder of this skill: [^\\]+`)
)

// TestExampleOfTheDocumentation runs the complete example of docs/hosts.md, so that the page stays true.
func TestExampleOfTheDocumentation(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "docs", "hosts.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(page), "```jsonl example\n")
	example, _, closed := strings.Cut(after, "```")
	if !found || !closed {
		t.Fatal("the page has no example")
	}
	w := newWorld(t)
	host := silent(t)
	handle, key := "bs_HANDLE", "bk_KEY"
	requests := 0
	for line := range strings.Lines(example) {
		line = strings.TrimSpace(line)
		text, isRequest := strings.CutPrefix(line, "> ")
		if isRequest {
			requests++
			text = strings.ReplaceAll(text, "/home/ann/garden", w.dir)
			host.write(strings.NewReplacer("bs_HANDLE", handle, "bk_KEY", key).Replace(text))
			continue
		}
		want, isAnswer := strings.CutPrefix(line, "< ")
		if !isAnswer {
			t.Fatalf("a line of the example: %q", line)
		}
		got := host.read()
		if found, ok := got.Result["handle"].(string); ok {
			handle, key = found, got.Result["key"].(string)
		}
		actual := strings.NewReplacer(handle, "bs_HANDLE", key, "bk_KEY").Replace(got.raw)
		actual = revisions.ReplaceAllString(durations.ReplaceAllString(actual, `"duration_ms":0`), `"revision":"REVISION"`)
		if strings.Contains(want, `"status":"prompt"`) {
			actual = folders.ReplaceAllString(actual, "Folder of this skill: FOLDER")
		}
		if !reflect.DeepEqual(parsed(t, actual), parsed(t, durations.ReplaceAllString(want, `"duration_ms":0`))) {
			t.Errorf("request %d: the page says\n%s\nand Beech answers\n%s", requests, want, actual)
		}
	}
	if requests != 9 {
		t.Errorf("%d requests", requests)
	}
}

func parsed(t *testing.T, text string) any {
	t.Helper()
	var result any
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return result
}
