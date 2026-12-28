package manage

import (
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
)

const hereDocument = "--here-documents"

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

// shellLine is the first line of a script that sh or bash runs.
var shellLine = regexp.MustCompile(`^#![ \t]*(?:\S*/)?(?:env[ \t]+(?:-\S+[ \t]+)*)?(?:\S*/)?(?:ba)?sh(?:[ \t\r]|$)`)

// SeemsToNeed are the grants that the commands and scripts of a package at root seem to need. It is a search for text,
// so it can be wrong in both directions.
func SeemsToNeed(root string, pkg pkgformat.Package) []string {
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
	var addresses []string
	for _, component := range pkg.Components {
		switch component.Kind {
		case "hook", "portable-hook":
			for _, handler := range pkgformat.Handlers(pkg.Only(component)) {
				command := strings.Join(append([]string{handler.Command}, handler.Args...), " ")
				read(command)
				if parsed, err := url.Parse(handler.URL); err == nil && parsed.Host != "" {
					addresses = append(addresses, "--network "+parsed.Scheme+"://"+parsed.Host)
				}
				found[hereDocument] = found[hereDocument] || strings.Contains(command, "<<")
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
	readFiles(root, func(text string, script bool) {
		first, _, _ := strings.Cut(text, "\n")
		// A script of a shell can have any name, so each file with such a first line counts.
		found[hereDocument] = found[hereDocument] || shellLine.MatchString(first) && strings.Contains(text, "<<")
		if script {
			read(text)
		}
	})
	var result []string
	for _, h := range hints {
		for _, grant := range h.grants {
			if found[grant] && !slices.Contains(result, grant) {
				result = append(result, grant)
			}
		}
	}
	if !found["--network all"] {
		slices.Sort(addresses)
		result = append(result, slices.Compact(addresses)...)
	}
	if found[hereDocument] {
		result = append(result, hereDocument)
	}
	return result
}

// readFiles gives each file of the package, and whether it is a script by its name or its mode.
func readFiles(root string, read func(text string, script bool)) {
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
		if err != nil || info.Size() > scannedSize {
			return err
		}
		data, err := os.ReadFile(file)
		read(string(data), info.Mode()&0o111 != 0 || slices.Contains(scripts, filepath.Ext(file)))
		return err
	})
}

// printNeeds says what a package seems to need, for a person who thinks of the sandbox or of a mirrored home.
func printNeeds(out *Lines, root string, pkg pkgformat.Package) {
	if NamesFixedPaths(root) {
		line(out, "  it %s", MirrorsHint)
	}
	if needs := SeemsToNeed(root, pkg); len(needs) > 0 {
		line(out, "  in the sandbox it seems to need: %s", strings.Join(needs, " "))
	}
}
