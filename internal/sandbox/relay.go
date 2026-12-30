package sandbox

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const (
	// RelayCommand is the argument with which Beech starts itself inside the sandbox of Linux. It is no command of a
	// person.
	RelayCommand = "sandbox-relay"
	proxyFlag    = "--proxy"
	// relayName starts each message of the relay about itself, and relayFailed is its exit code then.
	relayName   = "beech sandbox"
	relayFailed = 125
	// controlFile is where the signals come from, one byte each, and toGroup marks one for the whole group.
	controlFile = 3
	statusFile  = 4
	toGroup     = 0x80
)

// Passed are the signals that a program gets as if Beech were not between it and the caller.
var Passed = []os.Signal{
	syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2,
	syscall.SIGWINCH,
}

// RunRelay runs the relay and ends the process when Beech started it for that. Otherwise it does nothing.
func RunRelay() {
	if len(os.Args) > 1 && os.Args[1] == RelayCommand {
		if err := protectRelay(); err != nil {
			os.Exit(relayError(fmt.Errorf("protect the relay descriptors: %w", err)))
		}
		os.Exit(relay(os.Args[2:]))
	}
}

// relay starts the program inside the sandbox, passes it the signals from outside and returns its exit code. With a
// proxy, it also listens for it on the loopback of the sandbox and passes each connection to the socket.
func relay(args []string) int {
	socket, address := "", ""
	if len(args) > 3 && args[0] == proxyFlag {
		socket, address, args = args[1], args[2], args[3:]
	}
	if len(args) < 3 || args[0] != "--" {
		return relayError(errors.New("only Beech starts this"))
	}
	// A signal for the group of the program comes to the relay too, and must not end it before the program.
	survived := make(chan os.Signal, 1)
	for _, passed := range Passed {
		if !signal.Ignored(passed) {
			signal.Notify(survived, passed)
		}
	}
	if socket != "" {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return relayError(fmt.Errorf("listen for the proxy: %w", err))
		}
		go pipeTo(listener, socket)
	}
	syscall.CloseOnExec(controlFile)
	syscall.CloseOnExec(statusFile)
	program := &exec.Cmd{Path: args[1], Args: args[2:], Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if err := program.Start(); err != nil {
		return relayError(fmt.Errorf("cannot start the program, which may be in a folder that is closed: %w", err))
	}
	go passSignals(os.NewFile(controlFile, "signals"), program.Process)
	err := program.Wait()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return relayError(fmt.Errorf("wait for the program: %w", err))
	}
	if status, ok := program.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		// The wrapper can report only a numeric exit, so send the original cause separately.
		_, _ = syscall.Write(statusFile, []byte{byte(status.Signal())})
		return 128 + int(status.Signal())
	}
	return program.ProcessState.ExitCode()
}

func relayError(err error) int {
	fmt.Fprintf(os.Stderr, "%s: %v\n", relayName, err)
	return relayFailed
}

// passSignals sends each signal from outside to the program, or to the group as one for the group outside would.
func passSignals(control *os.File, program *os.Process) {
	one := make([]byte, 1)
	for {
		if _, err := control.Read(one); err != nil {
			return // reason: without Beech outside, the sandbox ends on its own
		}
		passed := syscall.Signal(one[0] &^ toGroup)
		// reason: a program that has ended takes no signal
		if one[0]&toGroup != 0 {
			_ = syscall.Kill(0, passed)
		} else {
			_ = program.Signal(passed)
		}
	}
}

func pipeTo(listener net.Listener, socket string) {
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = client.Close() }() // reason: it can be closed already
			proxy, err := net.Dial("unix", socket)
			if err != nil {
				return
			}
			defer func() { _ = proxy.Close() }() // reason: it can be closed already
			join(proxy, client, client)
		}()
	}
}
