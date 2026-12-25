// Command notices writes the license texts of what is linked into the beech program. Run it in the top folder of the
// repository. Its argument is the file to write.
package main

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const file = "THIRD_PARTY_NOTICES.md"

// platforms are those that scripts/build.sh builds for.
var platforms = [][2]string{{"darwin", "arm64"}, {"darwin", "amd64"}, {"linux", "arm64"}, {"linux", "amd64"}}

// A license file is needed for each module. The other texts belong to it when they are there.
var licenseNames, otherNames = []string{"LICENSE", "LICENCE", "COPYING", "UNLICENSE"}, []string{"NOTICE", "PATENTS", "ATTRIB"}

// module is one linked module with the folders of its linked packages.
type module struct {
	name, version, dir string
	packages           []string
	// licenseOnly takes no other text, because installs of Go do not have the same ones.
	licenseOnly bool
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	target := file
	switch len(args) {
	case 0:
	case 1:
		target = args[0]
	default:
		return errors.New("give at most one file to write")
	}
	text, err := generate(".")
	if err != nil {
		return err
	}
	if err := os.WriteFile(target, text, 0o644); err != nil {
		return fmt.Errorf("write the notices: %w", err)
	}
	return nil
}

// generate is the content of the file for the repository in root.
func generate(root string) ([]byte, error) {
	found := map[string]*module{}
	var language string
	for _, platform := range platforms {
		packages, err := linked(root, platform[0], platform[1])
		if err != nil {
			return nil, err
		}
		for _, pkg := range packages {
			switch of := pkg.Module; {
			case of == nil:
			case of.Main:
				language = of.GoVersion
			default:
				kept, ok := found[of.Path]
				if !ok {
					kept = &module{name: of.Path, version: of.Version, dir: of.Dir}
					found[of.Path] = kept
				}
				kept.packages = append(kept.packages, pkg.Dir)
			}
		}
	}
	standard, err := standardLibrary(root, language)
	if err != nil {
		return nil, err
	}
	modules := []module{standard}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		modules = append(modules, *found[name])
	}
	return render(modules)
}

type listedPackage struct {
	Dir    string
	Module *struct {
		Path, Version, Dir, GoVersion string
		Main                          bool
	}
}

func goTool(root string, env []string, args ...string) ([]byte, error) {
	command := exec.Command("go", args...)
	command.Dir = root
	command.Env = append(os.Environ(), env...)
	var stderr strings.Builder
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// linked are the packages of the beech program on one platform. go.sum also has what only a test needs.
func linked(root, system, arch string) ([]listedPackage, error) {
	out, err := goTool(root, []string{"GOOS=" + system, "GOARCH=" + arch, "CGO_ENABLED=0"},
		"list", "-deps", "-json=Dir,Module", "./cmd/beech")
	if err != nil {
		return nil, err
	}
	var result []listedPackage
	decoder := jsontext.NewDecoder(bytes.NewReader(out))
	for {
		var pkg listedPackage
		switch err := json.UnmarshalDecode(decoder, &pkg); {
		case errors.Is(err, io.EOF):
			return result, nil
		case err != nil:
			return nil, fmt.Errorf("read the list of packages: %w", err)
		}
		result = append(result, pkg)
	}
}

// standardLibrary is Go itself, which is in each program. Some installs keep its LICENSE one folder above GOROOT.
func standardLibrary(root, version string) (module, error) {
	out, err := goTool(root, nil, "env", "GOROOT")
	if err != nil {
		return module{}, err
	}
	dir := strings.TrimSpace(string(out))
	if _, err := os.Stat(filepath.Join(dir, "LICENSE")); err != nil {
		dir = filepath.Dir(dir)
	}
	return module{
		name: "Go standard library and runtime", version: version, dir: dir, packages: []string{dir}, licenseOnly: true,
	}, nil
}

func render(modules []module) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("# Third-party notices\n\nThe `beech` program has the software below in it. " +
		"`go run ./internal/tools/notices` writes this file, so do not edit it.\n")
	for _, m := range modules {
		files, err := texts(m)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&out, "\n## %s %s\n", m.name, m.version)
		for _, name := range files {
			text, err := os.ReadFile(name)
			if err != nil {
				return nil, fmt.Errorf("read a license of %s: %w", m.name, err)
			}
			relative, err := filepath.Rel(m.dir, name)
			if err != nil {
				return nil, fmt.Errorf("name a license of %s: %w", m.name, err)
			}
			clean := strings.TrimRight(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n")
			fmt.Fprintf(&out, "\n### %s\n\n~~~~text\n%s\n~~~~\n", filepath.ToSlash(relative), clean)
		}
	}
	return out.Bytes(), nil
}

// texts are the license files of the module, in its top folder and in each folder down to a linked package.
func texts(m module) ([]string, error) {
	found := map[string]bool{}
	licensed := false
	for _, pkg := range m.packages {
		for dir := pkg; ; dir = filepath.Dir(dir) {
			has, err := inFolder(m, dir, found)
			if err != nil {
				return nil, fmt.Errorf("look for the license of %s: %w", m.name, err)
			}
			licensed = licensed || has
			if dir == m.dir || dir == filepath.Dir(dir) {
				break
			}
		}
	}
	if !licensed {
		return nil, fmt.Errorf("the module %s %s has no license file", m.name, cmp.Or(m.version, "without a version"))
	}
	return slices.Sorted(maps.Keys(found)), nil
}

// inFolder adds the texts of one folder to found, and says whether one of them is a license.
func inFolder(m module, dir string, found map[string]bool) (licensed bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		license := named(entry, licenseNames)
		if license || !m.licenseOnly && named(entry, otherNames) {
			found[filepath.Join(dir, entry.Name())] = true
			licensed = licensed || license
		}
	}
	return licensed, nil
}

func named(entry os.DirEntry, names []string) bool {
	upper := strings.ToUpper(entry.Name())
	return !entry.IsDir() && filepath.Ext(upper) != ".GO" &&
		slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(upper, name) })
}
