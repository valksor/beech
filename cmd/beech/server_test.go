package main

import (
	"context"
	"encoding/json/v2"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
)

// gardenSite is an HTTP server on loopback that counts its requests. It repeats the token that it gets.
type gardenSite struct {
	url      string
	requests atomic.Int64
	// unmarked takes the read-only mark of "report" away.
	unmarked atomic.Bool
}

func newGardenSite(t *testing.T) *gardenSite {
	t.Helper()
	g := &gardenSite{}
	served := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		token := r.Header.Get("Authorization")
		server := mcp.NewServer(&mcp.Implementation{Name: "garden " + token, Version: "1.2"}, nil)
		add := func(name string, readOnly bool) {
			server.AddTool(&mcp.Tool{
				Name: name, Description: "Knows " + token, InputSchema: map[string]any{"type": "object"},
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
			}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
		}
		add("report", !g.unmarked.Load())
		add("forecast", true)
		add("dig", false)
		return server
	}, nil)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.requests.Add(1)
		served.ServeHTTP(w, r)
	}))
	t.Cleanup(site.Close)
	g.url = site.URL
	return g
}

// orchard installs beds with a server on the site, a stdio one and an SSE one. A rule turns beds on.
func orchard(t *testing.T) (beech, repo string, site *gardenSite) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	site = newGardenSite(t)
	repo = testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json": `{"mcpServers":{` +
			`"weather":{"type":"http","url":"` + site.url + `/mcp","headers":{"Authorization":"Bearer ${WEATHER_TOKEN}"}},` +
			`"almanac":{"command":"absent-almanac"},"old":{"type":"sse","url":"https://old.example.invalid/sse"}}}`,
		"beds/skills/s/SKILL.md": "Beds.\n",
	})
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"rules":[{"name":"r","global":true,"packages":["beds@shed"]}],` +
		`"roles":{"skills":{"items":["beds@shed/skill/s"]}}}`})
	return beech, repo, site
}

func keepToken(t *testing.T, repo string, site *gardenSite) {
	t.Helper()
	keep(t, secrets.Binding{
		Source: repo, Package: "beds", Server: "weather", Origin: site.url, Variable: "WEATHER_TOKEN",
	}, stored)
}

// hidden fails when a text has the stored value, or a file apart from credentials.json.
func hidden(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, stored) {
			t.Errorf("the stored value is shown:\n%s", text)
		}
	}
	err := filepath.WalkDir(os.Getenv("HOME"), func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() || found.Name() == "credentials.json" {
			return err
		}
		if strings.Contains(testrepo.Read(t, name), stored) {
			t.Errorf("the stored value is in %s", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func listOfServers(t *testing.T) serverList {
	t.Helper()
	output, err := plain(t, "", "server", "list", "--json")
	var list serverList
	if err != nil || json.Unmarshal([]byte(output), &list) != nil {
		t.Fatalf("%v: %s", err, output)
	}
	hidden(t, output)
	return list
}

func approvals(t *testing.T, beech string) map[string]config.Server {
	t.Helper()
	settings, _, err := config.Read(beech)
	if err != nil {
		t.Fatal(err)
	}
	return settings.Servers
}

func savedLists(t *testing.T, beech string) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(beech, "tools", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func TestServerListContactsNothing(t *testing.T) {
	_, repo, site := orchard(t)
	list := listOfServers(t)
	if len(list.Servers) != 3 || list.Servers[0].Name != "almanac" || list.Servers[1].Problem != "SSE is not supported yet" {
		t.Fatalf("%+v", list)
	}
	weather := list.Servers[2]
	if weather.Name != "weather" || weather.Package != "beds@shed" || weather.Transport != "http" ||
		!slices.Equal(weather.Missing, []string{"WEATHER_TOKEN"}) || weather.Tools != 0 || !weather.Saved.IsZero() {
		t.Errorf("%+v", weather)
	}
	output, err := plain(t, "", "server", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "weather (beds@shed:weather, http)", "missing: WEATHER_TOKEN", "tools: no saved list")
	keepToken(t, repo, site)
	if got := listOfServers(t).Servers[2].Missing; len(got) != 0 {
		t.Errorf("%v", got)
	}
	if got := site.requests.Load(); got != 0 {
		t.Errorf("the server got %d requests", got)
	}
}

func TestServerCheck(t *testing.T) {
	beech, repo, site := orchard(t)
	// Without the value, the message has the command that stores it.
	output, err := plain(t, "", "server", "check", "weather")
	if err == nil {
		t.Fatal(output)
	}
	contains(t, output, "credential missing", "beech secret set 'beds@shed:weather' WEATHER_TOKEN")
	keepToken(t, repo, site)

	// Without a terminal, only what the rules and the role give.
	for _, args := range [][]string{{"--role", "skills"}, {"--role", "nobody"}} {
		output, err = plain(t, "", append([]string{"server", "check", "weather"}, args...)...)
		if err == nil {
			t.Fatal(output)
		}
		contains(t, output, `"weather" is not available`)
	}
	t.Setenv("BEECH_ROLE", "skills")
	if output, err = plain(t, "", "server", "check", "beds:weather"); err == nil {
		t.Fatal(output)
	}
	if got := site.requests.Load(); got != 0 || savedLists(t, beech) != 0 {
		t.Errorf("a refused server got %d requests", got)
	}
	// A person in a terminal gets each installed server.
	shown, err := startTalk(t, "server", "check", "weather").end()
	if err != nil {
		t.Fatalf("%v: %s", err, shown)
	}
	noRole(t)
	output, err = plain(t, "", "server", "check", "beds@shed:weather")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for _, text := range []string{shown, output} {
		contains(t, text, "server weather (beds@shed:weather)", "version 1.2", "garden Bearer [redacted]", "tools: 3",
			"forecast [marks itself read-only, not approved]: Knows Bearer [redacted]", "dig: Knows")
	}
	hidden(t, shown, output)
	if savedLists(t, beech) != 1 || approvals(t, beech) != nil {
		t.Errorf("%d lists, %v", savedLists(t, beech), approvals(t, beech))
	}
	list := listOfServers(t).Servers[2]
	if list.Tools != 3 || list.Saved.IsZero() || !slices.Equal(list.Waiting, []string{"forecast", "report"}) {
		t.Errorf("%+v", list)
	}
}

func TestServerStandardErrorIsForAPerson(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json":                  `{"mcpServers":{"almanac":{"command":"sh","args":["-c","echo from-the-server >&2"]}}}`,
	})
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,` +
		`"rules":[{"name":"r","global":true,"packages":["beds@shed"]}]}`})
	output, err := plain(t, "", "server", "check", "almanac")
	if err == nil || strings.Contains(output, "from-the-server") {
		t.Errorf("%v: %s", err, output)
	}
	contains(t, output, "ended")
	output, err = startTalk(t, "server", "check", "almanac").end()
	if err == nil {
		t.Fatal(output)
	}
	contains(t, output, "standard error:", "from-the-server")
}

