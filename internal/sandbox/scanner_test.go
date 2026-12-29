package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestScannerConfinement(t *testing.T) {
	if err := Available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "input"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "sentinel")
	if err := os.WriteFile(secret, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }() // reason: the test ends
	t.Setenv("BEECH_SCANNER_SENTINEL", "sample")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err = filepath.EvalSymlinks(program)
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	descriptor := inherited(t, secret, syscall.O_RDONLY)
	defer closed(t, descriptor)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd, err := Scanner(ctx, program, root, temporary, "-test.run=^TestScannerHelper$", "--", root, secret, listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	flags, _, failed := syscall.Syscall(syscall.SYS_FCNTL, uintptr(descriptor), syscall.F_GETFD, 0)
	if failed != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatalf("descriptor remains inheritable: %d %v", flags, failed)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scanner launch: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "scanner confinement passed") {
		t.Fatalf("helper did not complete: %s", out)
	}
	if data, err := os.ReadFile(filepath.Join(temporary, "scratch")); err != nil || string(data) != "x" {
		t.Fatalf("scanner scratch is not backed by the caller's directory: %q, %v", data, err)
	}
}

func TestScannerHelper(t *testing.T) {
	i := -1
	for n, arg := range os.Args {
		if arg == "--" {
			i = n
			break
		}
	}
	if i < 0 {
		return
	}
	if len(os.Args) != i+4 {
		t.Fatal("missing helper arguments")
	}
	root, secret, address := os.Args[i+1], os.Args[i+2], os.Args[i+3]
	if data, err := os.ReadFile(filepath.Join(root, "input")); err != nil || string(data) != "sample" {
		t.Fatalf("snapshot read: %v", err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("TMPDIR"), "scratch"), []byte("x"), 0600); err != nil {
		t.Fatalf("temporary directory not writable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "written"), []byte("x"), 0600); err == nil {
		t.Fatal("snapshot writable")
	}
	if _, err := os.ReadFile(secret); err == nil {
		t.Fatal("credential readable")
	}
	if os.Getenv("BEECH_SCANNER_SENTINEL") != "" {
		t.Fatal("inherited environment")
	}
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		_ = conn.Close() // reason: the test has failed already
		t.Fatal("network reachable")
	}
	fmt.Println("scanner confinement passed")
}
