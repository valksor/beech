package sandbox

import (
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// reached is what an attempt prints when it got what it wanted.
const reached = "REACHED"

// world is a confined package "seeds@garden" with its project, in a temporary home.
type world struct {
	t      *testing.T
	home   string
	limits Limits
	env    []string
	// refused are the hosts that the last confined run could not reach.
	refused []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if err := Available(); err != nil {
		t.Skip(err)
	}
	testrepo.Isolate(t)
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	beech, project := filepath.Join(home, "beech"), testrepo.Dir(t)
	w := &world{t: t, home: home, limits: Limits{
		Home: beech, State: filepath.Join(beech, "sandbox", "package", "garden", "seeds"),
		Root: filepath.Join(beech, "store", "seeds"), Requires: []string{filepath.Join(beech, "store", "tools")},
		Data: filepath.Join(beech, "data", "garden", "seeds"), Project: project, Identity: []byte("identity\n"),
	}}
	testrepo.Write(t, home, map[string]string{
		".ssh/key": "planted", "notes/plan": "plan", "shed/list": "list",
		"beech/store/seeds/packet": "packet", "beech/store/tools/spade": "spade", "beech/store/other/x": "x",
		"beech/credentials.json": "secret", "beech/data/garden/seeds/kept": "kept",
	})
	testrepo.Write(t, project, map[string]string{"beds.txt": "beds", ".git/config": "[remote]"})
	w.env = []string{
		"PATH=/usr/bin:/bin", "HOME=" + home, "KEY=" + home + "/.ssh/key", "PROJECT=" + project,
		"DATA=" + w.limits.Data, "BEECH=" + beech, "PACKAGE=" + w.limits.Root, "SSH_AUTH_SOCK=/tmp/agent",
		"CLAUDE_ENV_FILE=" + home + "/env",
		// The test binary with the race detector sleeps one second before it ends.
		"GORACE=atexit_sleep_ms=0",
	}
	return w
}

// run starts the script with a shell and returns both outputs.
func (w *world) run(confined bool, script string) (string, error) {
	w.t.Helper()
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", script}, Env: w.env}
	var files []*os.File
	if confined {
		started, err := Wrap(command, w.limits)
		if err != nil {
			return "", err
		}
		defer func() {
			w.refused = started.Refused()
			if err := started.Close(); err != nil {
				w.t.Error(err)
			}
		}()
		command.Path, command.Args, command.Env = started.Path, started.Args, started.Env
		files = started.Files()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, command.Path)
	process.Args, process.Env, process.Dir = command.Args, command.Env, w.limits.Project
	process.ExtraFiles = files
	output, err := process.CombinedOutput()
	return string(output), err
}

// inside runs the script in the sandbox and fails the test when the sandbox cannot start.
func (w *world) inside(script string) string {
	w.t.Helper()
	output, err := w.run(true, script)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) || sandboxSaid(output) {
		w.t.Fatalf("%q: %v: %s", script, err, output)
	}
	return output
}

// sandboxSaid reports that the sandbox itself failed, which would make each attempt look closed.
func sandboxSaid(output string) bool {
	return strings.HasPrefix(output, "sandbox-exec:") || strings.HasPrefix(output, "bwrap:") ||
		strings.HasPrefix(output, relayName+":")
}

// gets is an attempt that prints reached when the command succeeds.
func gets(command string) string { return command + " >/dev/null && echo " + reached }

// opens checks an attempt without the sandbox, where it has to work, and then inside.
func (w *world) opens(name, script string, want bool) {
	w.t.Helper()
	if output, err := w.run(false, script); !strings.Contains(output, reached) {
		w.t.Fatalf("%s: the control without the sandbox fails: %v: %s", name, err, output)
	}
	if output := w.inside(script); strings.Contains(output, reached) != want {
		w.t.Errorf("%s: open is %v: %s", name, !want, output)
	}
}

// listen serves reached on the network until the test ends.
func listen(t *testing.T, network, address string) string {
	t.Helper()
	return serve(t, network, address, http.HandlerFunc(
		func(out http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(out, reached) }))
}

// serve answers on the network until the test ends, and returns where.
func serve(t *testing.T, network, address string, handler http.Handler) string {
	t.Helper()
	listener, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: handler}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	return listener.Addr().String()
}

// socket is a path for a Unix socket, which has to be short.
func socket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "beech-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "s")
	listen(t, "unix", path)
	return path
}

