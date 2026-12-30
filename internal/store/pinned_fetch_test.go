package store

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

func TestProjectGitDestinations(t *testing.T) {
	testrepo.Isolate(t)
	fetched := loggedFetches(t, `echo 'could not read Username' >&2; exit 1`)
	origin := pkgformat.Origin{Address: "https://example.invalid/garden.git", GitHub: "demo/garden"}
	restricted := func(destinations ...Destination) context.Context {
		policy := fetchPolicy{destinations: map[Destination]bool{}}
		for _, destination := range destinations {
			policy.destinations[destination] = true
		}
		return context.WithValue(bg, pinnedFetchKey{}, policy)
	}
	dir := filepath.Join(t.TempDir(), "git")
	if _, _, err := fetchEntry(restricted(), dir, &origin, false); !errors.Is(err, errFetchDestination) {
		t.Fatalf("unapproved Git origin: %v", err)
	}
	if got := fetched(); len(got) != 0 {
		t.Fatalf("Git contacted %v before consent", got)
	}
	// Even an authentication refusal must never start the SSH fallback.
	if _, _, err := fetchEntry(restricted(Destination{origin.Address, GitDestination}), dir, &origin, false); err == nil {
		t.Fatal("the test Git should refuse the allowed request")
	}
	if got := fetched(); !slices.Equal(got, []string{origin.Address}) {
		t.Fatalf("attempted destinations: %v", got)
	}
	ctx := restricted(Destination{origin.Address, GitDestination})
	if _, err := fetchCommit(ctx, dir, origin.Address, "HEAD", strings.Repeat("a", 40)); err == nil ||
		!strings.Contains(err.Error(), "smart HTTP") {
		t.Fatalf("a restricted HTTPS fetch must stay shallow: %v", err)
	}
	if got := fetched(); !slices.Equal(got, []string{origin.Address}) {
		t.Fatalf("a pinned fetch fell back from its shallow request: %v", got)
	}
}

type projectRoundTrip func(*http.Request) (*http.Response, error)

func (run projectRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return run(request)
}

func TestProjectDownloadDestinations(t *testing.T) {
	const known = "https://example.invalid/archive.tgz"
	const redirect = "https://elsewhere.invalid/archive.tgz"
	const registry = "https://registry.invalid/@garden/a"
	var contacted []string
	previous := transport
	t.Cleanup(func() { transport = previous })
	transport = projectRoundTrip(func(request *http.Request) (*http.Response, error) {
		contacted = append(contacted, request.URL.String())
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {redirect}},
			Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})
	ctx := context.WithValue(bg, pinnedFetchKey{}, fetchPolicy{
		destinations: map[Destination]bool{{known, DownloadDestination}: true},
	})
	target := filepath.Join(t.TempDir(), "archive")
	if _, err := save(ctx, redirect, target); !errors.Is(err, errFetchDestination) || len(contacted) != 0 {
		t.Fatalf("unlisted download: %v, contacted %v", err, contacted)
	}
	if _, err := save(ctx, known, target); err == nil || !slices.Equal(contacted, []string{known}) {
		t.Fatalf("download redirect: %v, contacted %v", err, contacted)
	}
	contacted = nil
	npm := &pkgformat.Origin{Kind: pkgformat.KindNPM, Address: registry, Ref: "^1"}
	if _, _, err := fetchDownload(ctx, target, npm); !errors.Is(err, errFetchDestination) || len(contacted) != 0 {
		t.Fatalf("unpinned npm selection: %v, contacted %v", err, contacted)
	}
	ctx = context.WithValue(bg, pinnedFetchKey{}, fetchPolicy{
		destinations: map[Destination]bool{{known, DownloadDestination}: true},
		archives:     map[[2]string]string{{registry, "^1"}: known},
	})
	if _, _, err := fetchDownload(ctx, target, npm); err == nil || !slices.Equal(contacted, []string{known}) {
		t.Fatalf("pinned npm selection: %v, contacted %v", err, contacted)
	}
}

func TestProjectUsesReviewedNPMTarball(t *testing.T) {
	testrepo.Isolate(t)
	home, pages := open(t), map[string]string{}
	address, contacted := site(t, pages)
	first, later := plainTarball(t, "one"), plainTarball(t, "two")
	published(pages, address, map[string]string{"1.0.0": first}, `"latest":"1.0.0"`)
	installed := add(t, home, marketOf(t, npmEntry(address, "^1")))
	origin := packageOf(t, installed, "beds").Origin
	published(pages, address, map[string]string{"1.0.0": first, "1.1.0": later}, `"latest":"1.1.0"`)
	before := contacted.Load()
	seen := source(t, home, "m")
	pin := Pinned{Name: "m", Address: seen.Address, Ref: seen.Ref, Chosen: seen.Chosen,
		Digest: installed.Digest, Commits: installed.Commits}
	candidate, err := home.PrepareProject(bg, pin, &seen,
		[]Destination{{seen.Address, GitDestination}, {origin.Fetched, DownloadDestination}},
		[]ArchiveVersion{{origin.Address, origin.Ref, origin.Fetched}})
	if err != nil {
		t.Fatal(err)
	}
	if err := candidate.Close(); err != nil {
		t.Fatal(err)
	}
	if contacted.Load()-before != 1 || candidate.Snapshot.Digest != installed.Digest {
		t.Fatal("staging did not use only the reviewed tarball")
	}
}
