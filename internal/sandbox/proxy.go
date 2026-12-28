package sandbox

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/valksor/beech/internal/config"
)

const (
	// relayPort is where a program on Linux finds the proxy, in a network that only it has.
	relayPort = 3128
	// refusedKept bounds the list of hosts that a program could not reach.
	refusedKept = 20
	dialLimit   = 30 * time.Second
)

// A test replaces them, because tests need no network.
var (
	lookupHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	dialAddress = (&net.Dialer{Timeout: dialLimit}).DialContext
)

var (
	errRefused = errors.New("the host is not in the network grant")
	// shared is the address space of providers, which is as private as the others.
	shared = netip.MustParsePrefix("100.64.0.0/10")
	// local holds the addresses that mean this computer on some systems, and translated those that hold one of IPv4.
	local      = netip.MustParsePrefix("0.0.0.0/8")
	translated = netip.MustParsePrefix("64:ff9b::/96")
)

// proxy is the only way out of one program with a list of origins. It runs inside Beech and logs no address.
type proxy struct {
	allowed map[string]bool
	// port is where the program finds it, and address the URL that the variables of the program get.
	port    int
	address string
	// socket is set on Linux, where the program reaches the proxy through a file.
	socket, folder string
	credentials    string
	server         *http.Server
	forward        *httputil.ReverseProxy
	transport      *http.Transport
	notify         func(string)

	lock    sync.Mutex
	refused []string
	tunnels map[net.Conn]bool
	closed  bool
	running sync.WaitGroup
}

// exits is a proxy that no program can reach. It only knows its origins.
func exits(origins []config.Origin) *proxy {
	p := &proxy{allowed: map[string]bool{}}
	for _, origin := range origins {
		p.allowed[net.JoinHostPort(origin.Host, strconv.Itoa(origin.Port))] = true
	}
	return p
}

// Dialer connects Beech itself for a package, only to what the network of its grant has. refused are the hosts that it
// did not connect to.
func Dialer(network config.Network) (
	dial func(ctx context.Context, network, address string) (net.Conn, error), refused func() []string, err error,
) {
	if network.All {
		return dialAddress, func() []string { return nil }, nil
	}
	origins, err := parseOrigins(network)
	if err != nil {
		return nil, nil, err
	}
	p := exits(origins)
	return func(ctx context.Context, _, address string) (net.Conn, error) { return p.connect(ctx, address) }, p.hosts, nil
}

func parseOrigins(network config.Network) ([]config.Origin, error) {
	origins := make([]config.Origin, len(network.Origins))
	for i, text := range network.Origins {
		var err error
		if origins[i], err = config.ParseOrigin(text); err != nil {
			return nil, err
		}
	}
	return origins, nil
}

func startProxy(origins []config.Origin, system string, notify func(string)) (_ *proxy, err error) {
	p := exits(origins)
	p.notify, p.tunnels, p.port = notify, map[net.Conn]bool{}, relayPort
	password := rand.Text()
	p.credentials = "Basic " + base64.StdEncoding.EncodeToString([]byte("beech:"+password))

	network, address := "tcp", "127.0.0.1:0"
	if system == "linux" {
		// The path of a socket has to be short, so it is not in the Beech home.
		if p.folder, err = os.MkdirTemp("/tmp", "beech-proxy-"); err != nil {
			return nil, fmt.Errorf("make the folder of the proxy: %w", err)
		}
		p.socket = filepath.Join(p.folder, "proxy.sock")
		network, address = "unix", p.socket
	}
	listener, err := net.Listen(network, address)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start the proxy: %w", err), os.RemoveAll(p.folder))
	}
	if found, ok := listener.Addr().(*net.TCPAddr); ok {
		p.port = found.Port
	}
	p.address = (&url.URL{
		Scheme: "http", User: url.UserPassword("beech", password), Host: "127.0.0.1:" + strconv.Itoa(p.port),
	}).String()

	quiet := log.New(io.Discard, "", 0)
	p.transport = &http.Transport{DialContext: func(ctx context.Context, _, target string) (net.Conn, error) {
		return p.connect(ctx, target)
	}}
	p.forward = &httputil.ReverseProxy{
		Rewrite: func(*httputil.ProxyRequest) {}, Transport: p.transport, ErrorLog: quiet, FlushInterval: -1,
		ErrorHandler: func(out http.ResponseWriter, _ *http.Request, err error) { answerError(out, err) },
	}
	p.server = &http.Server{Handler: p, ErrorLog: quiet, ReadHeaderTimeout: dialLimit}
	p.running.Go(func() {
		// reason: it ends with close, and a program sees each other fault as no network
		_ = p.server.Serve(listener)
	})
	return p, nil
}

// proxyVariables are those that programs read for a proxy.
var proxyVariables = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy",
	"NODE_USE_ENV_PROXY",
}

func (p *proxy) environment(env []string) []string {
	env = without(env, proxyVariables)
	for _, name := range proxyVariables {
		switch name {
		case "NO_PROXY", "no_proxy":
			env = append(env, name+"=")
		case "NODE_USE_ENV_PROXY":
			env = append(env, name+"=1")
		default:
			env = append(env, name+"="+p.address)
		}
	}
	return env
}

func (p *proxy) close() error {
	err := p.server.Close()
	p.lock.Lock()
	p.closed = true
	// The server does not close what it gave to a tunnel.
	for connection := range p.tunnels {
		_ = connection.Close() // reason: it can be closed already
	}
	p.lock.Unlock()
	p.running.Wait()
	p.transport.CloseIdleConnections()
	if p.folder != "" {
		err = errors.Join(err, os.RemoveAll(p.folder))
	}
	return err
}

