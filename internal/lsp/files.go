package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/valksor/beech/internal/catalog"
)

const (
	// maxFile is the largest file that a server gets.
	maxFile = 8 << 20
	// maxWatched is how many files of a project Beech looks at for changes.
	maxWatched = 20_000
)

// The kinds of a change of a file in the protocol.
const (
	fileCreated = 1
	fileChanged = 2
	fileDeleted = 3
)

func uriOf(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

// pathOf is the path of a URI. Servers escape in different ways, so paths are compared and not URIs.
func pathOf(uri string) (string, bool) {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Path == "" {
		return "", false
	}
	return filepath.Clean(parsed.Path), true
}

// File is one file of the project.
type File struct {
	// Path has no links, and Name is what a person sees: the path in the project.
	Path, Name, Text string
}

// Open reads a file of the project, and refuses one that a link takes out of it.
func Open(project, name string) (_ File, err error) {
	if name == "" {
		return File{}, errors.New("give the file")
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(project, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return File{}, fmt.Errorf("find the file %q: %w", name, err)
	}
	outside := fmt.Errorf("the file %q is not in the project directory %q", name, project)
	if !catalog.Contains(project, resolved) {
		return File{}, outside
	}
	inside, err := filepath.Rel(project, resolved)
	if err != nil || !filepath.IsLocal(inside) {
		return File{}, outside
	}
	// Through the folder, so that a link that is made after the check does not count.
	root, err := os.OpenRoot(project)
	if err != nil {
		return File{}, fmt.Errorf("open the project: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	info, err := root.Stat(inside)
	if err != nil {
		return File{}, fmt.Errorf("open the file %q: %w", name, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return File{}, fmt.Errorf("%q is not a file of at most %d MB", name, maxFile>>20)
	}
	file, err := root.Open(inside)
	if err != nil {
		return File{}, fmt.Errorf("open the file %q: %w", name, err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return File{}, fmt.Errorf("read the file %q: %w", name, err)
	}
	return File{Path: resolved, Name: inside, Text: strings.ToValidUTF8(string(data), "\uFFFD")}, nil
}

// line is the text of a line, which counts from 1.
func (f File) line(number int) (string, bool) {
	at := 1
	for text := range strings.SplitSeq(f.Text, "\n") {
		if at == number {
			return strings.TrimSuffix(text, "\r"), true
		}
		at++
	}
	return "", false
}

// place is the position that a query means: a column, which counts from 1, or the name on the line.
func (f File) place(q Query) (position, error) {
	text, ok := f.line(q.Line)
	switch {
	case !ok:
		return position{}, fmt.Errorf("%s has no line %d: lines count from 1", f.Name, q.Line)
	case q.Symbol != "":
		before, _, found := strings.Cut(text, q.Symbol)
		if !found {
			return position{}, fmt.Errorf("line %d of %s has no %q", q.Line, f.Name, q.Symbol)
		}
		return position{q.Line - 1, units(before)}, nil
	case q.Column < 1 || q.Column > units(text)+1:
		return position{}, fmt.Errorf("give the symbol on line %d, or its column, which counts from 1", q.Line)
	}
	return position{q.Line - 1, q.Column - 1}, nil
}

// units is the length of a text as the protocol counts it.
func units(text string) int {
	count := 0
	for _, letter := range text {
		count += max(utf16.RuneLen(letter), 1)
	}
	return count
}

// stamp shows that a file changed.
type stamp struct {
	time time.Time
	size int64
}

// watched are the files of the project, or nil when it has too many. Hidden folders and installed packages do not
// count.
func watched(ctx context.Context, project string) (map[string]stamp, error) {
	found := map[string]stamp{}
	tooMany := errors.New("too many")
	err := filepath.WalkDir(project, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return nil //nolint:nilerr // reason: a folder that cannot be read has nothing to tell
		case entry.IsDir() && path != project && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules"):
			return filepath.SkipDir
		case !entry.Type().IsRegular():
			return nil
		case len(found) == maxWatched:
			return tooMany
		}
		if info, err := entry.Info(); err == nil { // reason: a file that is gone now does not count
			found[path] = stamp{info.ModTime(), info.Size()}
		}
		return nil
	})
	if errors.Is(err, tooMany) {
		return nil, nil
	}
	return found, err
}

type change struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

// changes are what differs between two looks. Nothing is known without one of them.
func changes(before, now map[string]stamp) []change {
	if before == nil || now == nil {
		return nil
	}
	var result []change
	for _, path := range slices.Sorted(maps.Keys(now)) {
		if old, ok := before[path]; !ok {
			result = append(result, change{uriOf(path), fileCreated})
		} else if old != now[path] {
			result = append(result, change{uriOf(path), fileChanged})
		}
	}
	for _, path := range slices.Sorted(maps.Keys(before)) {
		if _, ok := now[path]; !ok {
			result = append(result, change{uriOf(path), fileDeleted})
		}
	}
	return result
}
