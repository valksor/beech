package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

// fixed is open to every confined program. system.sb is not imported, because it opens account lookups.
const fixed = `(version 1)
(deny default)
(import "dyld-support.sb")
(allow syscall*)
(allow process-fork)
(allow process-exec)
(allow signal (target same-sandbox))
(allow process-info* (target same-sandbox))
(allow sysctl-read)
(allow file-read-metadata file-test-existence)
(allow file-read* file-test-existence file-map-executable (literal "/") (subpath "/usr") (subpath "/bin") (subpath "/sbin") (subpath "/System") (subpath "/Library/Apple") (subpath "/Library/Developer/CommandLineTools") (subpath "/private/etc") (subpath "/private/var/db/timezone") (subpath "/private/var/select"))
(allow file-read* file-write-data (literal "/dev/null") (literal "/dev/zero") (subpath "/dev/fd"))
(allow file-read* (literal "/dev/random") (literal "/dev/urandom") (literal "/dev/dtracehelper") (literal "/dev/autofs_nowait"))
(allow file-ioctl (literal "/dev/dtracehelper"))
`

// secretFiles stay closed, although they are in a system folder.
const secretFiles = `(deny file-read* (literal "/private/etc/master.passwd") (subpath "/private/etc/ssh"))
`

// outbound is the network of the grant "all": addresses, name lookup and the trust service of the system.
const outbound = `(allow network-outbound (remote ip "*:*"))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
(allow mach-lookup (global-name "com.apple.TrustEvaluationAgent") (global-name "com.apple.trustd.agent"))
`

// hereDocuments opens the files of the shell for here-documents. It writes them in /tmp only when it sees that folder
// as writable, and the rule for the folder alone opens no name in it.
const hereDocuments = `(allow file-write-data (literal "/private/tmp"))
(allow file-read* file-write* (require-all (regex #"^/private/tmp/sh-thd-[0-9]+$") (vnode-type REGULAR-FILE)))
`

// gitData matches Git data in any letter case.
const gitData = `(regex #"/\.[Gg][Ii][Tt](/|$)")`

// profile is the text of a profile. A path reaches it only as a parameter, never as part of the text.
type profile struct {
	text   strings.Builder
	params []string
}

// arguments are the start of the command line of the sandbox.
func (p *profile) arguments(program string) []string {
	result := []string{program, "-p", p.text.String()}
	for i, path := range p.params {
		result = append(result, "-D", "P"+strconv.Itoa(i)+"="+path)
	}
	return result
}

func (p *profile) param(path string) (string, error) {
	if !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl) {
		return "", fmt.Errorf("the path %q cannot be in a sandbox profile", path)
	}
	i := slices.Index(p.params, path)
	if i < 0 {
		i = len(p.params)
		p.params = append(p.params, path)
	}
	return `(param "P` + strconv.Itoa(i) + `")`, nil
}

// each writes one rule for each path. form has one "%s" for the parameter.
func (p *profile) each(form string, paths []string) error {
	for _, path := range paths {
		name, err := p.param(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&p.text, form+"\n", name)
	}
	return nil
}

// opened is what the profile of one start opens.
type opened struct {
	folders, files []string
	// write are folders that the program writes, and kept those of them that it cannot move or replace.
	write, kept []string
	// guarded are folders whose Git data stays closed, and unwritten those where it cannot change.
	guarded, unwritten []string
	// named are the paths as the program may name them, with their links.
	named []string
}

// build makes the profile of one start.
func build(command Command, limits Limits, private private) (*profile, error) {
	found, err := gather(command, limits, private)
	if err != nil {
		return nil, err
	}
	p := &profile{}
	p.text.WriteString(fixed)
	const read = "(allow file-read* file-test-existence file-map-executable "
	steps := []struct {
		form  string
		paths []string
	}{
		{read + "(subpath %s))", found.folders},
		{read + "(literal %s))", found.files},
		{"(deny file-read* (require-all (subpath %s) " + gitData + "))", found.guarded},
		{"(allow file-write* (subpath %s))", found.write},
		// Without this, a program could put a link in the place of a folder that the next start opens.
		{"(deny file-write-unlink (literal %s))", found.kept},
		{"(deny file-write* (require-all (subpath %s) " + gitData + "))", found.unwritten},
	}
	for _, step := range steps {
		if err := p.each(step.form, step.paths); err != nil {
			return nil, err
		}
	}
	p.text.WriteString(secretFiles)
	if limits.Grant.Network.All {
		p.text.WriteString(outbound)
	}
	if limits.Grant.HereDocuments {
		p.text.WriteString(hereDocuments)
	}
	return p, nil
}

