package main

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func install(t *testing.T, repo string) {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
}

// noRole keeps a role of the shell that runs the tests away from them.
func noRole(t *testing.T) {
	t.Helper()
	t.Setenv(scope.RoleEnv, "")
	if err := os.Unsetenv(scope.RoleEnv); err != nil {
		t.Fatal(err)
	}
}

// sown installs the example and turns on seeds, and with it tools, in the returned directory.
func sown(t *testing.T, roles string) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	install(t, testrepo.Example(t))
	dir = testrepo.Dir(t)
	if roles == "" {
		roles = "{}"
	}
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"garden","directory":%q,"packages":["seeds@garden"]}],"roles":%s}`, dir, roles)})
	return beech, dir
}

func seeds(t *testing.T, dir string) catalog.Package {
	t.Helper()
	found, err := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}).Package("seeds@garden")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// beechIn starts beech in dir and returns both outputs apart.
func beechIn(t *testing.T, dir string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	return beechWith(t, dir, "", args...)
}

func beechWith(t *testing.T, dir, input string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	run := command(t, args...)
	run.Dir, run.Stdin = dir, strings.NewReader(input)
	var out, problems strings.Builder
	run.Stdout, run.Stderr = &out, &problems
	err = run.Run()
	return out.String(), problems.String(), err
}

func TestRunUsesTheDependency(t *testing.T) {
	_, dir := sown(t, "")
	pkg := seeds(t, dir)
	stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", filepath.Join(pkg.Root, "scripts", "sow.sh"), "100")
	if err != nil || stderr != "" || stdout != "4 rows\nleave 25 cm between rows\n" {
		t.Errorf("%v: %q %q", err, stdout, stderr)
	}
}

func TestRunGivesOnlyTheListedVariables(t *testing.T) {
	beech, dir := sown(t, "")
	pkg := seeds(t, dir)
	listed := []string{
		"HOME=" + os.Getenv("HOME"), "USER=gardener", "LOGNAME=gardener", "SHELL=/bin/sh", "LANG=C", "LC_ALL=C",
		"LC_OWN=C", "TERM=dumb", "TZ=UTC", "TMPDIR=" + t.TempDir(), "SSH_AUTH_SOCK=/nowhere",
	}
	planted := []string{
		"CLIENT_TOKEN=secret", "BEECH_ROLE=default", "CLAUDE_CODE_SESSION_ID=1", "GIT_DIR=/elsewhere",
		"XLC_ALL=C", "CLAUDE_PROJECT_DIR=/elsewhere", "PATH=/client/bin:relative::/usr/bin",
		"PLUGIN_ROOT=/elsewhere", "PLUGIN_DATA=/elsewhere",
	}
	start := func(args ...string) string {
		t.Helper()
		run := command(t, append([]string{"run", "seeds@garden", "--"}, args...)...)
		run.Dir = dir
		own := run.Env[len(run.Env)-2:] // what makes the test binary act as beech
		run.Env = slices.Concat([]string{"BEECH_HOME=" + beech}, listed, planted, own)
		output, err := run.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return string(output)
	}

	// awk prints only the names, and adds none as a shell does.
	got := strings.Fields(start("awk", `BEGIN { for (name in ENVIRON) print name }`))
	slices.Sort(got)
	want := []string{"CLAUDE_CONFIG_DIR", "CLAUDE_PLUGIN_DATA", "CLAUDE_PLUGIN_ROOT", "CLAUDE_PROJECT_DIR", "PATH",
		"PLUGIN_DATA", "PLUGIN_ROOT"}
	for _, entry := range listed {
		name, _, _ := strings.Cut(entry, "=")
		want = append(want, name)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("names:\n%v\nwant:\n%v", got, want)
	}

	values := strings.Split(start("sh", "-c",
		`printf '%s\n' "$PATH" "$CLAUDE_PLUGIN_ROOT" "$CLAUDE_PLUGIN_DATA" "$CLAUDE_PROJECT_DIR" "$USER" `+
			`"$PLUGIN_ROOT" "$PLUGIN_DATA"`), "\n")
	path := strings.Join([]string{
		filepath.Join(beech, "runtimes"), filepath.Join(pkg.Root, "bin"), filepath.Join(pkg.Requires[0], "bin"),
		"/client/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin",
	}, ":")
	data := filepath.Join(beech, "data", "garden", "seeds")
	for i, want := range []string{path, pkg.Root, data, dir, "gardener", pkg.Root, data} {
		if values[i] != want {
			t.Errorf("value %d is %q, want %q", i, values[i], want)
		}
	}
}

func TestRunIsADirectStart(t *testing.T) {
	_, dir := sown(t, "")
	work := filepath.Join(dir, "beds")
	testrepo.Write(t, work, map[string]string{"own.sh": "#!/bin/sh\necho from here\n"})
	if err := os.Chmod(filepath.Join(work, "own.sh"), 0o755); err != nil {
		t.Fatal(err)
	}

	run := command(t, "run", "seeds", "--", "sh", "-c", `pwd -P; cat; echo problem >&2; exit 7`)
	run.Dir, run.Stdin = work, strings.NewReader("typed\n")
	var out, problems strings.Builder
	run.Stdout, run.Stderr = &out, &problems
	var exit *exec.ExitError
	if err := run.Run(); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Errorf("exit: %v", err)
	}
	if out.String() != work+"\ntyped\n" || problems.String() != "problem\n" {
		t.Errorf("%q %q", out.String(), problems.String())
	}

	// A relative command starts at the working directory, which stays.
	stdout, stderr, err := beechIn(t, work, "run", "seeds", "--", "./own.sh")
	if err != nil || stdout != "from here\n" {
		t.Errorf("relative: %v %q %q", err, stdout, stderr)
	}
	// A command without "/" is not looked up in the working directory.
	stdout, stderr, err = beechIn(t, work, "run", "seeds", "--", "own.sh")
	if err == nil || stdout != "" || !strings.Contains(stderr, `"own.sh" is not on PATH`) {
		t.Errorf("not on PATH: %v %q %q", err, stdout, stderr)
	}
	stdout, stderr, err = beechIn(t, work, "run", "seeds", "--", "./absent")
	if err == nil || stdout != "" || !strings.Contains(stderr, `start "./absent"`) {
		t.Errorf("absent: %v %q %q", err, stdout, stderr)
	}
}

func TestRunKeepsEachArgument(t *testing.T) {
	_, dir := sown(t, "")
	arguments := []string{"a b", `"quoted"`, "it's", "-x", "--", "--role", "other", "", "$HOME", "*"}
	stdout, stderr, err := beechIn(t, dir, append([]string{"run", "seeds", "--", "printf", `[%s]\n`}, arguments...)...)
	want := "[" + strings.Join(arguments, "]\n[") + "]\n"
	if err != nil || stdout != want {
		t.Errorf("%v: %q %q", err, stdout, stderr)
	}
}

// waiting starts a program that says when it runs, and waits until the test ends it.
func waiting(t *testing.T, dir, script string) (*exec.Cmd, func() (string, error)) {
	t.Helper()
	run := command(t, "run", "seeds", "--", "sh", "-c", script)
	run.Dir = dir
	input, err := run.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(output)
	first, err := lines.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return run, func() (string, error) {
		if err := input.Close(); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(first), run.Wait()
	}
}

func TestRunKeepsTheProcess(t *testing.T) {
	_, dir := sown(t, "")
	run, end := waiting(t, dir, `echo $$; read line || true`)
	if pid, err := end(); err != nil || pid != strconv.Itoa(run.Process.Pid) {
		t.Errorf("the program has the ID %s and not %d: %v", pid, run.Process.Pid, err)
	}

	run, end = waiting(t, dir, `trap 'exit 9' TERM; echo ready; while :; do sleep 0.1; done`)
	if err := run.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if _, err := end(); !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Errorf("a stop signal that the program handles: %v", err)
	}

	// Without a handler, the signal ends the program as in a direct start.
	run, end = waiting(t, dir, `echo ready; exec sleep 30`)
	if err := run.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_, err := end()
	status, ok := run.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("a stop signal: %v", err)
	}
}

func TestRunHoldsTheSnapshot(t *testing.T) {
	_, dir := sown(t, "")
	file, err := os.Open(filepath.Join(seeds(t, dir).Snapshots[0], "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	// What a cleanup would ask for.
	exclusive := func() error {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return err
		}
		return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}
	if err := exclusive(); err != nil {
		t.Fatalf("before: %v", err)
	}
	_, end := waiting(t, dir, `echo ready; read line || true`)
	if err := exclusive(); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("while the program runs: %v", err)
	}
	if _, err := end(); err != nil {
		t.Fatal(err)
	}
	// A busy computer can take a moment to let go of the lock of a program that ended.
	err = exclusive()
	for until := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(until); err = exclusive() {
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Errorf("after: %v", err)
	}
}

func TestRunInAReadOnlyHome(t *testing.T) {
	beech, dir := sown(t, "")
	if err := os.Chmod(beech, 0o500); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", "echo", "ran")
	if err != nil || stdout != "ran\n" {
		t.Fatalf("%v: %q %q", err, stdout, stderr)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "beech: warning: cannot make the folders") {
		t.Errorf("one warning: %q", stderr)
	}
	if _, err := os.Lstat(filepath.Join(beech, "claude")); !os.IsNotExist(err) {
		t.Errorf("the test needs a folder that cannot be written: %v", err)
	}
}

func TestRunFolders(t *testing.T) {
	beech, dir := sown(t, "")
	other := testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{"file": "x"})
	testrepo.Commit(t, dir)
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, dir, "", "worktree", "add", "--quiet", "--detach", tree)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[` +
		`{"name":"b","global":true,"packages":["seeds@garden"]},{"name":"a","global":true}]}`})

	folder := func(in string) string {
		t.Helper()
		stdout, stderr, err := beechIn(t, in, "run", "seeds", "--", "sh", "-c",
			`printf '%s' "$CLAUDE_CONFIG_DIR"; test -d "$CLAUDE_PLUGIN_DATA"`)
		if err != nil || stderr != "" {
			t.Fatalf("%s: %v: %q %q", in, err, stdout, stderr)
		}
		var project struct {
			Directory string   `json:"directory"`
			Rules     []string `json:"rules"`
		}
		data := testrepo.Read(t, filepath.Join(stdout, "beech.json"))
		if err := json.Unmarshal([]byte(data), &project); err != nil ||
			project.Directory != in || !slices.Equal(project.Rules, []string{"a", "b"}) {
			t.Errorf("%s: beech.json: %v: %s", in, err, data)
		}
		if filepath.Dir(stdout) != filepath.Join(beech, "claude") || len(filepath.Base(stdout)) != 32 {
			t.Errorf("folder %q", stdout)
		}
		for _, private := range []string{stdout, filepath.Join(beech, "data", "garden", "seeds")} {
			if info, err := os.Stat(private); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("%s: %v", private, err)
			}
		}
		return stdout
	}
	first := folder(dir)
	if again := folder(dir); again != first {
		t.Errorf("the same project: %q and %q", first, again)
	}
	if second, third := folder(other), folder(tree); first == second || first == third || second == third {
		t.Errorf("own folders: %q %q %q", first, second, third)
	}
}

