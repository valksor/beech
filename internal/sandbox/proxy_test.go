package sandbox

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
)

// site serves reached, and sends /away to another address and /stay to itself.
func site(t *testing.T, away string) string {
	t.Helper()
	return serve(t, "tcp", "127.0.0.1:0", http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/away":
			http.Redirect(out, request, "http://"+away+"/", http.StatusFound)
		case "/stay":
			http.Redirect(out, request, "/", http.StatusFound)
		default:
			_, _ = io.WriteString(out, reached)
		}
	}))
}

// names makes these names resolve, and leads the addresses that are not of this computer to one server.
func names(t *testing.T, server string) {
	t.Helper()
	lookup, dial := lookupHost, dialAddress
	t.Cleanup(func() { lookupHost, dialAddress = lookup, dial })
	found := map[string]string{"far.test": "203.0.113.5", "garden.test": "127.0.0.1", "shed.test": "10.1.2.3"}
	lookupHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if address, ok := found[host]; ok {
			return []netip.Addr{netip.MustParseAddr(address)}, nil
		}
		if host == "localhost" {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, errors.New("no such name in this test")
	}
	// A check that is missing would reach the server this way too.
	dialAddress = func(ctx context.Context, network, address string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(address); err != nil || host != "127.0.0.1" {
			address = server
		}
		return dial(ctx, network, address)
	}
}

func portOf(t *testing.T, address string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// withClient lets the world run the test binary as the program of an attempt.
func (w *world) withClient() {
	w.t.Helper()
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	w.limits.Programs = []string{self}
	w.env = append(w.env, "CLIENT="+self)
}

func attempt(how, target string) string {
	return `"$CLIENT" ` + clientMark + " " + how + " '" + target + "'"
}

func TestOrigins(t *testing.T) {
	w := newWorld(t)
	w.withClient()
	other := site(t, "127.0.0.1:1")
	listed := site(t, other)
	local := site(t, other)
	port, localPort := portOf(t, listed), portOf(t, local)
	names(t, listed)
	origins := []string{
		"http://127.0.0.1:" + port, "http://far.test:" + port, "http://garden.test:" + port,
		"http://shed.test:" + port, "http://localhost:" + localPort,
	}

	// Each server works without the sandbox.
	for _, address := range []string{listed, other, local} {
		if output, err := w.run(false, attempt("direct", "http://"+address)); err != nil || output != reached+"\n" {
			t.Fatalf("%s: %v: %q", address, err, output)
		}
	}
	tries := map[string]struct {
		how, target string
		open        bool
	}{
		"a listed address":                {"get", "http://127.0.0.1:" + port, true},
		"a tunnel to it":                  {"connect", "127.0.0.1:" + port, true},
		"a listed name":                   {"get", "http://far.test:" + port, true},
		"a tunnel to a listed name":       {"connect", "far.test:" + port, true},
		"localhost that is listed":        {"get", "http://localhost:" + localPort, true},
		"a redirect on the same server":   {"get", "http://127.0.0.1:" + port + "/stay", true},
		"another name of the same server": {"get", "http://localhost:" + port, false},
		"another port":                    {"get", "http://" + other, false},
		"a tunnel to another port":        {"connect", other, false},
		"a direct connection":             {"direct", "http://127.0.0.1:" + port, false},
		"a direct connection elsewhere":   {"direct", "http://" + other, false},
		"a name that is loopback":         {"get", "http://garden.test:" + port, false},
		"a name that is private":          {"get", "http://shed.test:" + port, false},
		"a tunnel to a private name":      {"connect", "shed.test:" + port, false},
		"a wrong password":                {"wrong", "http://127.0.0.1:" + port, false},
		"a redirect to another host":      {"get", "http://127.0.0.1:" + port + "/away", false},
	}
	w.limits.Grant.Network.Origins = origins
	for name, try := range tries {
		output := w.inside(attempt(try.how, try.target))
		if got := output == reached+"\n"; got != try.open {
			t.Errorf("%s: open is %v: %q", name, got, output)
		}
	}
	w.inside(attempt("get", "http://"+other) + "; " + attempt("get", "http://"+other) + "; " +
		attempt("get", "http://shed.test:"+port) + "; " + attempt("get", "http://127.0.0.1:"+port))
	want := []string{other, "shed.test:" + port}
	if !slices.Equal(w.refused, want) {
		t.Errorf("refused %q, want %q", w.refused, want)
	}

	for name, grant := range map[string]config.Network{"all": {All: true}, "nothing": {}} {
		w.limits.Grant.Network = grant
		for _, how := range []string{"direct", "get"} {
			output := w.inside(attempt(how, "http://"+other))
			if got := output == reached+"\n"; got != grant.All {
				t.Errorf("%s, %s: open is %v: %q", name, how, got, output)
			}
		}
	}
}

// The variables lead to the proxy, and none of the client's stays.
func TestProxyVariables(t *testing.T) {
	w := newWorld(t)
	w.env = append(w.env, "HTTP_PROXY=http://elsewhere.invalid", "NO_PROXY=*", "no_proxy=*")
	w.limits.Grant.Network.Origins = []string{"https://example.invalid"}
	got := w.inside(`echo "$HTTP_PROXY"; echo "$https_proxy"; echo "$ALL_PROXY"; ` +
		`echo "[$NO_PROXY$no_proxy] $NODE_USE_ENV_PROXY"`)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 4 || lines[0] != lines[1] || lines[1] != lines[2] || lines[3] != "[] 1" ||
		!strings.HasPrefix(lines[0], "http://beech:") || !strings.Contains(lines[0], "@127.0.0.1:") {
		t.Errorf("%q", got)
	}
}

func TestPublicAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"203.0.113.5": true, "1.1.1.1": true, "2606:4700::1111": true, "64:ff9b::101:101": true,
		"127.0.0.1": false, "::1": false, "10.0.0.1": false, "172.16.0.1": false, "192.168.1.1": false,
		"169.254.1.1": false, "fe80::1": false, "fd00::1": false, "0.0.0.0": false, "0.1.2.3": false, "::": false,
		"100.64.0.1": false, "224.0.0.1": false, "255.255.255.255": false, "64:ff9b::a00:1": false,
		"64:ff9b::7f00:1": false,
	} {
		if got := public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}

