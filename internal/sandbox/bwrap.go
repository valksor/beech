package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

const (
	// relayPath and socketPath are where Beech and the socket of the proxy are inside the sandbox.
	relayPath  = "/run/beech/relay"
	socketPath = "/run/beech/proxy.sock"
)

var (
	// Only root writes these folders, so no project can put a bwrap there. A test replaces both.
	bwrapFolders        = []string{"/usr/bin", "/bin", "/usr/local/bin"}
	bwrapOwner   uint32 = 0

	// usable remembers each bwrap that made a namespace, so that it is tried once.
	usable sync.Map

	systemFolders = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"}
	// systemFiles are the parts of /etc that programs need. /etc/resolv.conf is only there with the network.
	systemFiles = []string{
		"/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d", "/etc/ssl", "/etc/ca-certificates",
		"/etc/pki/tls/certs", "/etc/pki/ca-trust", "/etc/alternatives", "/etc/localtime", "/etc/nsswitch.conf",
		"/etc/hosts",
	}
)

// findBwrap returns the bwrap that can make a sandbox, or says why there is none.
func findBwrap() (string, error) {
	path, err := bwrapExecutable()
	if err != nil {
		return "", err
	}
	return path, tryBwrap(path)
}

func bwrapExecutable() (string, error) {
	for _, folder := range bwrapFolders {
		info, err := os.Stat(folder)
		if err != nil {
			continue
		}
		if owner, ok := info.Sys().(*syscall.Stat_t); !ok || owner.Uid != bwrapOwner {
			continue
		}
		path := filepath.Join(folder, "bwrap")
		if found, err := os.Stat(path); err != nil || !found.Mode().IsRegular() || found.Mode()&0o111 == 0 {
			continue
		}
		return path, nil
	}
	return "", errors.New("the sandbox of the system is missing: install bwrap, which many systems name bubblewrap")
}

func tryBwrap(path string) error {
	if _, ok := usable.Load(path); ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkLimit)
	defer cancel()
	try := exec.CommandContext(ctx, path, "--unshare-all", "--die-with-parent", "--new-session",
		"--ro-bind", "/", "/", "--proc", "/proc", "--dev", "/dev", "/usr/bin/true")
	var said strings.Builder
	try.Env, try.Stderr = []string{}, &said
	if err := try.Run(); err != nil {
		first, _, _ := strings.Cut(said.String(), "\n")
		return fmt.Errorf("%s cannot make a namespace on this computer: %w: %s", path, err,
			strings.ToValidUTF8(first, "\uFFFD"))
	}
	usable.Store(path, true)
	return nil
}

// bwrap makes the command line of the sandbox of Linux. The program starts below Beech itself, which is the relay.
func (s *Started) bwrap(command Command, limits Limits, private private) error {
	path, err := findBwrap()
	if err != nil {
		return err
	}
	found, err := gather(command, limits, private)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the program of Beech: %w", err)
	}
	passwd, group, err := accountFiles(limits.State, private.home)
	if err != nil {
		return err
	}
	args := []string{path, "--unshare-all", "--die-with-parent", "--new-session"}
	files := systemFiles
	if limits.Grant.Network.All {
		args = append(args, "--share-net")
		files = append(slices.Clone(files), "/etc/resolv.conf")
	}
	args = append(args, systemMounts(files)...)
	args = append(args, "--ro-bind", passwd, "/etc/passwd", "--ro-bind", group, "/etc/group",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp")

	mounted, binds := mounts(found)
	args = append(args, binds...)
	args = append(args, links(found.named, slices.Concat(systemFolders, files, mounted))...)
	closed, err := closedGit(found, mounted, limits.Grant.Git)
	if err != nil {
		return err
	}
	args = append(args, closed...)
	args = append(args, "--ro-bind", self, relayPath)
	if s.proxy != nil {
		args = append(args, "--ro-bind", s.proxy.socket, socketPath)
	}
	// Without this, a program could write into the folders that hold the opened ones.
	args = append(args, "--remount-ro", "/", "--")

	if s.received, s.signals, err = os.Pipe(); err != nil {
		return fmt.Errorf("make the pipe for signals: %w", err)
	}
	if s.status, s.reported, err = os.Pipe(); err != nil {
		return fmt.Errorf("make the pipe for the exit status: %w", err)
	}
	s.Path, s.check = path, append(slices.Clone(args), "/usr/bin/true")
	s.Args = append(args, relayPath, RelayCommand)
	if s.proxy != nil {
		s.Args = append(s.Args, proxyFlag, socketPath, "127.0.0.1:"+strconv.Itoa(s.proxy.port))
	}
	s.Args = append(append(s.Args, "--", command.Path), command.Args...)
	return nil
}

// RelayedSignal returns the signal recorded by the relay. Call it after the wrapper exits.
func (s *Started) RelayedSignal(code int) syscall.Signal {
	if s == nil || s.status == nil || code <= 128 {
		return 0
	}
	// The relay has already left. A missing record must never leave the caller waiting.
	fds := []unix.PollFd{{Fd: int32(s.status.Fd()), Events: unix.POLLIN}}
	if _, err := unix.Poll(fds, 0); err != nil || fds[0].Revents&unix.POLLIN == 0 {
		return 0
	}
	var data [1]byte
	if _, err := s.status.Read(data[:]); err != nil || data[0] == 0 || 128+int(data[0]) != code {
		return 0
	}
	return syscall.Signal(data[0])
}

