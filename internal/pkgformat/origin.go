package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Origin is the other repository that an entry of a marketplace names. Each value is from the marketplace.
type Origin struct {
	Address string `json:"address"`
	// GitHub is "owner/repo" of a short form. The SSH address is then tried, when HTTPS gives no access.
	GitHub string `json:"github,omitempty"`
	Ref    string `json:"ref,omitempty"`
	SHA    string `json:"sha,omitempty"`
	// Path is the package folder in the repository, or nothing for the whole repository.
	Path string `json:"path,omitempty"`
	// Fetched is the address that gave the commit, when it is not Address.
	Fetched string `json:"fetched,omitempty"`
	// Commit is the commit of the copy in the snapshot.
	Commit string `json:"commit,omitempty"`
}

// Fetch gets the folder of a package that is in another repository, and completes its origin.
type Fetch func(name string, origin *Origin) (folder string, err error)

var (
	gitHubRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	commitName = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// GitHubAddress is the HTTPS address of "owner/repo".
func GitHubAddress(repo string) string { return "https://github.com/" + repo + ".git" }

func isGitHubRepo(repo string) bool {
	_, name, ok := strings.Cut(repo, "/")
	return ok && gitHubRepo.MatchString(repo) && name != "." && name != ".."
}

// readOrigin reads a source that names another repository. It gives nil for each other source.
func readOrigin(raw jsontext.Value) (*Origin, error) {
	var source struct {
		Source string `json:"source"`
		Repo   string `json:"repo"`
		URL    string `json:"url"`
		Path   string `json:"path"`
		Ref    string `json:"ref"`
		SHA    string `json:"sha"`
	}
	err := json.Unmarshal(raw, &source)
	kind := source.Source
	if kind != "github" && kind != "url" && kind != "git-subdir" {
		return nil, nil // reason: sourcePath reads it, or says why it cannot
	}
	if err != nil {
		return nil, fmt.Errorf("the %q source: %w", kind, err)
	}
	origin := &Origin{Address: source.URL, Ref: source.Ref, SHA: source.SHA}
	short := source.URL
	if kind == "github" {
		short = source.Repo
		if !isGitHubRepo(short) {
			return nil, fmt.Errorf("the \"github\" source needs \"repo\" as owner/repo, not %q", short)
		}
	}
	if kind != "url" && isGitHubRepo(short) {
		origin.Address, origin.GitHub = GitHubAddress(short), short
	}
	if origin.Address == "" {
		return nil, fmt.Errorf("the %q source has no \"url\"", kind)
	}
	if origin.SHA != "" && !commitName.MatchString(origin.SHA) {
		return nil, fmt.Errorf("\"sha\" must be the 40 characters of a commit, not %q", origin.SHA)
	}
	if kind == "git-subdir" {
		if origin.Path, err = subfolder(source.Path); err != nil {
			return nil, err
		}
	}
	return origin, nil
}

// subfolder cleans the "path" of a git-subdir source. It is nothing for the whole repository.
func subfolder(name string) (string, error) {
	switch {
	case name == "":
		return "", errors.New("the \"git-subdir\" source has no \"path\"")
	case strings.Contains(name, `\`) || path.IsAbs(name) || strings.ContainsFunc(name, unicode.IsControl) ||
		slices.Contains(strings.Split(name, "/"), ".."):
		return "", fmt.Errorf("the path %q leaves the repository", name)
	}
	if cleaned := path.Clean(name); cleaned != "." {
		return cleaned, nil
	}
	return "", nil
}