// An agent that changed the folder of its shell still works for its project.
func TestRunProject(t *testing.T) {
	_, dir := sown(t, "")
	testrepo.Write(t, dir, map[string]string{"sub/file": "x"})
	other := testrepo.Dir(t)
	show := []string{"seeds", "--", "sh", "-c", `printf '%s\n' "$CLAUDE_PROJECT_DIR" "$CLAUDE_CONFIG_DIR" "$(pwd -P)"`}
	try := func(in string, project ...string) []string {
		t.Helper()
		stdout, stderr, err := beechIn(t, in, slices.Concat([]string{"run"}, project, show)...)
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if err != nil || stderr != "" || len(lines) != 3 {
			t.Fatalf("%s %v: %v: %q %q", in, project, err, stdout, stderr)
		}
		return lines
	}
	want := try(dir)
	if want[0] != dir || want[2] != dir {
		t.Fatalf("in the project: %q", want)
	}
	sub := filepath.Join(dir, "sub")
	for _, run := range [][]string{{other, "--project", dir}, {sub, "--project=" + dir}, {sub, "--project", ".."}} {
		if got := try(run[0], run[1:]...); !slices.Equal(got, []string{want[0], want[1], run[0]}) {
			t.Errorf("%v: %q, want the project of %q", run, got, want)
		}
	}
	for project, reason := range map[string]string{
		other:                         `"seeds" is not available in`,
		"":                            "the project directory is empty",
		filepath.Join(dir, "missing"): "missing",
	} {
		stdout, stderr, err := beechIn(t, dir, slices.Concat([]string{"run", "--project", project}, show)...)
		if err == nil || stdout != "" || !strings.Contains(stderr, reason) {
			t.Errorf("project %q: %v: %q %q", project, err, stdout, stderr)
		}
	}
}