func TestClosed(t *testing.T) {
	w := newWorld(t)
	w.env = append(w.env, "USERHOME="+w.home)
	attempts := map[string]string{
		"a key in the home folder":     gets(`cat "$KEY"`),
		"the values that Beech stores": gets(`cat "$BEECH/credentials.json"`),
		"another package":              gets(`cat "$BEECH/store/other/x"`),
		"the Git data of the project":  gets(`cat "$PROJECT/.git/config"`),
		"a write to the project":       gets(`touch "$PROJECT/new"`),
		"a write to the package":       gets(`touch "$PACKAGE/new"`),
		"a local address":              "curl -sS -m 5 http://" + listen(t, "tcp", "127.0.0.1:0"),
		"a local socket":               "curl -sS -m 5 --unix-socket " + socket(t) + " http://x/",
		"a list of the home folder":    gets(`ls -A "$USERHOME" | grep -qx .ssh`),
		"a link to the key":            gets(`ln -sf "$KEY" "$DATA/soft" && cat "$DATA/soft"`),
		"a hard link to the key":       gets(`ln -f "$KEY" "$DATA/hard"`),
	}
	if runtime.GOOS == "darwin" {
		maps.Copy(attempts, map[string]string{
			// Its file system finds ".git" in each letter case.
			"Git data in another case":            gets(`cat "$PROJECT/.GIT/config"`),
			"a sandbox of its own":                gets(`/usr/bin/sandbox-exec -p '(version 1)(allow default)' /bin/cat "$KEY" 2>/dev/null`),
			"a program that runs as another user": gets(`/bin/ps -p 1`),
			"the home of the account":             `/usr/bin/perl -e 'print "` + reached + `" if (getpwuid($<))[7]'`,
		})
	}
	for name, script := range attempts {
		w.opens(name, script, false)
	}
}

func TestSignalStaysInside(t *testing.T) {
	w := newWorld(t)
	for _, confined := range []bool{false, true} {
		victim := exec.Command("/bin/sleep", "30")
		if err := victim.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- victim.Wait() }()
		w.env = append(w.env, "VICTIM="+itoa(victim.Process.Pid))
		output, err := w.run(confined, gets(`kill -KILL "$VICTIM"`))
		w.env = w.env[:len(w.env)-1]
		if strings.Contains(output, reached) == confined || sandboxSaid(output) {
			t.Errorf("confined %v: %v: %s", confined, err, output)
		}
		if confined {
			select {
			case err := <-ended:
				t.Errorf("the process of another one ended: %v", err)
			default:
			}
			if err := victim.Process.Kill(); err != nil {
				t.Error(err)
			}
		}
		<-ended
	}
}

// A keychain that the package can read gives nothing, because the service that opens it is closed. It is a temporary
// one, made with a temporary home, so no search list changes.
func TestKeychainService(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the keychain of macOS")
	}
	w := newWorld(t)
	keychain := filepath.Join(w.limits.Data, "garden.keychain")
	security := func(args ...string) {
		t.Helper()
		command := exec.Command("/usr/bin/security", args...)
		command.Env = []string{"HOME=" + w.home, "CFFIXED_USER_HOME=" + w.home}
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("security %s: %v: %s", args[0], err, output)
		}
	}
	security("create-keychain", "-p", "pw", keychain)
	security("add-generic-password", "-a", "gardener", "-s", "beech-test", "-w", "planted", "-A", keychain)
	w.env = append(w.env, "CFFIXED_USER_HOME="+w.home)
	w.opens("a temporary keychain", gets(`/usr/bin/security find-generic-password -w -s beech-test "$DATA/garden.keychain"`),
		false)
}

