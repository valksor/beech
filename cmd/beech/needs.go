package main

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
)

// scannedSize is the most that is read of one script.
const scannedSize = 256 << 10

// hint is a sign in the text of a package that it needs grants in the sandbox.
type hint struct {
	grants []string
	found  *regexp.Regexp
}

// wordOfShell matches a word where a shell or a list of arguments has the name of a program.
func wordOfShell(names string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)(?:^|[\s;&|("'` + "`" + `])(?:` + names + `)(?:[ \t"')]|$)`)
}

var hints = []hint{
	{[]string{"--git", "--network all"}, wordOfShell("git|gh")},
	{[]string{"--network all"}, wordOfShell("curl|wget")},
	{[]string{"--network all"}, regexp.MustCompile(
		`\bimport (?:requests|httpx|aiohttp|urllib)\b|\bfrom (?:requests|httpx|aiohttp|urllib)\b|` +
			`\bfetch\(|["'](?:axios|got|node-fetch|undici|node:https?)["']|["']net/http["']`)},
	{[]string{"--program claude"}, wordOfShell("claude")},
	{[]string{"--program codex"}, wordOfShell("codex")},
	{[]string{"--read ~/.claude"}, regexp.MustCompile(
		`(?:~|\$HOME|\$\{HOME\})/\.claude\b|(?:homedir\(\)|Path\.home\(\))[^\n]{0,40}\.claude\b`)},
}

var scripts = []string{".sh", ".bash", ".zsh", ".py", ".js", ".mjs", ".cjs", ".ts", ".rb"}

// seemsToNeed are the grants that the commands and scripts of a package at root seem to need. It is a search for text,
// so it can be wrong in both directions.
func seemsToNeed(root string, pkg pkgformat.Package) []string {
	found := map[string]bool{}
	read := func(text string) {
		for _, h := range hints {
			if h.found.MatchString(text) {
				for _, grant := range h.grants {
					found[grant] = true
				}
			}
		}
	}
	for _, component := range pkg.Components {
		switch component.Kind {
		case "hook", "portable-hook":
			for _, handler := range pkgformat.Handlers(pkgformat.Package{
				Layout: pkg.Layout, Components: []pkgformat.Component{component},
			}) {
				read(strings.Join(append([]string{handler.Command}, handler.Args...), " "))
			}
		case pkgformat.KindServer:
			definition, err := servers.Read(component, pkg.Layout)
			if err != nil {
				continue // reason: a server that cannot be read is listed as broken and does not start
			}
			read(strings.Join(append([]string{definition.Command}, definition.Args...), " "))
			read(definition.HeadersHelper)
			// A helper of an address asks a service for a login.
			if definition.HeadersHelper != "" && definition.URL != "" {
				found["--network all"] = true
			}
		}
	}
	// reason: a file that cannot be read gives no hint, and the list is only a hint
	_ = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && (entry.Name() == "node_modules" || entry.Name() == ".git"):
			return fs.SkipDir
		case !entry.Type().IsRegular():
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > scannedSize ||
			info.Mode()&0o111 == 0 && !slices.Contains(scripts, filepath.Ext(file)) {
			return err
		}
		data, err := os.ReadFile(file)
		read(string(data))
		return err
	})
	var result []string
	for _, h := range hints {
		for _, grant := range h.grants {
			if found[grant] && !slices.Contains(result, grant) {
				result = append(result, grant)
			}
		}
	}
	return result
}

// printNeeds says what a package seems to need, for a person who thinks of the sandbox.
func printNeeds(out io.Writer, root string, pkg pkgformat.Package) {
	if needs := seemsToNeed(root, pkg); len(needs) > 0 {
		line(out, "  in the sandbox it seems to need: %s", strings.Join(needs, " "))
	}
}