func TestRunRefusesTheCaller(t *testing.T) {
	_, dir := sown(t, `{"reader":{"all":true},"writer":{"packages":["seeds@garden"],"write":true}}`)
	marker := filepath.Join(t.TempDir(), "marker")
	try := func(in string, args ...string) string {
		t.Helper()
		stdout, stderr, err := beechIn(t, in, slices.Concat([]string{"run"}, args, []string{"--", "touch", marker})...)
		_, missing := os.Lstat(marker)
		if (err == nil) != (missing == nil) || stdout != "" {
			t.Fatalf("%v: %v, but the program ran: %v, %q %q", args, err, missing == nil, stdout, stderr)
		}
		if err == nil {
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			return ""
		}
		return stderr
	}
	for _, args := range [][]string{{"seeds"}, {"seeds@garden", "--role", "writer"}, {"--role=writer", "seeds"}} {
		if got := try(dir, args...); got != "" {
			t.Errorf("%v must run: %s", args, got)
		}
	}
	for want, args := range map[string][]string{
		"the role may not run programs":     {"seeds", "--role", "reader"},
		`no role has the name "nobody"`:     {"seeds", "--role", "nobody"},
		`"tools" is not available in`:       {"tools", "--role", "writer"},
		`"absent" is not available in`:      {"absent"},
		"the role is empty":                 {"seeds", "--role", ""},
		`"seeds@other" is not available in`: {"seeds@other"},
	} {
		if got := try(dir, args...); !strings.Contains(got, want) {
			t.Errorf("%v: %q has no %q", args, got, want)
		}
	}
	if got := try(testrepo.Dir(t), "seeds"); !strings.Contains(got, `"seeds" is not available in`) {
		t.Errorf("another directory: %s", got)
	}
	t.Setenv(scope.RoleEnv, "reader")
	if got := try(dir, "seeds"); !strings.Contains(got, "the role may not run programs") {
		t.Errorf("the role of the environment: %s", got)
	}
	if got := try(dir, "seeds", "--role", "writer"); !strings.Contains(got, "use one value") {
		t.Errorf("two roles: %s", got)
	}
}

