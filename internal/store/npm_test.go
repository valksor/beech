package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

func tarball(t *testing.T, headers ...tar.Header) string {
	t.Helper()
	var result bytes.Buffer
	packed := gzip.NewWriter(&result)
	to := tar.NewWriter(packed)
	for _, header := range headers {
		// The test gives the content as Linkname, except for a link.
		text := header.Linkname
		if header.Typeflag == 0 {
			header.Typeflag, header.Size, header.Linkname = tar.TypeReg, int64(len(text)), ""
		}
		err := to.WriteHeader(&header)
		if err == nil && header.Typeflag == tar.TypeReg {
			_, err = to.Write([]byte(text))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(to.Close(), packed.Close()); err != nil {
		t.Fatal(err)
	}
	return result.String()
}

func plainTarball(t *testing.T, text string) string {
	t.Helper()
	return tarball(t, tar.Header{Name: "package/package.json", Linkname: `{"name":"beds"}`},
		tar.Header{Name: "package/skills/s/SKILL.md", Linkname: bed(text)},
		tar.Header{Name: "package/run.sh", Linkname: "x", Mode: 0o755})
}

func integrity(tarball string) string {
	sum := sha512.Sum512([]byte(tarball))
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// published puts a registry with versions of the package into pages.
func published(pages map[string]string, address string, versions map[string]string, tags string) {
	var list []string
	for version, content := range versions {
		pages["/t/"+version] = content
		list = append(list, fmt.Sprintf(`%q:{"dist":{"tarball":%q,"integrity":%q}}`, version, address+"/t/"+version, integrity(content)))
	}
	pages["/@garden/beds"] = `{"dist-tags":{` + tags + `},"versions":{` + strings.Join(list, ",") + `}}`
}

func npmEntry(address, version string) string {
	return remoteEntry("beds", fmt.Sprintf(`"source":"npm","package":"@garden/beds","version":%q,"registry":%q`, version, address))
}

func TestPackageOfNPM(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	pages := map[string]string{}
	address, asked := site(t, pages)
	published(pages, address, map[string]string{"1.0.0": plainTarball(t, "one"), "1.1.0": plainTarball(t, "two"),
		"2.0.0": plainTarball(t, "three")}, `"latest":"2.0.0"`)
	first := add(t, home, marketOf(t, npmEntry(address, "^1.0.0")))
	pkg := packageOf(t, first, "beds")
	if pkg.Unavailable != "" || asked.Load() != 2 || pkg.Origin.Fetched != address+"/t/1.1.0" || len(first.Commits) != 2 ||
		first.Commits[1].Source != address+"/@garden/beds" || first.Commits[1].Commit != pkg.Origin.Commit {
		t.Fatalf("%d requests, %+v %+v", asked.Load(), pkg, pkg.Origin)
	}
	folder := PackageDir(loaded(t, home).Dir, "m", "beds", pkg.Version)
	if text := testrepo.Read(t, filepath.Join(folder, "skills/s/SKILL.md")); !strings.Contains(text, "two") {
		t.Errorf("%q", text)
	}
	if info, err := os.Stat(filepath.Join(folder, "run.sh")); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("%v %v", info, err)
	}
	if asked.Load() != 2 {
		t.Error("the approval and a read of the snapshot download nothing")
	}
	if !fetched(t, home, "m").SameChoice() {
		t.Error("nothing changed")
	}
	// Another version is another snapshot, and a file with the first one refuses it.
	published(pages, address, map[string]string{"1.2.0": plainTarball(t, "four")}, `"latest":"1.2.0"`)
	if fetched(t, home, "m").SameChoice() {
		t.Error("a new version needs an approval")
	}
	pin := Pinned{Name: "m", Address: first.Source, Digest: first.Digest, Commits: first.Commits}
	here := source(t, home, "m")
	if _, err := home.PreparePinned(bg, pin, &here); err == nil || !strings.Contains(err.Error(), "gives other content") {
		t.Errorf("%v", err)
	}
}

func TestVersionsOfNPM(t *testing.T) {
	var about npmRelease
	old := npmRelease{Deprecated: "use another"}
	found := npmVersions{Tags: map[string]string{"latest": "1.5.0", "next": "3.0.0-beta.1", "lost": "8.0.0"},
		Versions: map[string]npmRelease{"1.0.0": about, "1.5.0": about, "1.6.0": about, "2.0.0": about, "2.1.0": old,
			"3.0.0-beta.1": about, "odd": about}}
	for wanted, want := range map[string]string{
		"latest": "1.5.0", "next": "3.0.0-beta.1", "1.0.0": "1.0.0", "^1.0.0": "1.5.0", "*": "1.5.0", ">1.5.0 <2": "1.6.0",
		"2.x": "2.0.0", "2.1.0": "2.1.0", "1.0.0 - 1.4.0 || ^2": "2.0.0", "~2.1": "2.1.0", "^9": "", "none": "", "lost": "",
	} {
		if got, err := found.pick(wanted); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", wanted, got, err)
		}
	}
}

func TestPackageOfAnArchive(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	top := zipOf(t, zipped{name: ".claude-plugin/plugin.json", text: `{"name":"beds"}`}, zipped{name: "skills/s/SKILL.md", text: bed("top")})
	pages := map[string]string{
		"/top.zip":    top,
		"/inner.zip":  zipOf(t, zipped{name: "beds-1/skills/s/SKILL.md", text: bed("inner")}, zipped{name: "__MACOSX/x", text: "x"}),
		"/skills.zip": zipOf(t, zipped{name: "skills/s/SKILL.md", text: bed("alone")}),
	}
	address, _ := site(t, pages)
	archive := func(name, more string) string {
		return remoteEntry(name, fmt.Sprintf(`"source":"archive","url":%q`, address+"/"+name+".zip")+more)
	}
	built := add(t, home, marketOf(t, archive("top", ""), archive("inner", ""), archive("skills", ""),
		remoteEntry("other", fmt.Sprintf(`"source":"archive","url":%q,"sha256":%q`, address+"/top.zip", strings.Repeat("a", 64)))))
	for name, want := range map[string]string{"top": "top", "inner": "inner", "skills": "alone"} {
		pkg := packageOf(t, built, name)
		if pkg.Unavailable != "" || len(pkg.Items) != 1 {
			t.Errorf("%s: %+v", name, pkg)
			continue
		}
		file := filepath.Join(PackageDir(loaded(t, home).Dir, "m", name, pkg.Version), "skills/s/SKILL.md")
		if text := testrepo.Read(t, file); !strings.Contains(text, want) {
			t.Errorf("%s: %q", name, text)
		}
	}
	if why := packageOf(t, built, "other").Unavailable; !strings.Contains(why, "gives other content") {
		t.Errorf("%q", why)
	}
}

func TestRefusedPackagesOfNPM(t *testing.T) {
	testrepo.Isolate(t)
	pages := map[string]string{}
	address, _ := site(t, pages)
	about := tar.Header{Name: "package/package.json", Linkname: `{"name":"x"}`}
	for name, test := range map[string]struct {
		content, want string
	}{
		"a link":     {tarball(t, about, tar.Header{Name: "package/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}), "is a link"},
		"a path up":  {tarball(t, about, tar.Header{Name: "package/../../x", Linkname: "x"}), `has the part ".."`},
		"absolute":   {tarball(t, about, tar.Header{Name: "/etc/x", Linkname: "x"}), "not in the folder"},
		"two cases":  {tarball(t, about, tar.Header{Name: "package/A", Linkname: "x"}, tar.Header{Name: "package/a", Linkname: "x"}), "only in letter case"},
		"twice":      {tarball(t, about, about), "twice"},
		"nothing":    {tarball(t), "no files"},
		"no tarball": {"text", "open the tarball"},
		"no package": {tarball(t, tar.Header{Name: "package/x", Linkname: "x"}), "no package.json"},
		"needs more": {tarball(t, tar.Header{Name: "package/package.json", Linkname: `{"dependencies":{"b":"1","a":"1"}}`}), "does not install: a, b"},
		"too large":  {tarball(t, about, tar.Header{Name: "package/big", Linkname: strings.Repeat("0", maxFileBytes+1)}), "is larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			dest := t.TempDir()
			root, err := os.OpenRoot(dest)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }() // reason: the test removes the folder too
			file := filepath.Join(t.TempDir(), "x.tgz")
			if err := os.WriteFile(file, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var copies limits
			err = writeDownload(root, "remote/x", clone{dir: file}, pkgformat.KindNPM, &copies)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("%v", err)
			}
			if _, err := os.Stat(filepath.Join(dest, "remote/x")); !errors.Is(err, fs.ErrNotExist) || copies != (limits{}) {
				t.Errorf("something stays: %v %+v", err, copies)
			}
		})
	}
	// Bundled dependencies are there, so nothing has to be installed.
	complete := tarball(t, tar.Header{Name: "package/package.json", Linkname: `{"dependencies":{"@b/c":"1"}}`},
		tar.Header{Name: "package/node_modules/@b/c/index.js", Linkname: "x"}, tar.Header{Name: "package/skills/s/SKILL.md", Linkname: bed("x")})
	published(pages, address, map[string]string{"1.0.0": complete}, `"latest":"1.0.0"`)
	if pkg := packageOf(t, add(t, open(t), marketOf(t, npmEntry(address, ""))), "beds"); pkg.Unavailable != "" {
		t.Error(pkg.Unavailable)
	}
	// The tarball is not the one that the registry describes.
	pages["/t/1.0.0"] = plainTarball(t, "changed")
	home := open(t)
	if found, err := home.PrepareUpdate(bg, "m"); err == nil {
		t.Errorf("%+v", packageOf(t, found.Snapshot, "beds"))
	} else if !strings.Contains(err.Error(), "SHA-512") {
		t.Error(err)
	}
}

func TestDownloadsStayAwayFromThisComputer(t *testing.T) {
	for host, refused := range map[string]bool{
		"127.0.0.1": true, "::1": true, "::ffff:127.0.0.1": true, "0.0.0.0": true, "169.254.169.254": true, "fe80::1": true,
		"fd00:ec2::254": true, "localhost": true, "LOCALHOST.": true, "a.localhost": true, "metadata.google.internal": true,
		"registry.npmjs.org": false, "10.0.0.1": false, "192.0.2.1": false, "fd00::1": false,
	} {
		if err := checkHost(host); (err != nil) != refused {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, "")
	}
	request, err := http.NewRequest(http.MethodGet, "https://127.0.0.1:1/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := guarded{}.RoundTrip(request)
	if err == nil {
		_ = answer.Body.Close() // reason: the test has failed
	}
	if err == nil || !strings.Contains(err.Error(), "address of this computer") {
		t.Errorf("%v", err)
	}
	// Also a name that only leads there.
	connection, err := direct.DialContext(bg, "tcp", "127.0.0.1:1")
	if err == nil {
		_ = connection.Close() // reason: the test has failed
	}
	if err == nil || !strings.Contains(err.Error(), "address of this computer") {
		t.Errorf("%v", err)
	}
}
