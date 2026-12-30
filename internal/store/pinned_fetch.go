package store

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	GitDestination      = "git"
	DownloadDestination = "download"
)

// Destination is a specific endpoint and transport approved for one project restore.
type Destination struct {
	Address   string `json:"address"`
	Transport string `json:"transport"`
}

type pinnedFetchKey struct{}

// ArchiveVersion pins an npm selection to the tarball previously reviewed.
type ArchiveVersion struct {
	Registry string `json:"registry"`
	Selector string `json:"selector"`
	Address  string `json:"address"`
}

var archiveSelector = regexp.MustCompile(`^[A-Za-z0-9._+^~*<>=| ,\-]{1,160}$`)

func (a ArchiveVersion) Validate() error {
	if !archiveSelector.MatchString(a.Selector) ||
		(Destination{a.Registry, DownloadDestination}).Validate() != nil ||
		(Destination{a.Address, DownloadDestination}).Validate() != nil {
		return errFetchDestination
	}
	return nil
}

type fetchPolicy struct {
	destinations map[Destination]bool
	archives     map[[2]string]string
}

var errFetchDestination = errors.New("the project restore did not approve this fetch destination and transport")

// Validate checks a project fetch destination without contacting it.
func (d Destination) Validate() error {
	if d.Transport != GitDestination && d.Transport != DownloadDestination ||
		strings.ContainsFunc(d.Address, unicode.IsControl) {
		return errFetchDestination
	}
	if filepath.IsAbs(d.Address) && d.Transport == GitDestination && filepath.Clean(d.Address) == d.Address {
		return nil
	}
	u, err := url.Parse(d.Address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || u.Path == "" {
		return errFetchDestination
	}
	return nil
}

func restrictedFetch(ctx context.Context) (fetchPolicy, bool) {
	policy, exists := ctx.Value(pinnedFetchKey{}).(fetchPolicy)
	return policy, exists
}

func requireDestination(ctx context.Context, address, transport string) error {
	allowed, restricted := restrictedFetch(ctx)
	if restricted && !allowed.destinations[Destination{address, transport}] {
		return errFetchDestination
	}
	return nil
}

// PrepareProject stages the exact pinned source, using only the destinations the operator approved.
func (s Store) PrepareProject(
	ctx context.Context, pin Pinned, before *Source, approved []Destination, archives []ArchiveVersion,
) (*Candidate, error) {
	policy := fetchPolicy{destinations: make(map[Destination]bool, len(approved)), archives: map[[2]string]string{}}
	for _, destination := range approved {
		if err := destination.Validate(); err != nil {
			return nil, err
		}
		policy.destinations[destination] = true
	}
	for _, archive := range archives {
		key := [2]string{archive.Registry, archive.Selector}
		if err := archive.Validate(); err != nil || policy.archives[key] != "" ||
			!policy.destinations[Destination{archive.Address, DownloadDestination}] {
			return nil, errFetchDestination
		}
		policy.archives[key] = archive.Address
	}
	ctx = context.WithValue(ctx, pinnedFetchKey{}, policy)
	candidate, err := s.PreparePinned(ctx, pin, before)
	if err != nil {
		return nil, err
	}
	if !sameOrigins(pin.Commits, candidate.Snapshot.Commits) {
		return nil, errors.Join(errors.New("the staged content has different origins from the lock"), candidate.Close())
	}
	return candidate, nil
}

func sameOrigins(want, got []Commit) bool {
	if len(want) != len(got) {
		return false
	}
	for _, commit := range want {
		if !slices.Contains(got, commit) {
			return false
		}
	}
	return true
}
