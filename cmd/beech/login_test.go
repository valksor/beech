package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testlogin"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	// openedFile gets each address that beech would open, and with visits the stand-in also goes there.
	openedFile = "BEECH_TEST_OPENED"
	visits     = "BEECH_TEST_VISIT"
)

// standInBrowser is the browser of the tests. It runs inside the program under test.
func standInBrowser(address string) error {
	name := os.Getenv(openedFile)
	if name == "" {
		return errors.New("a test opens no browser")
	}
	if err := os.WriteFile(name, []byte(address), 0o600); err != nil {
		return err
	}
	if os.Getenv(visits) != "" {
		go func() { _, _, _ = testlogin.Browse(address) }() // reason: the program waits for the answer, or the test fails
	}
	return nil
}

type loginShed struct {
	g                   *testlogin.Garden
	beech, repo, opened string
}

// settingBarn and settingBeds are the rules that turn on the server of a person, and the package again.
func settingBarn(c *config.Config) {
	if !slices.Contains(c.Rules[0].Items, "server/barn") {
		c.Rules[0].Items = append(c.Rules[0].Items, "server/barn")
	}
}

func settingBeds(c *config.Config) {
	if len(c.Rules) == 0 {
		c.Rules = []config.Rule{{Name: "r", Global: true}}
	}
	c.Rules[0].Packages = []string{"beds@shed"}
}