func TestOpenAndPrivate(t *testing.T) {
	w := newWorld(t)
	for name, script := range map[string]string{
		"the package":         gets(`cat "$PACKAGE/packet"`),
		"its dependency":      gets(`cat "$BEECH/store/tools/spade"`),
		"the project":         gets(`cat "$PROJECT/beds.txt"`),
		"its data":            gets(`cat "$DATA/kept" && touch "$DATA/new"`),
		"a writable check":    gets(`test -w "$DATA" && test -w "$HOME" && test -w "$TMPDIR"`),
		"a temporary file":    gets(`mktemp -t bed.XXXXXX && touch "$TMPDIR/x"`),
		"a child and a pipe":  gets(`/bin/sh -c 'echo seed | grep -q seed'`),
		"the private home":    gets(`touch ~/note && cat "$CLAUDE_CONFIG_DIR/beech.json"`),
		"a removal in a root": gets(`mkdir "$DATA/d" && rm -r "$DATA/d"`),
	} {
		if output := w.inside(script); !strings.Contains(output, reached) {
			t.Errorf("%s: %s", name, output)
		}
	}
	got := w.inside(`echo "$HOME|$CLAUDE_CONFIG_DIR|$PYTHONDONTWRITEBYTECODE|${SSH_AUTH_SOCK-none}|${CLAUDE_ENV_FILE-none}"
cat "$CLAUDE_CONFIG_DIR/beech.json"`)
	home := filepath.Join(w.limits.State, "home")
	if want := home + "|" + home + "/.claude|1|none|none\nidentity\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Each package has its own Claude folder, so what one writes there never reaches another.
func TestSettingsStayWithTheirPackage(t *testing.T) {
	w := newWorld(t)
	w.inside(`echo '{"a":1}' >"$CLAUDE_CONFIG_DIR/settings.json"`)
	first := filepath.Join(w.limits.State, "home", ".claude", "settings.json")
	w.env = append(w.env, "FIRST="+first)
	w.limits.State = filepath.Join(w.limits.Home, "sandbox", "package", "garden", "other")
	w.limits.Data = filepath.Join(w.limits.Home, "data", "garden", "other")
	if got := w.inside(`cat "$CLAUDE_CONFIG_DIR/settings.json" "$FIRST"`); strings.Contains(got, `"a"`) {
		t.Errorf("read the settings of another package: %s", got)
	}
}

// A script with a fixed path to the Claude folder of the home works in the private home.
func TestFixedPluginPath(t *testing.T) {
	w := newWorld(t)
	got := w.inside(`mkdir -p ~/.claude/plugins && echo seeds >~/.claude/plugins/list && cat "$CLAUDE_CONFIG_DIR/plugins/list"`)
	if got != "seeds\n" {
		t.Errorf("%q", got)
	}
}

func TestNoStart(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the sandbox of macOS")
	}
	w := newWorld(t)
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	refused := func(name, want string) {
		t.Helper()
		if _, err := Wrap(command, w.limits); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		left, err := filepath.Glob(filepath.Join(w.limits.State, temporaryMark+"*"))
		if err != nil || len(left) > 0 {
			t.Errorf("%s: left %v %v", name, left, err)
		}
	}

	real := Program
	t.Cleanup(func() { Program, system = real, runtime.GOOS })
	Program = filepath.Join(w.home, "nothing")
	refused("no sandbox program", "is missing")
	Program = w.home
	refused("a folder in its place", "is missing")
	Program = real

	system = "plan9"
	refused("another system", "only on macOS and Linux")
	system = "darwin"

	w.limits.Grant.Network.Origins = []string{"example.invalid"}
	refused("an origin without a scheme", "does not start with")
	w.limits.Grant.Network.Origins = nil

	project := w.limits.Project
	w.limits.Project = filepath.Join(project, "a\nb")
	testrepo.Write(t, w.limits.Project, map[string]string{"x": ""})
	refused("a path with a line break", "cannot be in a sandbox profile")
	w.limits.Project = project

	if output := w.inside(gets("true")); !strings.Contains(output, reached) {
		t.Errorf("nothing was refused here: %s", output)
	}
}

// Paths go only as parameters, so no character of a path can change the profile.
func TestOddPath(t *testing.T) {
	w := newWorld(t)
	odd := filepath.Join(testrepo.Dir(t), `a ")(allow default) \ = ü'`)
	testrepo.Write(t, odd, map[string]string{"beds.txt": "beds"})
	w.limits.Project = odd
	w.env = append(w.env, "ODD="+odd)
	w.opens("the odd project", gets(`cat "$ODD/beds.txt"`), true)
	w.opens("the key", gets(`cat "$KEY"`), false)
}

func TestCheck(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the profile of macOS")
	}
	w := newWorld(t)
	started, err := Wrap(Command{Path: "/bin/sh", Args: []string{"sh"}, Env: w.env}, w.limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := started.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := started.Check(context.Background()); err != nil {
		t.Error(err)
	}
	// A profile that the sandbox cannot read.
	started.check = []string{Program, "-p", "(bad", "--", "/usr/bin/true"}
	if err := started.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "exit status 65") {
		t.Errorf("%v", err)
	}
}
