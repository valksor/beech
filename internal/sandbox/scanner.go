package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Scanner confines a scanner to a read-only snapshot and its executable.
// The caller supplies output streams and runs the returned command.
func Scanner(ctx context.Context, program, root, temporary string, args ...string) (*exec.Cmd, error) {
	if err := Available(); err != nil {
		return nil, err
	}
	if err := closeInherited(); err != nil {
		return nil, err
	}
	var command *exec.Cmd
	switch system {
	case "linux":
		bwrap, err := findBwrap()
		if err != nil {
			return nil, err
		}
		const scratch = "/tmp"
		argv := []string{"--unshare-all", "--die-with-parent", "--new-session", "--clearenv", "--setenv", "TMPDIR", scratch}
		// The ELF loader and shared libraries are the only host runtime files needed.
		for _, dir := range []string{"/usr/lib", "/usr/lib64", "/lib", "/lib32", "/lib64", "/libx32"} {
			if target, err := os.Readlink(dir); err == nil {
				argv = append(argv, "--symlink", target, dir)
			} else {
				argv = append(argv, "--ro-bind-try", dir, dir)
			}
		}
		argv = append(argv, "--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache")
		// Mount the caller's scratch directory where glibc's tmpfile opens Ripwire's report capture.
		argv = append(argv, "--dev", "/dev", "--proc", "/proc", "--bind", temporary, scratch)
		argv = append(argv, "--ro-bind", root, root, "--ro-bind", program, program, "--chdir", root, "--remount-ro", "/", "--", program)
		command = exec.CommandContext(ctx, bwrap, append(argv, args...)...)
		command.Env = []string{}
	case "darwin":
		p := &profile{}
		p.text.WriteString(`(version 1)
(deny default)
(import "dyld-support.sb")
(allow process-exec process-fork)
(allow signal (target same-sandbox))
(allow sysctl-read)
(allow file-read-metadata file-test-existence)
(allow file-read* file-map-executable (subpath "/usr/lib") (subpath "/System/Library") (subpath "/private/var/db/timezone"))
(allow file-read* file-write-data (literal "/dev/null") (literal "/dev/zero"))
(allow file-read* (literal "/dev/urandom") (literal "/dev/random"))
`)
		if err := p.each("(allow file-read* file-map-executable (literal %s))", []string{program}); err != nil {
			return nil, err
		}
		if err := p.each("(allow file-read* (subpath %s))", []string{root}); err != nil {
			return nil, err
		}
		if err := p.each("(allow file-read* file-write* (subpath %s))", []string{temporary}); err != nil {
			return nil, err
		}
		argv := append(p.arguments(Program), "--", program)
		command = exec.CommandContext(ctx, Program, append(argv[1:], args...)...)
		command.Env = []string{"TMPDIR=" + temporary}
	default:
		return nil, fmt.Errorf("scanner sandbox is unavailable on %s", system)
	}
	command.Dir = filepath.Clean(root)
	return command, nil
}