// systemMounts are the system folders, with their links as they are, and the files, each read-only.
func systemMounts(files []string) []string {
	var args []string
	for _, folder := range systemFolders {
		if target, err := os.Readlink(folder); err == nil {
			args = append(args, "--symlink", target, folder)
		} else {
			args = append(args, "--ro-bind-try", folder, folder)
		}
	}
	for _, file := range files {
		args = append(args, "--ro-bind-try", file, file)
	}
	return args
}

// within reports whether one of the folders is the path or holds it.
func within(folders []string, path string) bool {
	return slices.ContainsFunc(folders, func(folder string) bool { return catalog.Contains(folder, path) })
}

// mounts binds each opened path once, a folder before what is in it. What is below a writable folder stays writable,
// as in the sandbox of macOS.
func mounts(found opened) (mounted, args []string) {
	writable := map[string]bool{}
	for _, path := range found.write {
		writable[path] = true
	}
	writes := map[string]bool{}
	for _, path := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(found.folders, found.files)))) {
		covered, above := false, path
		for above != filepath.Dir(above) && !covered {
			above = filepath.Dir(above)
			if write, ok := writes[above]; ok {
				covered = write || !writable[path]
				break
			}
		}
		// The system is there already, and read-only.
		if covered || !writable[path] && within(systemFolders, path) {
			continue
		}
		writes[path] = writable[path]
		flag := "--ro-bind"
		if writable[path] {
			flag = "--bind"
		}
		args = append(args, flag, path, path)
	}
	return slices.Sorted(maps.Keys(writes)), args
}

// links makes again each link on the way to an opened path, because the folder that holds it is not there.
func links(named, there []string) []string {
	var args []string
	made := map[string]bool{}
	for _, path := range named {
		if !filepath.IsAbs(path) {
			continue
		}
		found, err := follow(path)
		if err != nil {
			continue // reason: a path that is not there needs no link
		}
		for _, link := range found.crossed {
			if !made[link.at] && !within(there, link.at) {
				made[link.at] = true
				args = append(args, "--symlink", link.to, link.at)
			}
		}
	}
	return args
}

// writtenOf are the folders that the program writes and in which Git data must not change. With the grant "git" only
// these need a cover, so a large folder that is only read is not searched.
func writtenOf(found opened) []string {
	var result []string
	for _, root := range found.unwritten {
		for _, write := range found.write {
			switch {
			case catalog.Contains(write, root):
				result = append(result, root)
			case catalog.Contains(root, write):
				result = append(result, write)
			}
		}
	}
	return result
}

// closedGit covers the Git data that the program must not read, or with the grant "git" not change. It covers what is
// there at the start: bwrap cannot refuse a name, so a program can make new Git data in a folder that it writes.
func closedGit(found opened, mounted []string, granted bool) ([]string, error) {
	roots := found.guarded
	if granted {
		roots = writtenOf(found)
	}
	var args []string
	seen := map[string]bool{}
	for _, root := range roots {
		// A folder that is not opened has nothing to cover, and it can be as large as a home folder.
		if !slices.Contains(found.folders, root) {
			continue
		}
		err := gitEntries(root, func(path string, folder bool) {
			switch {
			case seen[path] || !within(mounted, path):
			case granted:
				args = append(args, "--ro-bind", path, path)
			case folder:
				args = append(args, "--tmpfs", path, "--remount-ro", path)
			default:
				args = append(args, "--ro-bind", "/dev/null", path)
			}
			seen[path] = true
		})
		if err != nil {
			return nil, fmt.Errorf("find the Git data below %q: %w", root, err)
		}
	}
	return args, nil
}

// gitEntries finds what is named ".git" in any letter case, and each folder that cannot be listed.
func gitEntries(root string, found func(path string, folder bool)) error {
	isGit := func(name string) bool { return strings.EqualFold(name, ".git") }
	if slices.ContainsFunc(strings.Split(root, string(filepath.Separator)), isGit) {
		info, err := os.Stat(root)
		if err != nil {
			return err
		}
		found(root, info.IsDir())
		return nil
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case missing(err):
			return nil
		case errors.Is(err, fs.ErrPermission):
			found(path, true)
			return fs.SkipDir
		case err != nil:
			return err
		case !isGit(entry.Name()):
			return nil
		}
		// A link is left: what it points to is closed unless it is opened, and then it has its own name.
		if entry.Type()&fs.ModeSymlink == 0 {
			found(path, entry.IsDir())
		}
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
}

// accountFiles writes the two files of accounts that name the private home. The program reads them and cannot change
// them, because their folder is not opened.
func accountFiles(state, home string) (passwd, group string, err error) {
	name := "user"
	// reason: without an account entry, the number is enough
	if account, err := user.Current(); err == nil && !strings.ContainsAny(account.Username, ":\n") {
		name = account.Username
	}
	if strings.ContainsAny(home, ":\n") {
		return "", "", fmt.Errorf("the folder %q cannot be in a file of accounts", home)
	}
	passwd, group = filepath.Join(state, "passwd"), filepath.Join(state, "group")
	uid, gid := os.Getuid(), os.Getgid()
	if err := store.WriteFile(passwd, fmt.Appendf(nil, "%s:x:%d:%d::%s:/bin/sh\n", name, uid, gid, home)); err != nil {
		return "", "", err
	}
	return passwd, group, store.WriteFile(group, fmt.Appendf(nil, "%s:x:%d:\n", name, gid))
}