// The program chooses what it asks for, so only a name or an address reaches a message, and the list ends.
func TestRefusedHostsAreSafeAndBounded(t *testing.T) {
	var heard []string
	p := &proxy{notify: func(host string) { heard = append(heard, host) }}
	p.refuse("evil\x1b[31m.example", "80")
	p.refuse("run this now", "80")
	p.refuse("::1", "80")
	p.refuse("::1", "80")
	want := []string{"a host with an odd name", "[::1]:80"}
	if !slices.Equal(p.hosts(), want) || !slices.Equal(heard, want) {
		t.Errorf("%q %q", p.hosts(), heard)
	}
	for i := range 100 {
		p.refuse("a.example", itoa(i+1))
	}
	if len(p.hosts()) != refusedKept || len(heard) != refusedKept {
		t.Errorf("%d %d", len(p.hosts()), len(heard))
	}
}

// Beech itself connects for a confined hook with the checks of the proxy.
func TestDialer(t *testing.T) {
	names(t, site(t, ""))
	dial, refused, err := Dialer(config.Network{Origins: []string{"http://far.test", "http://shed.test", "http://garden.test"}})
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]bool{
		"far.test:80": true, "far.test:443": false, "shed.test:80": false, "garden.test:80": false, "other.test:80": false,
	} {
		connection, err := dial(t.Context(), "tcp", address)
		if (err == nil) != want {
			t.Errorf("%s: %v", address, err)
		}
		if connection != nil {
			_ = connection.Close() // reason: the test only needs the connection
		}
	}
	if got := refused(); len(got) != 4 {
		t.Errorf("%v", got)
	}
	if _, _, err := Dialer(config.Network{Origins: []string{"nonsense"}}); err == nil {
		t.Error("an origin that cannot be read")
	}
}
