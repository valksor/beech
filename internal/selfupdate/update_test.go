package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/valksor/beech/internal/buildinfo"
)

const fixturePlatform = "linux-arm64"

func testInstall(t *testing.T) (installation, string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "installed")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := releaseArchive(t, releaseMembers("", "#!/bin/sh\necho old\n"))
	if err := unpackBundle(bytes.NewReader(archive), dir); err != nil {
		t.Fatal(err)
	}
	return installation{dir, semver.MustParse("1.0.0")}, parent
}

func fixtureRelease(t *testing.T, out http.ResponseWriter, version string, data []byte) {
	t.Helper()
	tag := "v" + version
	if err := json.NewEncoder(out).Encode(release{Tag: tag, Assets: []releaseAsset{{
		Name: "beech-" + tag + "-" + fixturePlatform + ".tar.gz", State: "uploaded",
		Size: int64(len(data)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)),
	}}}); err != nil {
		t.Error(err)
	}
}

func TestArchiveUpdate(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	link := filepath.Join(parent, "beech")
	if err := os.Symlink(filepath.Join(installed.dir, "beech"), link); err != nil {
		t.Fatal(err)
	}
	data := releaseArchive(t, releaseMembers("2.0.0", "#!/bin/sh\necho new\n"))
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/latest" {
			fixtureRelease(t, out, "2.0.0", data)
		} else if _, err := out.Write(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	repo := repository{client: server.Client(), api: server.URL, downloads: server.URL}

	lease, err := holdBundle(installed.dir, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	result, updateErr := installed.update(t.Context(), repo, fixturePlatform, parent, false)
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if result.Updated || updateErr == nil || !strings.Contains(updateErr.Error(), "Beech bundle is in use") {
		t.Fatalf("update while in use: %+v, %v", result, updateErr)
	}
	if got, err := exec.Command(link).Output(); err != nil || string(got) != "old\n" {
		t.Fatalf("the old executable changed: %q, %v", got, err)
	}

	nested := filepath.Join(parent, "inside")
	if err := os.Symlink(filepath.Join(installed.dir, "libexec"), nested); err != nil {
		t.Fatal(err)
	}
	if _, err := installed.update(t.Context(), repo, fixturePlatform, nested, false); err == nil ||
		!strings.Contains(err.Error(), "outside the Beech bundle") {
		t.Fatalf("update from inside: %v", err)
	}

	result, err = installed.update(t.Context(), repo, fixturePlatform, parent, false)
	if err != nil || !result.Updated || result.Installed != "1.0.0" || result.Latest != "2.0.0" || result.Warning != nil {
		t.Fatalf("update: %+v, %v", result, err)
	}
	if got, err := exec.Command(link).Output(); err != nil || string(got) != "new\n" {
		t.Fatalf("the stable link did not start the new executable: %q, %v", got, err)
	}
	if result, err := installed.update(t.Context(), repo, fixturePlatform, parent, false); err != nil || result.Updated ||
		result.Installed != "2.0.0" || result.Latest != "2.0.0" {
		t.Fatalf("repeat update: %+v, %v", result, err)
	}
	if lock, err := holdBundle(installed.dir, "1.0.0"); !errors.Is(err, errBundleMoved) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("old startup across the exchange: %v", err)
	}
}

func TestOverlappingUpdates(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	older := releaseArchive(t, releaseMembers("", "older executable"))
	newer := releaseArchive(t, releaseMembers("", "newer executable"))
	started := make(chan struct{})
	unblock := make(chan struct{})
	releaseOld := sync.OnceFunc(func() { close(unblock) })
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/latest":
			if requests.Add(1) == 1 {
				fixtureRelease(t, out, "1.1.0", older)
			} else {
				fixtureRelease(t, out, "2.0.0", newer)
			}
		case strings.HasPrefix(req.URL.Path, "/v1.1.0/"):
			close(started)
			<-unblock
			if _, err := out.Write(older); err != nil {
				t.Error(err)
			}
		default:
			if _, err := out.Write(newer); err != nil {
				t.Error(err)
			}
		}
	}))
	defer func() { releaseOld(); server.Close() }()
	repo := repository{client: server.Client(), api: server.URL, downloads: server.URL}
	type answer struct {
		result Result
		err    error
	}
	first := make(chan answer, 1)
	go func() {
		result, err := installed.update(t.Context(), repo, fixturePlatform, parent, false)
		first <- answer{result, err}
	}()
	select {
	case <-started:
	case got := <-first:
		t.Fatalf("first update ended before download: %+v", got)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if result, err := installed.update(t.Context(), repo, fixturePlatform, parent, false); err != nil || !result.Updated {
		t.Fatalf("newer update: %+v, %v", result, err)
	}
	releaseOld()
	got := <-first
	if got.err != nil || got.result.Updated || got.result.Installed != "2.0.0" || got.result.Latest != "1.1.0" {
		t.Fatalf("older update displaced the newer version: %+v", got)
	}
	if program, err := os.ReadFile(filepath.Join(installed.dir, "beech")); err != nil || string(program) != "newer executable" {
		t.Fatalf("wrong active executable: %q, %v", program, err)
	}
}

