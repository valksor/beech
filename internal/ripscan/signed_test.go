package ripscan

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSignedBundleGate(t *testing.T) {
	original := os.Getenv("BEECH_TEST_RIPWIRE")
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || original == "" {
		t.Skip("set BEECH_TEST_RIPWIRE to the released macOS arm64 scanner")
	}
	dir := t.TempDir()
	want := digests["darwin/arm64"]
	if err := verify(t.Context(), original, want, func(context.Context, string) error {
		t.Fatal("the released scanner should pass the whole-file check")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	originalData := fixtureBytes(t, original)
	signed := scannerFixture(t, dir, "signed", originalData, -1)
	signFixture(t, signed)
	// Change the image UUID without changing the instructions or the layout.
	const uuidAt = 1688
	different := scannerFixture(t, dir, "different", originalData, uuidAt)
	signFixture(t, different)
	signedData := fixtureBytes(t, signed)
	checkPinnedLayout(t, signedData[:signatureSizeAt+4])
	badSignature := scannerFixture(t, dir, "bad-signature", signedData, signatureStart)
	badBounds := scannerFixture(t, dir, "bad-bounds", signedData, signatureSizeAt)
	for _, tt := range []struct {
		name, file, reason string
	}{
		{"signed", signed, ""},
		{"different contents with valid signature", different, "checksum"},
		{"pinned contents with invalid signature", badSignature, "signature"},
		{"inconsistent signature bounds", badBounds, "checksum"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkFixture(t, tt.file, dir, want, tt.reason)
		})
	}
	if got := fixtureDigest(t, different); got == "" || got == signedCodeSHA256 {
		t.Fatal("the wrong-content fixture must have valid bounds and a different fingerprint")
	}
	if got := fixtureDigest(t, badSignature); got != signedCodeSHA256 {
		t.Fatalf("invalid signature fixture lost the pinned fingerprint: %s", got)
	}
	if got := fixtureDigest(t, badBounds); got != "" {
		t.Fatalf("invalid bounds passed: %s", got)
	}

	for _, stop := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(stop.Error(), func(t *testing.T) {
			checkPendingVerifier(t, signed, want, stop)
		})
	}
}

func checkPinnedLayout(t *testing.T, header []byte) {
	t.Helper()
	if !pinnedLayout(header) {
		t.Fatal("the re-signed scanner must match the pinned load command layout")
	}
	for _, tt := range []struct {
		name   string
		offset int
	}{
		{"architecture", 4},
		{"command count", 16},
		{"first command size", 36},
		{"linkedit name", linkeditCommandAt + 8},
		{"linkedit start", linkeditCommandAt + 40},
		{"signature command", signatureCommandAt},
		{"signature start", signatureCommandAt + 8},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changed := bytes.Clone(header)
			changed[tt.offset] ^= 1
			if pinnedLayout(changed) {
				t.Fatal("accepted a changed scanner layout")
			}
		})
	}
}

func checkFixture(t *testing.T, file, dir, want, reason string) {
	t.Helper()
	starts := 0
	_, err := check(t.Context(), file, dir, want, verifySignature,
		func(context.Context, string, string) ([]string, error) {
			starts++
			return nil, nil
		})
	if reason == "" {
		if err != nil || starts != 1 {
			t.Fatalf("valid scanner: %v, starts = %d", err, starts)
		}
	} else if err == nil || !strings.Contains(err.Error(), reason) || starts != 0 {
		t.Fatalf("refusal: %v, starts = %d", err, starts)
	}
}

func signFixture(t *testing.T, target string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/usr/bin/codesign", "--force", "--sign", "-", "--timestamp=none",
		"--options", "runtime", "--identifier", "beech-test-ripwire", target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sign fixture: %v: %s", err, output)
	}
	if err := verifySignature(t.Context(), target); err != nil {
		t.Fatalf("fixture must have a valid signature: %v", err)
	}
}

func scannerFixture(t *testing.T, dir, name string, data []byte, changeAt int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if changeAt >= 0 {
		data = bytes.Clone(data)
		data[changeAt] ^= 1
	}
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatalf("write scanner fixture %s: %v", name, err)
	}
	return path
}

func fixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read scanner fixture %s: %v", name, err)
	}
	if len(data) <= signatureStart {
		t.Fatalf("scanner fixture %s has no signature region", name)
	}
	return data
}

func fixtureDigest(t *testing.T, name string) string {
	t.Helper()
	data := fixtureBytes(t, name)
	return signedCodeDigest(bytes.NewReader(data), int64(len(data)))
}

func checkPendingVerifier(t *testing.T, signed, want string, stop error) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timeout := time.Second
	if stop == context.Canceled {
		timeout = 5 * time.Second
		go func() {
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, err := os.Stat(marker); err == nil {
						cancel()
						return
					}
				}
			}
		}()
	}
	starts := 0
	_, err := check(ctx, signed, dir, want, func(ctx context.Context, _ string) error {
		return runSignatureCheck(ctx, timeout, "/bin/sh", "-c", `: > "$1"; exec /bin/sleep 10`, "verifier", marker)
	}, func(context.Context, string, string) ([]string, error) {
		starts++
		return nil, nil
	})
	if !errors.Is(err, stop) || starts != 0 {
		t.Fatalf("verification: %v, want %v, starts = %d", err, stop, starts)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the verifier did not start: %v", err)
	}
}