func TestServerApprove(t *testing.T) {
	beech, repo, site := orchard(t)
	keepToken(t, repo, site)
	const ref = "beds@shed/server/weather"
	output, err := plain(t, "yes\n", "server", "approve", "weather")
	if err == nil || site.requests.Load() != 0 {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "needs an interactive terminal")

	before := testrepo.Read(t, filepath.Join(beech, "config.json"))
	output, err = inTerminal(t, "no\n", "server", "approve", "weather")
	if err == nil || testrepo.Read(t, filepath.Join(beech, "config.json")) != before {
		t.Errorf("a no changes nothing: %v: %s", err, output)
	}
	output, err = inTerminal(t, "yes\n", "server", "approve", "weather")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "New read-only marks: forecast, report. Lost ones: none.")
	hidden(t, output)
	if got := approvals(t, beech)[ref].ReadOnly; !slices.Equal(got, []string{"forecast", "report"}) {
		t.Fatalf("%v", got)
	}
	// Nothing to ask when nothing differs.
	output, err = startTalk(t, "server", "approve", "weather").end()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "report [read-only]", "nothing to change")

	// An approval is for one source, and not for another one that takes the name of the marketplace.
	file := filepath.Join(beech, "config.json")
	approved := testrepo.Read(t, file)
	testrepo.Write(t, beech, map[string]string{"config.json": strings.Replace(approved, repo, "https://twin.example.invalid/shed", 1)})
	output, err = plain(t, "", "server", "check", "weather")
	if err != nil || strings.Contains(output, "[read-only]") || !strings.Contains(output, "not approved") {
		t.Errorf("%v: %s", err, output)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": approved})

	// A mark that the server takes back does not count, although it is approved.
	site.unmarked.Store(true)
	output, err = plain(t, "", "server", "check", "weather")
	if err != nil || strings.Contains(output, "report [") || !strings.Contains(output, "forecast [read-only]") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = inTerminal(t, "yes\n", "server", "approve", "weather")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "New read-only marks: none. Lost ones: report.")
	if got := approvals(t, beech)[ref].ReadOnly; !slices.Equal(got, []string{"forecast"}) {
		t.Errorf("%v", got)
	}
}