// orchardWithLogin installs beds with a server that needs a login, and turns it on.
func orchardWithLogin(t *testing.T) loginShed {
	t.Helper()
	beech := testrepo.Isolate(t)
	noRole(t)
	g := testlogin.New(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json":                  `{"mcpServers":{"almanac":{"type":"http","url":"` + g.URL + `"}}}`,
		"beds/skills/s/SKILL.md":          "Beds.\n",
	})
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"rules":[{"name":"r","global":true,"packages":["beds@shed"]}]}`})
	opened := filepath.Join(t.TempDir(), "opened")
	t.Setenv(openedFile, opened)
	t.Setenv(visits, "1")
	return loginShed{g: g, beech: beech, repo: repo, opened: opened}
}

// unleaked fails when a text, or a file apart from credentials.json, has a token, a code or a client secret.
func (s loginShed) unleaked(t *testing.T, texts ...string) {
	t.Helper()
	planted := s.g.Planted()
	err := filepath.WalkDir(os.Getenv("HOME"), func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() || found.Name() == "credentials.json" {
			return err
		}
		texts = append(texts, testrepo.Read(t, name))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range texts {
		for _, secret := range planted {
			if strings.Contains(text, secret) {
				t.Errorf("%q is in:\n%s", secret, text)
			}
		}
	}
}

func logins(t *testing.T) []secrets.Entry {
	t.Helper()
	var found []secrets.Entry
	for _, entry := range kept(t) {
		if entry.Login {
			found = append(found, entry)
		}
	}
	return found
}

// loggedIn logs in with the browser of the tests.
func loggedIn(t *testing.T, name string) string {
	t.Helper()
	output, err := inTerminal(t, "yes\n", "server", "login", name)
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "Logged in to "+name+".", "tools: 3")
	return output
}

func TestServerLogin(t *testing.T) {
	s := orchardWithLogin(t)
	output, err := plain(t, "yes\n", "server", "login", "almanac")
	if err == nil || !strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = plain(t, "yes\n", "server", "logout", "almanac")
	if err == nil || !strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	if headers, _ := s.g.Requests(); len(headers) != 0 {
		t.Errorf("%d requests without a terminal", len(headers))
	}

	no, err := inTerminal(t, "no\n", "server", "login", "almanac")
	if err == nil {
		t.Errorf("a no logged in: %s", no)
	}
	contains(t, no, "Login to the server almanac (beds@shed:almanac)", "server: "+strings.TrimSuffix(s.g.URL, "/mcp"),
		"login service: "+s.g.Service, "scopes: offline_access", "not approved")
	if testrepo.Read(t, s.opened) != "" || len(kept(t)) != 0 || strings.Contains(no, "/authorize?") {
		t.Errorf("after a no, something is opened or stored: %s", no)
	}

	session := connectAgent(t, testrepo.Dir(t))
	needed, failed := session.call("write_almanac", map[string]any{"tool": "report"})
	if !failed || !strings.Contains(needed, "beech server login almanac") {
		t.Errorf("%q", needed)
	}

	output = loggedIn(t, "almanac")
	if !strings.HasPrefix(testrepo.Read(t, s.opened), s.g.Service+"/authorize?") {
		t.Errorf("opened: %q", testrepo.Read(t, s.opened))
	}
	if found := logins(t); len(found) != 1 || found[0].Service != s.g.Service || found[0].Value == nil {
		t.Fatalf("%+v", found)
	}
	// The same "beech mcp" gets the login at its next call.
	answer, failed := session.call("write_almanac", map[string]any{"tool": "report"})
	if failed || answer != "ran report" {
		t.Errorf("%v %q", failed, answer)
	}
	broken, failed := session.call("write_almanac", map[string]any{"tool": "boom"})
	if !failed || !strings.Contains(broken, "[redacted]") {
		t.Errorf("%v %q", failed, broken)
	}
	loaded, _ := session.call("load", map[string]any{"name": "almanac"})
	searched, _ := session.call("search", map[string]any{"query": "report"})

	out := yes(t, "server", "logout", "almanac")
	contains(t, out, "stored login at "+s.g.Service+" for beds, server almanac", "The login service can still have")
	if len(logins(t)) != 0 {
		t.Error("the login stays")
	}
	gone, goneFailed := session.call("write_almanac", map[string]any{"tool": "report"})
	if !goneFailed || !strings.Contains(gone, "beech server login almanac") {
		t.Errorf("after the logout: %q", gone)
	}
	out2, err := inTerminal(t, "yes\n", "server", "logout", "almanac")
	if err == nil || !strings.Contains(out2, "no login is stored") {
		t.Errorf("%v: %s", err, out2)
	}
	s.unleaked(t, no, needed, output, answer, broken, loaded, searched, out, gone, out2)
}

func TestAPastedAnswer(t *testing.T) {
	s := orchardWithLogin(t)
	c := startTalk(t, "server", "login", "almanac", "--no-browser")
	if !c.await("Type yes") {
		t.Fatal(c.end())
	}
	c.send("yes\n")
	if !c.await("(the input is hidden): ") {
		t.Fatal(c.end())
	}
	var address string
	for _, word := range strings.Fields(c.shown.String()) {
		if strings.HasPrefix(word, s.g.Service+"/authorize?") {
			address = word
		}
	}
	back, err := testlogin.Redirected(address)
	if err != nil {
		t.Fatalf("%q: %v", address, err)
	}
	// An empty line, and the answer of another attempt. Each is answered before the next one is sent.
	for _, wrong := range []string{"", strings.Replace(back, "state=", "state=x", 1)} {
		c.send(wrong + "\r")
		if !c.await("That is not the answer of this login") {
			t.Fatal(c.end())
		}
	}
	long := back + "&pad=" + strings.Repeat("x", 3000)
	c.send(long + "\r")
	output, err := c.end()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "Logged in to almanac.")
	if testrepo.Read(t, s.opened) != "" {
		t.Error("--no-browser opened the address")
	}
	if strings.Contains(output, "pad=") || len(logins(t)) != 1 {
		t.Errorf("the pasted address is shown, or not stored: %s", output)
	}
	s.unleaked(t, output)

	// Ctrl-C ends the wait for an answer.
	stopped := startTalk(t, "server", "login", "almanac", "--no-browser")
	if !stopped.await("Type yes") {
		t.Fatal(stopped.end())
	}
	stopped.send("yes\n")
	if !stopped.await("(the input is hidden): ") {
		t.Fatal(stopped.end())
	}
	stopped.send("\x03")
	if output, err := stopped.end(); err == nil || !strings.Contains(output, "not approved") {
		t.Errorf("%v: %s", err, output)
	}
}

func TestAClientThatAPersonRegistered(t *testing.T) {
	s := orchardWithLogin(t)
	s.g.Change(func(r *testlogin.Rules) {
		r.Client, r.Secret, r.NoRegistration = "shed", testlogin.ClientSecret, true
	})
	refused, err := inTerminal(t, "yes\n", "server", "login", "almanac")
	if err == nil {
		t.Fatal(refused)
	}
	contains(t, refused, "did not register a client", "http://127.0.0.1/callback, with any port",
		"beech server login almanac --client-id <id> [--client-secret]")
	alone, err := inTerminal(t, "yes\n", "server", "login", "almanac", "--client-secret")
	if err == nil || !strings.Contains(alone, "--client-id") {
		t.Errorf("%v: %s", err, alone)
	}

	c := startTalk(t, "server", "login", "almanac", "--client-id", "shed", "--client-secret", "--scope", "beds",
		"--scope", "paths")
	if !c.await("Client secret (the input is hidden): ") {
		t.Fatal(c.end())
	}
	c.send(testlogin.ClientSecret + "\r")
	if !c.await("Type yes") {
		t.Fatal(c.end())
	}
	c.send("yes\n")
	output, err := c.end()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "scopes: beds, offline_access, paths", "Logged in to almanac.")
	s.unleaked(t, refused, alone, output)
}

func TestTheListsAndTheRemovalsOfLogins(t *testing.T) {
	s := orchardWithLogin(t)
	loggedIn(t, "almanac")
	yes(t, "server", "add", "barn", "--url", s.g.URL)
	configure(t, s.beech, settingBarn)
	loggedIn(t, "barn")

	text, err := plain(t, "", "secret", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	contains(t, text, "No value is stored.", "logins:",
		"beds, server almanac at "+strings.TrimSuffix(s.g.URL, "/mcp"), "at "+s.g.Service+", made ",
		"the server barn that you added")
	list := listedSecrets(t)
	if len(list.Logins) != 2 || len(list.Values) != 0 || list.Logins[0].Service != s.g.Service ||
		!list.Logins[0].Used || !list.Logins[1].Used || list.Logins[0].Set.IsZero() {
		t.Errorf("%+v", list.Logins)
	}
	listed, err := plain(t, "", "server", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, listed)
	}
	contains(t, listed, "login: at "+s.g.Service+", made ")
	servers := listOfServers(t)
	if len(servers.Servers) != 2 || servers.Servers[0].Login == nil || !servers.Servers[0].Login.Used ||
		servers.Servers[0].Login.Service != s.g.Service {
		t.Errorf("%+v", servers.Servers)
	}
	// "secret remove" removes values only.
	removed, err := inTerminal(t, "yes\n", "secret", "remove", "barn", "")
	if err == nil || len(logins(t)) != 2 {
		t.Errorf("%v: %s", err, removed)
	}

	// A declaration that sets the header itself does not get the login, and says so.
	replaced := yes(t, "server", "add", "barn", "--url", s.g.URL, "--header", "Authorization: Bearer ${BARN_TOKEN}")
	if strings.Contains(replaced, "stored login") {
		t.Errorf("%s", replaced)
	}
	for _, found := range listedSecrets(t).Logins {
		if found.Used == found.Own() {
			t.Errorf("used: %+v", found)
		}
	}
	if found := listOfServers(t).Servers[1].Login; found == nil || found.Used {
		t.Errorf("%+v", found)
	}
	contains(t, yes(t, "server", "add", "barn", "--url", s.g.URL), "It gets the stored login of "+s.g.Service)

	dropped := yes(t, "server", "remove", "barn")
	contains(t, dropped, "stored login at "+s.g.Service+" for the server barn that you added")
	if found := logins(t); len(found) != 1 || found[0].Own() {
		t.Errorf("%+v", found)
	}
	pkg := yes(t, "package", "remove", "beds@shed")
	contains(t, pkg, "stored login at "+s.g.Service+" for beds, server almanac")
	if len(logins(t)) != 0 {
		t.Error("package remove keeps the login")
	}
	configure(t, s.beech, settingBeds)
	loggedIn(t, "almanac")
	source := yes(t, "source", "remove", "shed")
	contains(t, source, "stored login at "+s.g.Service)
	if len(logins(t)) != 0 {
		t.Error("source remove keeps the login")
	}
	s.unleaked(t, text, listed, removed, replaced, dropped, pkg, source)
}

func TestTwoProcessesRefreshOnce(t *testing.T) {
	s := orchardWithLogin(t)
	// A token that ends at once, which the check at the end of the login renews already.
	s.g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 1 })
	loggedIn(t, "almanac")
	_, before := s.g.Counts()

	// A process that is killed during a refresh does not hold the next one.
	arrived, over := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(over) })
	var once sync.Once
	s.g.Change(func(r *testlogin.Rules) {
		r.ExpiresIn = 3600
		r.First = func(_ http.ResponseWriter, r *http.Request) bool {
			held := false
			if r.URL.Path == "/token" {
				once.Do(func() { held = true })
			}
			if !held {
				return false
			}
			_, _ = io.Copy(io.Discard, r.Body) // reason: the server sees the end of the client only after the body
			close(arrived)
			select {
			case <-r.Context().Done():
			case <-over:
			}
			return true
		}
	})
	killed := command(t, "server", "check", "almanac")
	if err := killed.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- killed.Wait() }()
	select {
	case <-arrived:
	case err := <-ended:
		t.Fatalf("no refresh: %v", err)
	}
	if err := killed.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-ended

	var running sync.WaitGroup
	outputs := make([]string, 2)
	for i := range outputs {
		running.Go(func() {
			var err error
			if outputs[i], err = plain(t, "", "server", "check", "almanac"); err != nil {
				t.Errorf("%v: %s", err, outputs[i])
			}
		})
	}
	running.Wait()
	for _, output := range outputs {
		contains(t, output, "tools: 3")
	}
	if _, after := s.g.Counts(); after != before+1 {
		t.Errorf("%d refreshes", after-before)
	}
	s.unleaked(t, outputs...)
}

func TestAHeadersHelperThatGivesAuthorization(t *testing.T) {
	s := orchardWithLogin(t)
	yes(t, "server", "add", "barn", "--json", `{"type":"http","url":"`+s.g.URL+`",`+
		`"headersHelper":"printf '{\"Authorization\":\"Bearer of-the-helper\"}'","zone":1}`)
	configure(t, s.beech, settingBarn)
	output, err := inTerminal(t, "yes\n", "server", "login", "barn")
	if err == nil {
		t.Errorf("the check passed with the header of the helper: %s", output)
	}
	contains(t, output, "which wins: the server does not get this login", "Beech does not read these keys: zone",
		"Logged in to barn.", "the login is stored")
	s.unleaked(t, output)
}

func TestADeclaredClientSecretIsNotShown(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	const declared = `{"type":"http","url":"https://garden.example/mcp","oauth":{"client_id":"shed",` +
		`"client_secret":"declared-mulch"}}`
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json":                  `{"mcpServers":{"almanac":` + declared + `}}`,
		"beds/skills/s/SKILL.md":          "Beds.\n",
	})
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	added := yes(t, "source", "add", repo)
	shown, err := plain(t, "", "source", "show", "shed")
	if err != nil {
		t.Fatal(err)
	}
	asJSON, err := plain(t, "", "source", "show", "shed", "--json")
	if err != nil {
		t.Fatal(err)
	}
	own := yes(t, "server", "add", "barn", "--json", declared)
	replaced := yes(t, "server", "add", "barn", "--url", "https://garden.example/mcp")
	for _, output := range []string{added, shown, asJSON, own, replaced} {
		if strings.Contains(output, "declared-mulch") {
			t.Errorf("shown:\n%s", output)
		}
	}
	contains(t, shown, "[redacted]")
}

// The login service gets the address of the server without its query, so a person has to know which stored values are
// in the rest.
func TestALoginWithAStoredValueInTheAddress(t *testing.T) {
	s := orchardWithLogin(t)
	origin := strings.TrimSuffix(s.g.URL, "/mcp")
	yes(t, "server", "add", "zoned", "--url", s.g.URL+"?zone=${ZONE}")
	yes(t, "server", "add", "placed", "--url", origin+"/${PLACE}")
	keep(t, secrets.Binding{Server: "zoned", Origin: origin, Variable: "ZONE"}, "north-bed-value")
	keep(t, secrets.Binding{Server: "placed", Origin: origin, Variable: "PLACE"}, "mcp")

	const note = "the login service gets the address of the server, with the stored values of: "
	output := loggedIn(t, "zoned")
	for _, text := range []string{output, testrepo.Read(t, s.opened)} {
		if strings.Contains(text, note) || strings.Contains(text, "north-bed-value") {
			t.Errorf("the value left: %s", text)
		}
	}
	contains(t, loggedIn(t, "placed"), note+"PLACE")
}

func TestLoginRefusals(t *testing.T) {
	s := orchardWithLogin(t)
	yes(t, "server", "add", "tool", "--", "absent-tool")
	yes(t, "server", "add", "header", "--url", s.g.URL, "--header", "Authorization: Bearer x")
	yes(t, "server", "add", "missing", "--url", s.g.URL+"?zone=${ZONE}")
	for name, want := range map[string]string{
		"tool":    "only an HTTP server has a login",
		"header":  "declares an Authorization header",
		"missing": "has no value for ZONE",
		"absent":  "absent",
	} {
		output, err := inTerminal(t, "yes\n", "server", "login", name)
		if err == nil || !strings.Contains(output, want) {
			t.Errorf("%s: %v: %s", name, err, output)
		}
	}
	if len(logins(t)) != 0 || testrepo.Read(t, s.opened) != "" {
		t.Error("something is stored or opened")
	}
}
