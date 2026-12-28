package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// npmRegistry is the default one. A private one of the settings of npm does not count, because the approval shows where
// a package is from.
const npmRegistry = "https://registry.npmjs.org"

var (
	npmName     = regexp.MustCompile(`^(@[A-Za-z0-9~-][A-Za-z0-9._~-]*/)?[A-Za-z0-9~-][A-Za-z0-9._~-]*$`)
	npmVersion  = regexp.MustCompile(`^[A-Za-z0-9.*^~<>=|+ -]*$`)
	archiveSum  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	gitServices = []string{"github.com", "gist.github.com", "gitlab.com", "bitbucket.org", "git.sr.ht"}
)

func archiveOrigin(raw jsontext.Value) (*Origin, error) {
	var source struct {
		URL string `json:"url"`
		Sum string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, fmt.Errorf("the \"archive\" source: %w", err)
	}
	if !strings.HasPrefix(source.URL, "https://") {
		return nil, fmt.Errorf("the \"archive\" source needs \"url\" with https://, not %q", source.URL)
	}
	origin := &Origin{Kind: KindArchive, Address: source.URL, SHA: strings.ToLower(source.Sum)}
	if origin.SHA != "" && !archiveSum.MatchString(origin.SHA) {
		return nil, fmt.Errorf("\"sha256\" must have 64 characters from 0 to f, not %q", source.Sum)
	}
	return origin, nil
}

// npmOrigin reads what names a package of a registry. The address is the registry and the name, or the tarball.
func npmOrigin(raw jsontext.Value) (*Origin, error) {
	var source struct {
		Package  string `json:"package"`
		Version  string `json:"version"`
		Registry string `json:"registry"`
	}
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, fmt.Errorf("the \"npm\" source: %w", err)
	}
	if strings.HasPrefix(source.Package, "https://") {
		if err := checkTarball(source.Package); err != nil {
			return nil, err
		}
		return &Origin{Kind: KindNPM, Address: source.Package}, nil
	}
	name, version := source.Package, source.Version
	if at := strings.LastIndex(name, "@"); at > 0 {
		name, version = name[:at], name[at+1:]
	}
	switch {
	case !npmName.MatchString(name) || strings.Contains(name, ".."):
		return nil, fmt.Errorf("the \"npm\" source needs the name of a package or an https:// link, not %q", source.Package)
	case !npmVersion.MatchString(version) || strings.HasPrefix(version, "-"):
		return nil, fmt.Errorf("%q is not a version, a range or a tag of a package", version)
	}
	registry := strings.TrimRight(source.Registry, "/")
	if registry == "" {
		registry = npmRegistry
	}
	if !strings.HasPrefix(registry, "https://") {
		return nil, fmt.Errorf("the \"npm\" source needs a \"registry\" with https://, not %q", source.Registry)
	}
	if version = strings.TrimSpace(version); version == "" {
		version = "latest"
	}
	return &Origin{Kind: KindNPM, Address: registry + "/" + name, Ref: version}, nil
}

// checkTarball refuses the links that Claude Code refuses, because they give a repository and no package.
func checkTarball(link string) error {
	parsed, err := url.Parse(link)
	if err != nil {
		return errors.New("the link of the \"npm\" source is not a valid URL")
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	registry := host == "gitlab.com" && strings.HasPrefix(parsed.Path, "/api/v4/")
	if slices.Contains(gitServices, host) && !registry {
		return fmt.Errorf("%q is a link of a Git service: the marketplace has to use the source \"github\" or \"url\"", link)
	}
	return nil
}
