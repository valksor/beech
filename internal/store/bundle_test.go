package store

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

const bedManifest = `{"name":"beds","server":{"type":"binary","entry_point":"bin/beds","mcp_config":` +
	`{"command":"${__dirname}/bin/beds"}}}`

type zipped struct {
	name, text string
	mode       fs.FileMode
}

func zipOf(t *testing.T, files ...zipped) string {
	t.Helper()
	var result bytes.Buffer
	to := zip.NewWriter(&result)
	for _, file := range files {
		header := &zip.FileHeader{Name: file.name, Method: zip.Deflate}
		header.SetMode(file.mode | 0o600)
		into, err := to.CreateHeader(header)
		if err == nil {
			_, err = io.WriteString(into, file.text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	return result.String()
}

func bedBundle(t *testing.T, program string) string {
	t.Helper()
	return zipOf(t, zipped{name: "manifest.json", text: bedManifest}, zipped{name: "bin/beds", text: program})
}

// site gives what is in pages by path, at an https address that only this test trusts.
func site(t *testing.T, pages map[string]string) (address string, asked *atomic.Int64) {
	t.Helper()
	asked = new(atomic.Int64)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		text, ok := pages[r.URL.Path]
		if to, moved := strings.CutPrefix(text, "to "); moved {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, text) // reason: the client sees what is missing
	}))
	t.Cleanup(server.Close)
	before := transport
	t.Cleanup(func() { transport = before })
	transport = server.Client().Transport
	return server.URL, asked
}

// bundled is a repository with one package that names the bundles, and other files.
func bundled(t *testing.T, names string, files map[string]string) string {
	t.Helper()
	all := map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/.claude-plugin/plugin.json":    `{"name":"a","version":"1","mcpServers":` + names + `}`,
	}
	maps.Copy(all, files)
	return testrepo.New(t, all)
}

func TestBundleOfThePackage(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := bundled(t, `"./beds.mcpb"`, map[string]string{"a/beds.mcpb": bedBundle(t, "one")})
	built := add(t, home, repo)
	pkg := packageOf(t, built, "a")
	if len(pkg.Components) != 1 || pkg.Components[0].Kind != pkgformat.KindServer || len(built.Commits) != 1 {
		t.Fatalf("%+v %+v", pkg.Components, built.Commits)
	}
	stored := loaded(t, home)
	version := PackageDir(stored.Dir, "m", "a", "1")
	program := filepath.Join(version, pkgformat.BundleFolder("./beds.mcpb"), "bin", "beds")
	if info, err := os.Stat(program); err != nil || info.Mode().Perm() != 0o555 {
		t.Errorf("%v %v", info, err)
	}
	if !fetched(t, home, "m").SameChoice() {
		t.Error("nothing is left to approve")
	}

	// The snapshot of an older Beech has the bundle and not its files.
	rewrite(t, stored, func(header map[string]any) { header["format"], header["support"] = 5, 5 })
	if err := os.Chmod(version, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := removeAll(filepath.Join(version, pkgformat.BundlesFolder)); err != nil {
		t.Fatal(err)
	}
	old := loaded(t, home)
	if waits := old.Waits(); len(waits) != 1 || !strings.Contains(waits[0], "can open the MCP bundle ./beds.mcpb") {
		t.Errorf("%q %+v", waits, old.Marketplace.Packages)
	}
	again := fetched(t, home, "m")
	if again.Snapshot.ID != built.ID || again.SameChoice() {
		t.Error("the same commit needs an approval")
	}
	if err := home.Activate(bg, again); err != nil {
		t.Fatal(err)
	}
	if now := loaded(t, home); len(now.Waits()) != 0 || packageOf(t, now, "a").Components[0].Kind != pkgformat.KindServer {
		t.Errorf("%+v", now)
	}
}

func TestBundleFromAnAddress(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	pages := map[string]string{"/beds.mcpb": bedBundle(t, "one")}
	address, asked := site(t, pages)
	address += "/beds.mcpb"
	first := add(t, home, bundled(t, `"`+address+`"`, nil))
	if asked.Load() != 1 || len(first.Commits) != 2 || first.Commits[1].Source != address || !first.Commits[1].Bundle ||
		first.Revision("a") != first.Commits[0].Commit {
		t.Fatalf("%d requests, %+v", asked.Load(), first.Commits)
	}
	if loaded(t, home); asked.Load() != 1 {
		t.Error("a read of the snapshot contacts nothing")
	}

	pages["/beds.mcpb"] = bedBundle(t, "two")
	next := fetched(t, home, "m")
	if next.SameChoice() || next.Snapshot.Commits[0] != first.Commits[0] {
		t.Error("other content at the same address is another snapshot")
	}
	// A file with the first one refuses the new content.
	pin := Pinned{Name: "m", Address: first.Source, Digest: first.Digest, Commits: first.Commits}
	here := source(t, home, "m")
	if _, err := home.PreparePinned(bg, pin, &here); err == nil || !strings.Contains(err.Error(), "other content now") {
		t.Errorf("import: %v", err)
	}
	pages["/beds.mcpb"] = bedBundle(t, "one")
	same, err := home.PreparePinned(bg, pin, &here)
	if err != nil {
		t.Fatal(err)
	}
	if err := same.Close(); err != nil {
		t.Error(err)
	}

	// An address that gives nothing now must not take the server away.
	delete(pages, "/beds.mcpb")
	if _, err := home.PrepareUpdate(bg, "m"); err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Errorf("update: %v", err)
	}
}

