package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestNameServers(t *testing.T) {
	long := strings.Repeat("compost-", 6)
	ref := func(pkg, market, name string) ServerName { return ServerName{ServerRef(pkg, market, name), "src"} }
	named := func(kept map[string]ServerName, servers ...ServerName) []string {
		if kept == nil {
			kept = map[string]ServerName{}
		}
		names := NameServers(kept, servers)
		var result []string
		for _, server := range servers {
			result = append(result, names[server])
		}
		return result
	}
	for name, want := range map[string]string{
		"almanac": "almanac", "Garden-Plan_2": "Garden-Plan_2", "my server!": "my_server", "a..+b__c": "a_b_c",
		"_x_": "x", "...": "server", "dārzs": "d_rzs", long[:40]: long[:40],
	} {
		if got := named(nil, ref("p", "m", name)); got[0] != want {
			t.Errorf("%q is named %q and not %q", name, got[0], want)
		}
	}
	got := named(nil, ref("p", "m", long), ref("q", "m", long+"x"))
	if len(got[0]) != 40 || len(got[1]) != 40 || got[0] == got[1] || got[0][:32] != long[:32] {
		t.Errorf("long names: %v", got)
	}
	// Each step of a taken name, also when only the letter case differs.
	got = named(nil, ref("p", "m", "Almanac"), ref("q", "m", "almanac"), ref("q", "n", "ALMANAC"),
		ref("q_n", "o", "almanac"), ref("x", "y", "q_n_almanac"), ref("q", "n", "Almanac"), ref("q", "n", "aLmanac"))
	want := []string{
		"Almanac", "q_almanac", "q_n_ALMANAC", "q_n_o_almanac", "x_q_n_almanac", "q_n_Almanac_2", "q_n_aLmanac_3",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	// A kept name stays, also for a server that is gone, and another server does not get it.
	kept := map[string]ServerName{"almanac": ref("old", "m", "almanac"), "soil": ref("p", "m", "almanac")}
	if got := named(kept, ref("q", "m", "almanac"), ref("p", "m", "almanac")); !slices.Equal(got, []string{"q_almanac", "soil"}) {
		t.Errorf("%v", got)
	}
	if len(kept) != 3 {
		t.Errorf("%v", kept)
	}
}

// garden is a marketplace whose packages have these servers, as "package:server".
func garden(t *testing.T, market string, servers ...string) string {
	t.Helper()
	var entries []string
	byPackage := map[string][]string{}
	for _, text := range servers {
		pkg, server, _ := strings.Cut(text, ":")
		if byPackage[pkg] == nil {
			entries = append(entries, pkg)
		}
		byPackage[pkg] = append(byPackage[pkg], `"`+server+`":{"command":"x"}`)
	}
	files := map[string]string{}
	var listed []string
	for _, pkg := range entries {
		listed = append(listed, `{"name":"`+pkg+`","source":"./`+pkg+`"}`)
		files[pkg+"/.mcp.json"] = `{"mcpServers":{` + strings.Join(byPackage[pkg], ",") + `}}`
	}
	files[".claude-plugin/marketplace.json"] = `{"name":"` + market + `","plugins":[` + strings.Join(listed, ",") + `]}`
	return testrepo.New(t, files)
}

func TestNamesAreKept(t *testing.T) {
	testrepo.Isolate(t)
	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	add := func(address string) {
		t.Helper()
		found, err := home.Prepare(ctx, address, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(home.Activate(ctx, found), found.Close()); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(name string) {
		t.Helper()
		source, err := home.Source(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := home.RemoveSource(ctx, name, source); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() map[string]ServerName {
		t.Helper()
		_, found, err := home.Installed()
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	check := func(want map[string]ServerName) {
		t.Helper()
		if got := kept(); !maps.Equal(got, want) {
			t.Errorf("got  %v\nwant %v", got, want)
		}
	}
	first := garden(t, "shed", "beds:almanac", "kit:almanac")
	add(first)
	want := map[string]ServerName{
		"almanac":     {"beds@shed/server/almanac", first},
		"kit_almanac": {"kit@shed/server/almanac", first},
	}
	check(want)

	// The names of a removed source stay reserved.
	remove("shed")
	second := garden(t, "other", "pots:almanac")
	add(second)
	want["pots_almanac"] = ServerName{"pots@other/server/almanac", second}
	check(want)

	// The same source gets its names back.
	add(first)
	check(want)

	// The same marketplace name from another address is another server.
	remove("shed")
	third := garden(t, "shed", "beds:almanac")
	add(third)
	want["beds_almanac"] = ServerName{"beds@shed/server/almanac", third}
	check(want)

	// An older state has no names. What it had in memory stays with it when another source comes.
	current, err := home.state()
	if err != nil {
		t.Fatal(err)
	}
	current.Servers = nil
	if err := WriteJSON(home.stateFile(), current); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(testrepo.Read(t, home.stateFile()), `"servers"`) {
		t.Fatal("the state still has names")
	}
	fourth := garden(t, "attic", "aaa:almanac")
	add(fourth)
	// "other" comes before "shed", as a reader of the older state names them.
	check(map[string]ServerName{
		"almanac":      {"pots@other/server/almanac", second},
		"beds_almanac": {"beds@shed/server/almanac", third},
		"aaa_almanac":  {"aaa@attic/server/almanac", fourth},
	})
}

func TestStateRefusesBadNames(t *testing.T) {
	beech := testrepo.Isolate(t)
	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	server := ServerName{"a@m/server/s", "src"}
	for name, names := range map[string]map[string]ServerName{
		"a space":          {"a b": server},
		"too long":         {strings.Repeat("a", 41): server},
		"two letter cases": {"a": server, "A": {"a@m/server/t", "src"}},
		"no server":        {"a": {"a@m", "src"}},
		"no source":        {"a": {"a@m/server/s", ""}},
		"two names":        {"a": server, "b": server},
	} {
		data, err := json.Marshal(state{Version: stateVersion, Servers: names})
		if err != nil {
			t.Fatal(err)
		}
		testrepo.Write(t, beech, map[string]string{"state.json": string(data)})
		if _, err := home.Sources(); err == nil || !strings.Contains(err.Error(), "server name") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
