// Package ripscan checks staged snapshots with the bundled Ripwire scanner.
package ripscan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/sandbox"
)

const limit = 8 << 20
const deadline = 2 * time.Minute

var digests = map[string]string{
	"linux/arm64":  "e6a5b210a7d0d2c2a178e29e9b3ef55c249c8a6fff94e999aebc8375bf79802a",
	"linux/amd64":  "fa9454424e177803bf2832e2922c829cdb6d4e4ad92ec5496b847decc42e974d",
	"darwin/arm64": "f2bb57e3db774963ae19f93d2010de628bd5c7b85fa357ae30c990e8a32fa520",
}

// Executable locates the bundled scanner without running it or checking its signature.
func Executable() (string, error) {
	expected, ok := digests[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok || expected == "" {
		return "", fmt.Errorf("the bundled Ripwire 0.7.3 does not support %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find Beech executable: %w", err)
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return "", fmt.Errorf("resolve Beech executable: %w", err)
	}
	program := filepath.Join(filepath.Dir(self), "libexec", "ripwire", "ripwire")
	if err := executableFile(program); err != nil {
		return "", err
	}
	return program, nil
}

// Verify checks that the installed scanner matches the pinned distribution.
func Verify(ctx context.Context) error {
	program, err := Executable()
	if err != nil {
		return err
	}
	return verify(ctx, program, digests[runtime.GOOS+"/"+runtime.GOARCH], verifySignature)
}

// Check scans a staged snapshot. It refuses to activate a snapshot it cannot check.
func Check(ctx context.Context, root string) ([]string, error) {
	program, err := Executable()
	if err != nil {
		return nil, err
	}
	expected := digests[runtime.GOOS+"/"+runtime.GOARCH]
	return check(ctx, program, root, expected, verifySignature, scan)
}

func check(ctx context.Context, program, root, expected string, signature func(context.Context, string) error,
	startScan func(context.Context, string, string) ([]string, error),
) ([]string, error) {
	if err := verify(ctx, program, expected, signature); err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve snapshot: %w", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve snapshot: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("snapshot is not a readable directory")
	}
	return startScan(ctx, program, root)
}

func executableFile(program string) error {
	info, _ := os.Lstat(program)
	if info != nil && info.Mode()&os.ModeType == 0 && info.Mode().Perm()&0o111 != 0 {
		return nil
	}
	return errors.New("bundled Ripwire is missing or not executable; reinstall the complete Beech bundle")
}

func verify(ctx context.Context, program, expected string, signature func(context.Context, string) error) error {
	if err := executableFile(program); err != nil {
		return err
	}
	file, err := os.Open(program)
	if err != nil {
		return fmt.Errorf("open bundled Ripwire: %w; reinstall the complete Beech bundle", err)
	}
	defer func() { _ = file.Close() }() // reason: it is only read
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return fmt.Errorf("read bundled Ripwire: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) == expected {
		return nil
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		if info, err := file.Stat(); err == nil && signedCodeDigest(file, info.Size()) == signedCodeSHA256 {
			return signature(ctx, program)
		}
	}
	return errors.New("bundled Ripwire checksum does not match version 0.7.3; reinstall the complete Beech bundle")
}

type bounded struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *bounded) Write(p []byte) (int, error) {
	if len(p) > limit-b.buffer.Len() {
		b.overflow = true
		return 0, errors.New("scanner output limit exceeded")
	}
	return b.buffer.Write(p)
}

func scan(ctx context.Context, program, root string) (_ []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	temporary, err := os.MkdirTemp(filepath.Dir(root), ".ripwire-")
	if err != nil {
		return nil, fmt.Errorf("make scanner temporary directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temporary)) }()
	cmd, err := sandbox.Scanner(ctx, program, root, temporary, "security", "--scan-skills="+root)
	if err != nil {
		return nil, fmt.Errorf("scanner sandbox unavailable: %w", err)
	}
	var out, stderr bounded
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("scanner did not finish: %w", ctx.Err())
	}
	if out.overflow || stderr.overflow {
		return nil, errors.New("scanner output exceeded its limit")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, fmt.Errorf("start scanner in sandbox: %w", err)
	}
	code := 0
	illegal := false
	if exit != nil {
		code = exit.ExitCode()
		if status, ok := exit.Sys().(syscall.WaitStatus); ok {
			illegal = status.Signaled() && status.Signal() == syscall.SIGILL
		}
	}
	detail := stderr.buffer.String()
	if err := launchError(detail, illegal); err != nil {
		return nil, err
	}
	if code < 0 || code > 2 {
		return nil, fmt.Errorf("scanner failed: %w: %s", err, safe(detail, 500))
	}
	return report(out.buffer.Bytes(), detail, code, root)
}

func launchError(detail string, illegal bool) error {
	if strings.HasPrefix(detail, "bwrap: execvp ") && strings.Contains(detail, "Permission denied") {
		return fmt.Errorf("cannot execute the bundled scanner: %s. Keep the bundle on a filesystem that allows execution", safe(detail, 500))
	}
	if illegal || strings.Contains(detail, "GLIBC_") || strings.Contains(detail, "x86-64-v3") ||
		strings.Contains(detail, "dyld:") || strings.Contains(detail, "cannot open shared object file") ||
		strings.Contains(detail, "Bad CPU type") ||
		strings.HasPrefix(detail, "bwrap: execvp ") && strings.Contains(detail, "No such file or directory") {
		return fmt.Errorf("scanner is incompatible with this host (Linux requires glibc and x86-64-v3 on amd64): %s", safe(detail, 500))
	}
	if strings.HasPrefix(detail, "bwrap: ") || strings.HasPrefix(detail, "sandbox-exec: ") {
		return fmt.Errorf("scanner sandbox failed: %s", safe(detail, 500))
	}
	return nil
}