func (p *proxy) hosts() []string {
	p.lock.Lock()
	defer p.lock.Unlock()
	return slices.Clone(p.refused)
}

// refuse remembers a host once. The program chose its text, so only a name or an address is kept.
func (p *proxy) refuse(host, port string) {
	text := net.JoinHostPort(host, port)
	if _, err := config.ParseOrigin("http://" + text); err != nil {
		text = "a host with an odd name"
	}
	p.lock.Lock()
	known := slices.Contains(p.refused, text) || len(p.refused) >= refusedKept
	if !known {
		p.refused = append(p.refused, text)
	}
	p.lock.Unlock()
	if !known && p.notify != nil {
		p.notify(text)
	}
}

// connect is the one way to a server: the name has to be listed, and the address that it connects to is checked.
func (p *proxy) connect(ctx context.Context, target string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("read the address: %w", err)
	}
	host = config.NormalHost(host)
	if !p.allowed[net.JoinHostPort(host, port)] {
		p.refuse(host, port)
		return nil, errRefused
	}
	var addresses []netip.Addr
	literal := false
	if address, err := netip.ParseAddr(host); err == nil {
		addresses, literal = []netip.Addr{address}, true
	} else if addresses, err = lookupHost(ctx, host); err != nil {
		return nil, fmt.Errorf("look up the host: %w", err)
	}
	failed := error(errRefused)
	for _, address := range addresses {
		address = address.Unmap()
		// A person who lists an address, or localhost, names a local server.
		if !literal && !public(address) && (host != "localhost" || !address.IsLoopback()) {
			continue
		}
		connection, err := dialAddress(ctx, "tcp", net.JoinHostPort(address.String(), port))
		if err == nil {
			return connection, nil
		}
		failed = err
	}
	if errors.Is(failed, errRefused) {
		p.refuse(host, port)
	}
	return nil, failed
}

// public reports that the address is one of the internet, not of this computer or its network.
func public(address netip.Addr) bool {
	if translated.Contains(address) {
		bytes := address.As16()
		address = netip.AddrFrom4([4]byte(bytes[12:]))
	}
	return address.IsGlobalUnicast() && !address.IsPrivate() && !address.IsLoopback() &&
		!address.IsLinkLocalUnicast() && !shared.Contains(address) && !local.Contains(address)
}

func answerError(out http.ResponseWriter, err error) {
	if errors.Is(err, errRefused) {
		http.Error(out, "Beech: the sandbox refused this host", http.StatusForbidden)
		return
	}
	http.Error(out, "Beech: the host cannot be reached", http.StatusBadGateway)
}

func (p *proxy) ServeHTTP(out http.ResponseWriter, request *http.Request) {
	given := request.Header.Get("Proxy-Authorization")
	if subtle.ConstantTimeCompare([]byte(given), []byte(p.credentials)) != 1 {
		out.Header().Set("Proxy-Authenticate", `Basic realm="beech"`)
		http.Error(out, "Beech: the proxy needs its password", http.StatusProxyAuthRequired)
		return
	}
	switch {
	case request.Method == http.MethodConnect:
		p.tunnel(out, request)
	case request.URL.Scheme == "http" && request.URL.Host != "":
		host, port := request.URL.Hostname(), request.URL.Port()
		if port == "" {
			port = "80"
		}
		// Before the pool of connections, which would reuse one without a check.
		if !p.allowed[net.JoinHostPort(config.NormalHost(host), port)] {
			p.refuse(config.NormalHost(host), port)
			answerError(out, errRefused)
			return
		}
		p.forward.ServeHTTP(out, request)
	default:
		http.Error(out, "Beech: the proxy takes CONNECT and HTTP", http.StatusBadRequest)
	}
}

// tunnel passes bytes in both directions, after the check of the address.
func (p *proxy) tunnel(out http.ResponseWriter, request *http.Request) {
	server, err := p.connect(request.Context(), request.Host)
	if err != nil {
		answerError(out, err)
		return
	}
	client, buffered, err := http.NewResponseController(out).Hijack()
	if err != nil {
		_ = server.Close() // reason: the request has failed already
		answerError(out, err)
		return
	}
	if !p.hold(client, server) {
		return
	}
	defer p.release(client, server)
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// The buffer can hold what the client sent behind its request.
	join(server, client, io.MultiReader(io.LimitReader(buffered, int64(buffered.Reader.Buffered())), client))
}

func (p *proxy) hold(connections ...net.Conn) bool {
	p.lock.Lock()
	defer p.lock.Unlock()
	for _, connection := range connections {
		if p.closed {
			_ = connection.Close() // reason: the proxy ends
			continue
		}
		p.tunnels[connection] = true
	}
	if !p.closed {
		p.running.Add(1)
	}
	return !p.closed
}

func (p *proxy) release(connections ...net.Conn) {
	p.lock.Lock()
	defer p.lock.Unlock()
	for _, connection := range connections {
		delete(p.tunnels, connection)
		_ = connection.Close() // reason: it can be closed already
	}
	p.running.Done()
}

// join copies both directions until each one ends. fromClient reads the client with what is buffered of it.
func join(server, client net.Conn, fromClient io.Reader) {
	var other sync.WaitGroup
	other.Go(func() { pass(client, server) })
	pass(server, fromClient)
	other.Wait()
}

// pass copies one direction, and tells the other side that nothing more comes.
func pass(to net.Conn, from io.Reader) {
	// reason: an end of a connection is its normal end
	_, err := io.Copy(to, from)
	half, ok := to.(interface{ CloseWrite() error })
	if err == nil && ok {
		_ = half.CloseWrite() // reason: it can be closed already
		return
	}
	_ = to.Close() // reason: it can be closed already
}
