package store

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type unattendedKey struct{}

type unattended struct{ git, path string }

// Unattended marks work that no person watches. Git is then the program git, finds its helpers in path,
// asks nothing, and ends together with all that it started when ctx ends.
func Unattended(ctx context.Context, git, path string) context.Context {
	return context.WithValue(ctx, unattendedKey{}, unattended{git, path})
}

// silence takes from a Git command each way to ask a person.
func (u unattended) silence(command *exec.Cmd) {
	// An empty askpass also wins over the settings core.askPass and SSH_ASKPASS.
	command.Env = append(command.Env, "PATH="+u.path, "GIT_ASKPASS=", "SSH_ASKPASS=", "SSH_ASKPASS_REQUIRE=never",
		"GCM_INTERACTIVE=never")
	// A new session has no terminal to ask on, and one group to end. SSH would else stay after Git.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	// The folder of the client can be gone, and a relative entry of its settings must not mean the project.
	command.Dir = "/"
}

// gitCommand runs the system Git with the user's configuration, for its SSH and credential settings.
func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	program := "git"
	how, unwatched := ctx.Value(unattendedKey{}).(unattended)
	_, restricted := restrictedFetch(ctx)
	if unwatched {
		program = how.git
		args = append([]string{"-c", "credential.interactive=false"}, args...)
	}
	if restricted {
		args = append([]string{
			"-c", "protocol.ssh.allow=never", "-c", "http.followRedirects=false",
			"-c", "http.proxy=", "-c", "credential.helper=", "-c", "core.askPass=",
		}, args...)
	}
	command := exec.CommandContext(ctx, program, append([]string{
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always", "-c", "protocol.file.allow=always",
		"-c", "core.hooksPath=/dev/null", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
	}, args...)...)
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "GIT_") && (!restricted || !gitProxy(value)) {
			command.Env = append(command.Env, value)
		}
	}
	// The list also wins over a protocol setting in the user's configuration.
	command.Env = append(command.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https:ssh:file")
	if restricted {
		command.Env = append(command.Env, "GIT_ALLOW_PROTOCOL=https:file",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ASKPASS=")
	}
	command.WaitDelay = 5 * time.Second
	if unwatched {
		how.silence(command)
	}
	return command
}

func gitProxy(setting string) bool {
	key, _, _ := strings.Cut(setting, "=")
	switch strings.ToLower(key) {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		return true
	default:
		return false
	}
}

func runGit(ctx context.Context, args ...string) (string, error) {
	return output(gitCommand(ctx, args...))
}

func output(command *exec.Cmd) (string, error) {
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("git: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// fetch gets a ref into a bare repository in dir and returns its commit. shallow leaves the history out.
func fetch(ctx context.Context, dir, address, ref string, shallow bool) (string, error) {
	if err := requireDestination(ctx, address, GitDestination); err != nil {
		return "", err
	}
	if ref == "" {
		ref = "HEAD"
	}
	if _, err := runGit(ctx, "init", "--quiet", "--bare", "--template=", dir); err != nil {
		return "", fmt.Errorf("make a temporary repository: %w", err)
	}
	options := []string{"--git-dir=" + dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules"}
	if shallow {
		options = append(options, "--depth=1")
	}
	command := gitCommand(ctx, append(options, "--", address, ref)...)
	// The answer of a refusal is read, so it must be in one language.
	command.Env = append(command.Env, "LC_ALL=C")
	if _, unwatched := ctx.Value(unattendedKey{}).(unattended); unwatched {
		ssh, err := runGit(ctx, "--git-dir="+dir, "config", "--default", "ssh", "--get", "core.sshCommand")
		if err != nil {
			return "", fmt.Errorf("read the SSH setting of Git: %w", err)
		}
		// Batch mode stops each question of SSH: passwords, passphrases and unknown host keys.
		command.Env = append(command.Env, "GIT_SSH_COMMAND="+ssh+" -o BatchMode=yes")
	}
	if _, err := output(command); err != nil {
		return "", fmt.Errorf("fetch %q from %q: %w", ref, address, err)
	}
	commit, err := runGit(ctx, "--git-dir="+dir, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("find the fetched commit: %w", err)
	}
	return commit, nil
}

// readTree needs no checkout, so nothing can run, and stops at a limit, as a small repository can list a huge tree.
func readTree(ctx context.Context, repo, commit string, limit limits) (_ []entry, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	command := gitCommand(ctx, "--git-dir="+repo, "ls-tree", "-r", "-z", "-l", "--full-tree", commit)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("read the tree: %w", err)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start git: %w", err)
	}
	defer func() {
		if err != nil {
			cancel()
			_ = command.Wait() // reason: the first error is the one to report
		}
	}()

	var entries []entry
	reader := bufio.NewReader(stdout)
	for {
		line, readErr := reader.ReadString(0)
		if errors.Is(readErr, io.EOF) && line == "" {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read the tree: %w", readErr)
		}
		next, err := parseEntry(strings.TrimSuffix(line, "\x00"))
		if err != nil {
			return nil, err
		}
		if err := limit.add(next.path, next.size); err != nil {
			return nil, err
		}
		entries = append(entries, next)
	}
	if err := command.Wait(); err != nil {
		return nil, fmt.Errorf("read the tree: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return entries, nil
}

func parseEntry(line string) (entry, error) {
	info, path, ok := strings.Cut(line, "\t")
	fields := strings.Fields(info)
	if !ok || len(fields) != 4 {
		return entry{}, fmt.Errorf("git gave an unknown tree line %q", line)
	}
	result := entry{path: path, mode: fields[0], object: fields[2]}
	if result.mode != modeSubmodule {
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			return entry{}, fmt.Errorf("size of %q: %w", path, err)
		}
		result.size = size
	}
	return result, nil
}

type blobs struct {
	command *exec.Cmd
	input   io.WriteCloser
	output  *bufio.Reader
}

func openBlobs(ctx context.Context, repo string) (*blobs, error) {
	command := gitCommand(ctx, "--git-dir="+repo, "cat-file", "--batch")
	input, err := command.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start git cat-file: %w", err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start git cat-file: %w", err)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start git cat-file: %w", err)
	}
	return &blobs{command: command, input: input, output: bufio.NewReader(output)}, nil
}

// read returns the content of a blob whose size the tree listing already limited.
func (b *blobs) read(file entry) ([]byte, error) {
	if _, err := fmt.Fprintln(b.input, file.object); err != nil {
		return nil, fmt.Errorf("ask for %q: %w", file.path, err)
	}
	header, err := b.output.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", file.path, err)
	}
	if header != fmt.Sprintf("%s blob %d\n", file.object, file.size) {
		return nil, fmt.Errorf("read %q: git answered %q", file.path, strings.TrimSpace(header))
	}
	data := make([]byte, file.size+1)
	if _, err := io.ReadFull(b.output, data); err != nil {
		return nil, fmt.Errorf("read %q: %w", file.path, err)
	}
	return data[:file.size], nil
}

func (b *blobs) close() error {
	if err := b.input.Close(); err != nil {
		return fmt.Errorf("close git cat-file: %w", err)
	}
	if err := b.command.Wait(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	return nil
}