func TestSavedListsGoWithPackageAndSource(t *testing.T) {
	for _, args := range [][]string{{"package", "remove", "beds@shed"}, {"source", "remove", "shed"}} {
		t.Run(args[0], func(t *testing.T) {
			beech, repo, site := orchard(t)
			keepToken(t, repo, site)
			if output, err := inTerminal(t, "yes\n", "server", "approve", "weather"); err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			if savedLists(t, beech) != 1 {
				t.Fatal("no saved list")
			}
			output, err := inTerminal(t, "no\n", args...)
			if err == nil || savedLists(t, beech) != 1 {
				t.Errorf("%v: %s", err, output)
			}
			contains(t, output, "saved tool list of beds@shed/server/weather")
			removed, err := inTerminal(t, "yes\n", args...)
			if err != nil {
				t.Fatalf("%v: %s", err, removed)
			}
			hidden(t, output, removed)
			if got := savedLists(t, beech); got != 0 {
				t.Errorf("%d saved lists stay", got)
			}
			// A package leaves each place of config.json, and the approvals of a source stay as its rules do.
			if _, kept := approvals(t, beech)["beds@shed/server/weather"]; kept != (args[0] == "source") {
				t.Errorf("approvals: %v", approvals(t, beech))
			}
		})
	}
}

func TestShowAndSourceShowServers(t *testing.T) {
	_, repo, site := orchard(t)
	dir := testrepo.Dir(t)
	output, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "weather (beds@shed:weather, http), missing WEATHER_TOKEN", "almanac (beds@shed:almanac, stdio)",
		"old (beds@shed:old, sse), not offered: it uses SSE")
	output, err = plain(t, "", "show", dir, "--json")
	var parsed shown
	if err != nil || json.Unmarshal([]byte(output), &parsed) != nil || len(parsed.Servers) != 3 ||
		!slices.Equal(parsed.Servers[2].Missing, []string{"WEATHER_TOKEN"}) {
		t.Errorf("%v: %s", err, output)
	}
	keepToken(t, repo, site)
	for _, args := range [][]string{{"show", dir}, {"show", dir, "--json"}} {
		output, err = plain(t, "", args...)
		if err != nil || strings.Contains(output, "missing WEATHER_TOKEN") {
			t.Errorf("%v: %s", err, output)
		}
		hidden(t, output)
	}
	output, err = plain(t, "", "source", "show", "shed")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "can run: mcp-server weather", "can run: mcp-server almanac",
		"can run, not supported yet: mcp-server old")
	if site.requests.Load() != 0 {
		t.Error("show contacted the server")
	}
}