func seatbeltAvailable() error {
	info, err := os.Stat(Program)
	if err != nil {
		return fmt.Errorf("the sandbox of the system is missing: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("the sandbox of the system is missing: %s is no program", Program)
	}
	return nil
}

// seatbelt makes the command line of the sandbox of macOS. The only address that it opens for origins is the proxy.
func (s *Started) seatbelt(command Command, limits Limits, private private) error {
	profile, err := build(command, limits, private)
	if err != nil {
		return err
	}
	if s.proxy != nil {
		fmt.Fprintf(&profile.text, "(allow network-outbound (remote ip \"localhost:%d\"))\n", s.proxy.port)
	}
	before := append(profile.arguments(Program), "--")
	s.Path, s.check = Program, append(slices.Clone(before), "/usr/bin/true")
	s.Args = slices.Concat(before, []string{command.Path}, command.Args[min(1, len(command.Args)):])
	return nil
}

func gather(command Command, limits Limits, private private) (result opened, err error) {
	g, err := newGuard(private.beech)
	if err != nil {
		return opened{}, err
	}
	// add takes a folder or a file of Beech or of the project, which is there or opens nothing.
	add := func(paths ...string) []string {
		var found []string
		for _, path := range paths {
			// An empty path would resolve to the working directory.
			if resolved, err := filepath.EvalSymlinks(path); err == nil && path != "" {
				found = append(found, resolved)
			}
		}
		return found
	}
	result.folders = add(append([]string{config.RuntimeDir(private.beech), limits.Root}, limits.Requires...)...)
	if result.named, err = named(command, limits); err != nil {
		return opened{}, err
	}
	for _, program := range append([]string{command.Found}, limits.Runtimes...) {
		if program != "" {
			folders, files := g.runtimeOf(program)
			result.folders, result.files = append(result.folders, folders...), append(result.files, files...)
		}
	}
	for _, program := range add(limits.Programs...) {
		if folder := filepath.Dir(program); g.refuse(folder) == nil {
			result.folders = append(result.folders, folder)
		} else if g.refuse(program) == nil {
			result.files = append(result.files, program)
		}
	}

	read, write, err := g.granted(limits, private)
	if err != nil {
		return opened{}, err
	}
	own := []string{private.data, private.home, private.temporary.path}
	result.write = slices.Concat(own, write)
	// The temporary folder is new at each start, so nothing looks for it again.
	result.kept = slices.Concat([]string{private.data, private.home}, write)
	result.folders = append(append(append(result.folders, own...), read...), write...)

	project := add(limits.Project)
	open := len(project) == 1 && g.openProject(project[0])
	if open {
		result.folders = append(result.folders, project...)
	}
	guarded := slices.Concat(project, read, write)
	// With a folder outside to write, Git data could move into the package's own folders and back.
	if len(write) > 0 {
		guarded = append(guarded, own...)
	}
	result.unwritten = guarded
	if !limits.Grant.Git {
		result.guarded = guarded
		return result, nil
	}
	if open {
		for _, data := range gitFolders(g, project[0]) {
			result.folders = append(result.folders, add(data)...)
		}
	}
	return result, nil
}

// named are the paths that are opened, as the program may name them.
func named(command Command, limits Limits) ([]string, error) {
	result := slices.Concat([]string{config.RuntimeDir(limits.Home), limits.Root, limits.Data, limits.Project,
		command.Path, command.Found}, limits.Requires, limits.Runtimes, limits.Programs)
	for _, written := range slices.Concat(limits.Grant.Read, limits.Grant.Write) {
		full, err := expand(written, limits.Project)
		if err != nil {
			return nil, err
		}
		result = append(result, full)
	}
	return result, nil
}

// gitFolders are the Git data that the grant "git" opens. A repository that holds a home folder stays closed.
func gitFolders(g guard, project string) []string {
	root, data := scope.GitData(project)
	if root == "" {
		return nil
	}
	return slices.DeleteFunc(data, func(path string) bool {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() && !info.Mode().IsRegular() {
			return true
		}
		return g.holdsHome(filepath.Dir(path))
	})
}