// The line of load, copied into a shell that does not have BEECH_HOME, runs a script of the package.
func TestRunLineOfLoad(t *testing.T) {
	_, dir := sown(t, `{"writer":{"all":true,"write":true}}`)
	script := filepath.Join(seeds(t, dir).Root, "scripts", "sow.sh")
	for _, given := range []bool{true, false} {
		role := scope.DefaultRole
		if given {
			role = "writer"
		}
		view := catalog.Resolve(catalog.Caller{Dir: dir, Role: role, RoleGiven: given})
		item, err := view.Find("seeds:harvest", "")
		if err != nil {
			t.Fatal(err)
		}
		text, err := view.Text(item, "")
		if err != nil {
			t.Fatal(err)
		}
		_, after, found := strings.Cut(text, catalog.RunHeader)
		line, _, _ := strings.Cut(after, "\n")
		if !found || !strings.HasPrefix(line, "BEECH_HOME=") || strings.Contains(line, "--role writer") != given ||
			strings.Contains(line, "--role") != given ||
			!strings.HasSuffix(line, " run "+map[bool]string{true: "--role writer "}[given]+"--project "+dir+" 'seeds@garden' -- <command>") {
			t.Fatalf("given %v: %q in\n%s", given, line, text)
		}
		run := command(t) // for its environment
		bare := slices.DeleteFunc(run.Env, func(entry string) bool { return strings.HasPrefix(entry, "BEECH_HOME=") })
		shell := exec.Command("sh", "-c", strings.Replace(line, "<command>", `"$SCRIPT" 50`, 1))
		shell.Dir, shell.Env = t.TempDir(), append(bare, "SCRIPT="+script)
		output, err := shell.CombinedOutput()
		if err != nil || string(output) != "2 rows\nleave 25 cm between rows\n" {
			t.Errorf("given %v: %v: %s", given, err, output)
		}
	}
}
