package sandbox

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// clientMark makes the test binary the program that an attempt runs.
const clientMark = "beech-test-client"

func TestMain(m *testing.M) {
	RunRelay()
	if len(os.Args) > 3 && os.Args[1] == clientMark {
		said, err := client(os.Args[2], os.Args[3])
		fmt.Println(said)
		// Not os.Exit: with -cover, it adds a warning to the output that the tests compare.
		if err != nil {
			fmt.Println(err)
			syscall.Exit(1)
		}
		syscall.Exit(0)
	}
	os.Exit(m.Run())
}

// client makes one attempt as a program in the sandbox would, and says reached when it works.
func client(how, target string) (string, error) {
	switch how {
	case "variables":
		return strconv.Itoa(len(os.Environ())), nil
	case "tty":
		return tty()
	case "socket":
		connection, err := net.Dial("unix", target)
		if err != nil {
			return "", err
		}
		return reached, connection.Close()
	}
	// ProxyFromEnvironment sends nothing for this computer through a proxy, so the proxy is set here.
	var proxy *url.URL
	if given := os.Getenv("HTTP_PROXY"); given != "" && how != "direct" {
		found, err := url.Parse(given)
		if err != nil {
			return "", err
		}
		if proxy = found; how == "wrong" {
			proxy.User = url.UserPassword("beech", "guess")
		}
	}
	if how == "connect" {
		return connect(proxy, target)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	caller := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	answer, err := caller.Get(target)
	if err != nil {
		return "", err
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(answer.Body)
	if answer.StatusCode != http.StatusOK {
		return answer.Status, err
	}
	return string(body), err
}

// connect asks the proxy for a tunnel and sends a request through it.
func connect(proxy *url.URL, target string) (string, error) {
	if proxy == nil {
		return "no proxy", nil
	}
	connection, err := net.DialTimeout("tcp", proxy.Host, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = connection.Close() }()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	password, _ := proxy.User.Password()
	request := &http.Request{Method: http.MethodConnect, Host: target, URL: &url.URL{Opaque: target}, Header: http.Header{}}
	request.SetBasicAuth(proxy.User.Username(), password)
	request.Header.Set("Proxy-Authorization", request.Header.Get("Authorization"))
	request.Header.Del("Authorization")
	if err := request.Write(connection); err != nil {
		return "", err
	}
	reader := bufio.NewReader(connection)
	answer, err := http.ReadResponse(reader, request)
	if err != nil {
		return "", err
	}
	if answer.StatusCode != http.StatusOK {
		return answer.Status, nil
	}
	if _, err := io.WriteString(connection, "GET / HTTP/1.1\r\nHost: "+target+"\r\nConnection: close\r\n\r\n"); err != nil {
		return "", err
	}
	all, err := io.ReadAll(reader)
	_, body, _ := strings.Cut(string(all), "\r\n\r\n")
	return body, err
}

// tty says whether the terminal of the person can be opened or typed into.
func tty() (string, error) {
	push := func(fd uintptr) bool {
		letter := byte('x')
		_, _, failed := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCSTI, uintptr(unsafe.Pointer(&letter)))
		return failed == 0
	}
	var said []string
	if push(0) {
		said = append(said, reached+" by its input")
	}
	if terminal, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		said = append(said, reached+" by /dev/tty")
		_ = terminal.Close()
	}
	return strings.Join(said, ", "), nil
}
