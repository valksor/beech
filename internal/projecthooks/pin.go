package projecthooks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
)

// Pin is what an approval holds of one hook.
type Pin = config.PinnedHook

// projectReference is how a command names the project folder.
var projectReference = regexp.MustCompile(`\$(?:\{CLAUDE_PROJECT_DIR\}|CLAUDE_PROJECT_DIR\b)`)

// pieces splits a word also inside of quotes and at "=", so that a nested command and an option name their files.
func pieces(word string) []string {
	return strings.FieldsFunc(word, func(c rune) bool { return strings.ContainsRune(" \t\r\n;|&<>()\"'`=", c) })
}

// commandWords are the words of a command of a shell, or the command and its arguments.
func commandWords(command string, args []string) []string {
	if args == nil {
		return pkgformat.ShellWords(command)
	}
	return slices.Concat([]string{command}, args)
}

// scriptName is the base of the first file that the command names below the project folder.
func scriptName(command string, args []string) string {
	for _, word := range commandWords(command, args) {
		if at := projectReference.FindStringIndex(word); at != nil {
			if rest := word[at[1]:]; len(rest) > 1 && pkgformat.ValidName(filepath.Base(rest)) {
				return filepath.Base(rest)
			}
		}
	}
	return ""
}

// files are the digests of the plain files of the project that the command names, after the folder is filled in.
func files(directory, command string, args []string) map[string]string {
	result := map[string]string{}
	words := commandWords(command, args)
	for _, word := range slices.Clone(words) {
		words = append(words, pieces(word)...)
	}
	for _, word := range words {
		word = projectReference.ReplaceAllLiteralString(word, directory)
		if word == "" || strings.ContainsRune(word, 0) {
			continue
		}
		if !filepath.IsAbs(word) {
			word = filepath.Join(directory, word)
		}
		name, err := filepath.Rel(directory, filepath.Clean(word))
		if err != nil || !filepath.IsLocal(name) || name == "." {
			continue
		}
		if digest, ok := fileDigest(filepath.Join(directory, name)); ok {
			result[filepath.ToSlash(name)] = digest
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

// fileDigest is that of a plain file. A file that cannot be read has its own mark, which is no digest of content.
func fileDigest(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "unreadable", true
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return "unreadable", true
	}
	return hex.EncodeToString(hash.Sum(nil)), true
}

// pin is what an approval of the hook holds now.
func pin(directory, event, matcher string, declaration jsontext.Value, handler pkgformat.Handler) Pin {
	declared := declaration.Clone()
	// reason: a declaration that cannot be made canonical keeps its own bytes, which a change still changes
	_ = declared.Canonicalize(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	does := handler.Sends()
	if does == "" {
		does = strings.Join(append([]string{handler.Command}, handler.Args...), " ")
	}
	return Pin{
		Event: event, Matcher: matcher, Command: does,
		Digest: sum([]byte(event + "\x00" + matcher + "\x00" + string(declared))),
		Files:  files(directory, handler.Command, handler.Args),
	}
}

// Approved reports whether the approval holds the hook as it is now, with its files.
func Approved(approval *config.Approval, h Hook) bool {
	return approval != nil && slices.ContainsFunc(approval.Hooks, func(p Pin) bool {
		return p.Digest == h.Pin.Digest && maps.Equal(p.Files, h.Pin.Files)
	})
}

// Approval is what a yes of a person holds.
func Approval(hooks []Hook) *config.Approval {
	result := &config.Approval{}
	for _, h := range hooks {
		result.Hooks = append(result.Hooks, h.Pin)
	}
	return result
}

// Text names a pinned hook for a person.
func Text(p Pin) string {
	if p.Matcher != "" {
		return p.Event + " on " + p.Matcher + ": " + p.Command
	}
	return p.Event + ": " + p.Command
}

// Differences say what an approval of the hooks would change.
func Differences(approval *config.Approval, hooks []Hook) []string {
	var old []Pin
	if approval != nil {
		old = approval.Hooks
	}
	var result []string
	for _, h := range hooks {
		i := slices.IndexFunc(old, func(p Pin) bool { return p.Digest == h.Pin.Digest })
		if i < 0 {
			result = append(result, "new or changed hook: "+Text(h.Pin))
			continue
		}
		names := slices.AppendSeq(slices.Collect(maps.Keys(old[i].Files)), maps.Keys(h.Pin.Files))
		slices.Sort(names)
		for _, name := range slices.Compact(names) {
			if old[i].Files[name] != h.Pin.Files[name] {
				result = append(result, "changed file "+name+" of the hook "+Text(h.Pin))
			}
		}
	}
	for _, p := range old {
		if !slices.ContainsFunc(hooks, func(h Hook) bool { return h.Pin.Digest == p.Digest }) {
			result = append(result, "removed hook: "+Text(p))
		}
	}
	return result
}