func TestUpdateRejectsWrongArchiveVersion(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	data := releaseArchive(t, releaseMembers("2.1.0", "new executable"))
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/latest" {
			fixtureRelease(t, out, "2.0.0", data)
		} else if _, err := out.Write(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	repo := repository{client: server.Client(), api: server.URL, downloads: server.URL}
	result, err := installed.update(t.Context(), repo, fixturePlatform, parent, false)
	if result.Updated || err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched VERSION: %+v, %v", result, err)
	}
	if version, err := installed.installedVersion(); err != nil || version.String() != "1.0.0" {
		t.Fatalf("the old installation changed: %v, %v", version, err)
	}
}

func TestHomebrewLayout(t *testing.T) {
	t.Parallel()
	if !homebrew("/opt/homebrew/Caskroom/beech/1.2.3") || !homebrew("/opt/homebrew/caskroom/Beech/1.2.3") ||
		homebrew("/opt/beech/1.2.3") {
		t.Fatal("incorrect Homebrew installation detection")
	}
}

func TestOutsideBundleRecognizesCaseAliases(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	alias := filepath.Join(parent, strings.ToUpper(filepath.Base(installed.dir)))
	if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
		t.Skip("the test volume is case-sensitive")
	} else if err != nil {
		t.Fatal(err)
	}
	if err := outsideBundle(installed.dir, filepath.Join(alias, "libexec")); err == nil ||
		!strings.Contains(err.Error(), "outside the Beech bundle") {
		t.Fatalf("case alias of the installation directory: %v", err)
	}
}

func TestUpdateRefusesNoticeDirectoryData(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	path := filepath.Join(installed.dir, noticesDir, "local.txt")
	if err := os.WriteFile(path, []byte("my notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result, err := installed.update(t.Context(), repository{}, fixturePlatform, parent, false); err == nil || result.Updated {
		t.Fatalf("update accepted the extra file: %+v, %v", result, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "my notes" {
		t.Fatalf("local notice data changed: %q, %v", data, err)
	}
}

func TestUpdateRefusesSharedWritableParent(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		fixtureRelease(t, out, "2.0.0", nil)
	}))
	defer server.Close()
	if err := os.Chmod(parent, 0o770); err != nil {
		t.Fatal(err)
	}
	repo := repository{client: server.Client(), api: server.URL}
	if result, err := installed.update(t.Context(), repo, fixturePlatform, parent, false); err == nil ||
		result.Updated || !strings.Contains(err.Error(), "only its owner can write") {
		t.Fatalf("update from shared writable parent: %+v, %v", result, err)
	}
}

func TestUpdateRefusesSubstitutedStagingDirectory(t *testing.T) {
	t.Parallel()
	installed, parent := testInstall(t)
	work := filepath.Join(parent, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(work, stagedBundle)); err != nil {
		t.Fatal(err)
	}
	workspace, err := os.Open(work)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workspace.Close() }()
	if _, updated, err := installed.activate(t.Context(), workspace, semver.MustParse("2.0.0")); err == nil || updated {
		t.Fatalf("activated through a symlink: updated=%t, %v", updated, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the substituted target changed: %v, %v", info, err)
	}
}

func TestStaleStartupAcrossExchange(t *testing.T) {
	const child = "BEECH_TEST_STALE_STARTUP"
	if os.Getenv(child) != "" {
		buildinfo.Version = "1.0.0"
		if _, err := fmt.Fprintln(os.Stdout, "ready"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		lock, err := Hold()
		if lock != nil {
			_ = lock.Close()
		}
		if !errors.Is(err, errBundleMoved) {
			t.Fatalf("startup after the exchange: %v", err)
		}
		return
	}
	t.Parallel()
	installed, parent := testInstall(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(installed.dir, "beech")
	if err := os.WriteFile(executable, binary, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "beech")
	target := executable
	alias := filepath.Join(installed.dir, "BEECH")
	if _, err := os.Stat(alias); err == nil {
		target = alias
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, link, "-test.run=^TestStaleStartupAcrossExchange$")
	process.Env = append(os.Environ(), child+"=1", "GORACE=atexit_sleep_ms=0")
	input, err := process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	process.Stderr = &stderr
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = process.Process.Kill(); _ = process.Wait() }()
	lines := bufio.NewReader(output)
	if ready, err := lines.ReadString('\n'); err != nil || ready != "ready\n" {
		t.Fatalf("start the old executable: %q, %v", ready, err)
	}
	work, err := os.MkdirTemp(parent, stagePrefix)
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(work, stagedBundle)
	if err := os.Mkdir(staged, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := releaseArchive(t, releaseMembers("2.0.0", "new executable"))
	if err := unpackBundle(bytes.NewReader(archive), staged); err != nil {
		t.Fatal(err)
	}
	workspace, err := os.Open(work)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workspace.Close() }()
	if _, updated, err := installed.activate(t.Context(), workspace, semver.MustParse("2.0.0")); err != nil || !updated {
		t.Fatalf("exchange with the old process paused: updated=%t, %v", updated, err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	report, err := io.ReadAll(lines)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Wait(); err != nil {
		t.Fatalf("old startup: %v, %s%s", err, report, &stderr)
	}
}
