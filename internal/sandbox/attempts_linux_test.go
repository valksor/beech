package sandbox

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestAccountsAndProcesses(t *testing.T) {
	w := newWorld(t)
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	victim := exec.Command("/bin/sleep", "30")
	victim.Env = []string{"PLANTED=of-another-process"}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := victim.Process.Kill(); err != nil {
			t.Error(err)
		}
		_ = victim.Wait() // reason: it was killed
	})
	w.env = append(w.env, "ACCOUNT="+account.HomeDir, "VICTIM="+itoa(victim.Process.Pid), "UID_="+account.Uid)

	w.opens("the home of the account", gets(`getent passwd "$UID_" | grep -q ":$ACCOUNT:"`), false)
	w.opens("the environment of another process", gets(`grep -q of-another-process "/proc/$VICTIM/environ"`), false)
	w.opens("its root", gets(`ls "/proc/$VICTIM/root/"`), false)
	got := w.inside(`getent passwd "$(id -u)" | cut -d: -f6; echo ~; echo x 2>/dev/null >/anywhere || echo read-only`)
	home := filepath.Join(w.limits.State, "home")
	if want := home + "\n" + home + "\nread-only\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var unlock int32
	var number uint32
	for _, call := range []struct {
		request uintptr
		value   unsafe.Pointer
	}{{syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)}, {syscall.TIOCGPTN, unsafe.Pointer(&number)}} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), call.request, uintptr(call.value)); errno != 0 {
			t.Fatal(errno)
		}
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.FormatUint(uint64(number), 10), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return master, slave
}

// A program in the sandbox cannot type into the terminal of the person, which it could to run a command there.
func TestTerminalInput(t *testing.T) {
	w := newWorld(t)
	w.withClient()
	master, slave := openPTY(t)
	t.Cleanup(func() {
		if err := errors.Join(slave.Close(), master.Close()); err != nil {
			t.Error(err)
		}
	})
	for _, confined := range []bool{false, true} {
		command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", attempt("tty", "-")}, Env: w.env}
		var files []*os.File
		if confined {
			started, err := Wrap(command, w.limits)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := started.Close(); err != nil {
					t.Error(err)
				}
			})
			command.Path, command.Args, command.Env, files = started.Path, started.Args, started.Env, started.Files()
		}
		var said strings.Builder
		process := &exec.Cmd{
			Path: command.Path, Args: command.Args, Env: command.Env, Stdin: slave, Stdout: &said, Stderr: &said,
			ExtraFiles: files, SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true},
		}
		if err := process.Run(); err != nil {
			t.Fatalf("confined %v: %v: %s", confined, err, said.String())
		}
		if strings.Contains(said.String(), reached) == confined {
			t.Errorf("confined %v: %q", confined, said.String())
		}
	}
}

// An abstract socket belongs to the network, so the sandbox has none of those outside without the grant "all".
func TestAbstractSocket(t *testing.T) {
	w := newWorld(t)
	w.withClient()
	name := "@beech-test-" + itoa(os.Getpid())
	listener, err := net.Listen("unix", name)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_ = connection.Close()
		}
	}()
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
		<-done
	})
	w.opens("an abstract socket", attempt("socket", name), false)
	w.limits.Grant.Network.Origins = []string{"https://example.invalid"}
	w.opens("an abstract socket with origins", attempt("socket", name), false)
}

// Git data of the project, also that of a repository in it, is covered, and with a folder to write it cannot change.
func TestGitDataIsCovered(t *testing.T) {
	w := newWorld(t)
	project := w.limits.Project
	testrepo.Write(t, project, map[string]string{
		"vendor/tool/.git/config": "[nested]", "sub/.GIT": "gitdir: planted", "hidden/x": "x",
	})
	if err := os.Chmod(filepath.Join(project, "hidden"), 0o100); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(filepath.Join(project, "hidden"), 0o700); err != nil {
			t.Error(err)
		}
	})
	attempts := map[string]string{
		"a repository in the project":   gets(`grep -q nested "$PROJECT/vendor/tool/.git/config"`),
		"a file in the place of one":    gets(`grep -q planted "$PROJECT/sub/.GIT"`),
		"a folder that cannot be shown": gets(`cat "$PROJECT/hidden/x"`),
	}
	for name, script := range attempts {
		w.opens(name, script, false)
	}
	w.limits.Grant = config.Grant{Git: true}
	for name, script := range attempts {
		w.opens("with the grant: "+name, script, true)
	}
}

// A link on the way to an opened path is there too.
func TestLinksAreMadeAgain(t *testing.T) {
	w := newWorld(t)
	testrepo.Write(t, w.home, map[string]string{"real/bin/trowel": "#!/bin/sh\necho dug\n", "real/notes/plan": "plan"})
	if err := os.Chmod(filepath.Join(w.home, "real", "bin", "trowel"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, "real", filepath.Join(w.home, "way"))
	w.env = append(w.env, "USERHOME="+w.home)
	w.limits.Grant.Read = []string{"~/way/notes"}
	w.limits.Programs = []string{filepath.Join(w.home, "way", "bin", "trowel")}
	w.opens("a granted folder by its link", gets(`cat "$USERHOME/way/notes/plan"`), true)
	w.opens("a program by its link", gets(`"$USERHOME/way/bin/trowel"`), true)
	w.opens("the rest behind the link", gets(`cat "$USERHOME/way/../.ssh/key"`), false)
}

// Signals reach the program through the sandbox, and its exit code comes back.
func TestSignalsAndExitCode(t *testing.T) {
	w := newWorld(t)
	for _, test := range []struct {
		script string
		want   int
	}{
		{"trap 'exit 7' TERM; echo ready; sleep 30 & wait", 7},
		{"echo ready; exec sleep 30", 128 + int(syscall.SIGTERM)},
	} {
		started, err := Wrap(Command{Path: "/bin/sh", Args: []string{"sh", "-c", test.script}, Env: w.env}, w.limits)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		process := exec.CommandContext(ctx, started.Path)
		process.Args, process.Env, process.ExtraFiles = started.Args, started.Env, started.Files()
		output, err := process.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(output).ReadString('\n'); err != nil || line != "ready\n" {
			t.Fatalf("%q %v", line, err)
		}
		if !started.Signal(syscall.SIGTERM, test.want == 7) {
			t.Error("the signal went nowhere")
		}
		var exit *exec.ExitError
		if err := process.Wait(); !errors.As(err, &exit) || exit.ExitCode() != test.want {
			t.Errorf("%q: %v", test.script, err)
		}
		cancel()
		if err := started.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestStartFailuresOfLinux(t *testing.T) {
	w := newWorld(t)
	started, err := Wrap(Command{Path: filepath.Join(w.home, "shed", "list"), Args: []string{"list"}, Env: w.env}, w.limits)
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
	var said strings.Builder
	process := &exec.Cmd{
		Path: started.Path, Args: started.Args, Env: started.Env, Stderr: &said, ExtraFiles: started.Files(),
	}
	err = process.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || !started.Failed(exit.ExitCode(), said.String()) {
		t.Errorf("a program that is closed: %v: %q", err, said.String())
	}
	started.check = []string{started.Path, "--nonsense"}
	if err := started.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("%v", err)
	}
}