// A check reads only an address that a person has approved.
func TestBundleInACheck(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	address, asked := site(t, map[string]string{"/beds.mcpb": bedBundle(t, "one")})
	repo := bundled(t, `[]`, nil)
	add(t, home, repo)
	testrepo.Write(t, repo, map[string]string{
		"a/.claude-plugin/plugin.json": `{"name":"a","version":"1","mcpServers":["` + address + `/beds.mcpb"]}`,
	})
	commit(t, repo, "Name a bundle.")
	found, err := home.PrepareCheck(bg, "m", source(t, home, "m"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = found.Close() }() // reason: the test removes the folder too
	if components := packageOf(t, found.Snapshot, "a").Components; asked.Load() != 0 || !components[0].UntriedBundle() {
		t.Errorf("%d requests, %+v", asked.Load(), components)
	}
}

func TestRefusedBundles(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	manifest := zipped{name: "manifest.json", text: bedManifest}
	address, _ := site(t, map[string]string{"/plain": "to http://example.invalid/x.mcpb", "/text.mcpb": "no archive"})
	for name, test := range map[string]struct{ bundle, content, want string }{
		"a path that leaves": {content: zipOf(t, manifest, zipped{name: "../x"}), want: "has the part"},
		"an absolute path":   {content: zipOf(t, manifest, zipped{name: "/x"}), want: "is absolute"},
		"a backslash":        {content: zipOf(t, manifest, zipped{name: `a\b`}), want: "a backslash"},
		"a link":             {content: zipOf(t, manifest, zipped{name: "x", text: "/etc", mode: fs.ModeSymlink}), want: "a link"},
		"letter case": {content: zipOf(t, manifest, zipped{name: "x/a"}, zipped{name: "X/b"}),
			want: "differ only in letter case"},
		"twice": {content: zipOf(t, manifest, zipped{name: "x"}, zipped{name: "x"}), want: "twice"},
		"a big file": {content: zipOf(t, manifest, zipped{name: "x", text: strings.Repeat("0", maxFileBytes+1)}),
			want: "larger than 50 MB"},
		"no manifest":            {content: zipOf(t, zipped{name: "x"}), want: "no manifest.json"},
		"no file":                {bundle: "./gone.mcpb", want: "open the bundle"},
		"a path out of it":       {bundle: "./../b.mcpb", want: "stay in the package"},
		"a redirect to http":     {bundle: address + "/plain", want: "without https"},
		"no archive":             {bundle: address + "/text.mcpb", want: "open the archive"},
		"nothing at the address": {bundle: address + "/gone.mcpb", want: "404"},
		"an http address":        {bundle: "http://example.invalid/x.mcpb", want: "not an https:// address"},
	} {
		files := map[string]string{"a/good.mcpb": bedBundle(t, "one")}
		if test.bundle == "" {
			test.bundle, files["a/x.mcpb"] = "./x.mcpb", test.content
		}
		// The package stays usable, and the other bundle too.
		built := candidate(t, home, bundled(t, `["`+test.bundle+`","./good.mcpb"]`, files), "").Snapshot
		var why string
		servers := 0
		for _, component := range packageOf(t, built, "a").Components {
			if component.Kind == pkgformat.KindBundle {
				why += string(component.Declaration)
			} else {
				servers++
			}
		}
		if !strings.Contains(why, test.want) || servers != 1 {
			t.Errorf("%s: %q, %d servers", name, why, servers)
		}
		left := filepath.Join(PackageDir(built.Dir, "m", "a", "1"), pkgformat.BundleFolder(test.bundle))
		if _, err := os.Lstat(left); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: a part of it stays: %v", name, err)
		}
	}
}

func TestPackageWithTheFolderOfBundles(t *testing.T) {
	testrepo.Isolate(t)
	repo := bundled(t, `[]`, map[string]string{
		"a/" + pkgformat.BundleFolder("https://x.example.invalid/y") + "/manifest.json": bedManifest,
	})
	if _, err := open(t).Prepare(bg, repo, ""); err == nil || !strings.Contains(err.Error(), "only Beech may make") {
		t.Errorf("%v", err)
	}
}
