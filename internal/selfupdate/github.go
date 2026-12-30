package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

const (
	maxMetadata = 8 << 20
	maxDownload = 256 << 20
)

type repository struct {
	client    *http.Client
	api       string
	downloads string
}

func githubRepository() repository {
	return repository{
		client:    &http.Client{Timeout: 2 * time.Minute, CheckRedirect: githubRedirect},
		api:       "https://api.github.com/repos/valksor/beech/releases",
		downloads: "https://github.com/valksor/beech/releases/download",
	}
}

func githubRedirect(req *http.Request, via []*http.Request) error {
	if len(via) < 5 && req.URL.Scheme == "https" && req.URL.Port() == "" && req.URL.User == nil {
		switch req.URL.Hostname() {
		case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("refuse an unexpected GitHub redirect")
}

type release struct {
	Tag        string          `json:"tag_name"`
	Draft      bool            `json:"draft"`
	Prerelease bool            `json:"prerelease"`
	Assets     []releaseAsset  `json:"assets"`
	Version    *semver.Version `json:"-"`
}

type releaseAsset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func (r release) eligible(prerelease bool) *semver.Version {
	tag, prefixed := strings.CutPrefix(r.Tag, "v")
	if r.Draft || !prefixed || len(tag) > 100 {
		return nil
	}
	version, err := semver.StrictNewVersion(tag)
	if err != nil || (!prerelease && (r.Prerelease || version.Prerelease() != "")) {
		return nil
	}
	return version
}

func (r repository) latest(ctx context.Context, prerelease bool) (release, error) {
	if !prerelease {
		var selected release
		if _, err := r.metadata(ctx, r.api+"/latest", &selected); err != nil {
			return release{}, err
		}
		selected.Version = selected.eligible(false)
		if selected.Version != nil {
			return selected, nil
		}
	}

	var selected release
	for page := 1; page <= 100; page++ {
		var releases []release
		more, err := r.metadata(ctx, fmt.Sprintf("%s?per_page=100&page=%d", r.api, page), &releases)
		if err != nil {
			return release{}, err
		}
		for _, candidate := range releases {
			candidate.Version = candidate.eligible(prerelease)
			if candidate.Version == nil {
				continue
			}
			if selected.Version == nil || candidate.Version.GreaterThan(selected.Version) ||
				(candidate.Version.Equal(selected.Version) && selected.Prerelease && !candidate.Prerelease) {
				selected = candidate
			}
		}
		if !more {
			if selected.Version == nil {
				if !prerelease {
					return release{}, errors.New("GitHub has no stable Beech release with a valid version")
				}
				return release{}, errors.New("GitHub has no published Beech release with a valid version")
			}
			return selected, nil
		}
	}
	return release{}, errors.New("GitHub returned too many pages of Beech releases")
}

func (r repository) metadata(ctx context.Context, address string, target any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	response, err := r.get(ctx, address, "application/vnd.github+json")
	if err != nil {
		return false, fmt.Errorf("read Beech releases: %w", err)
	}
	defer func() { _ = response.Body.Close() }() // reason: it is only read
	data, err := io.ReadAll(io.LimitReader(response.Body, maxMetadata+1))
	if err != nil {
		return false, fmt.Errorf("read GitHub release data: %w", err)
	}
	if len(data) > maxMetadata {
		return false, errors.New("GitHub release data exceeds the size limit")
	}
	if err := json.Unmarshal(data, target); err != nil {
		return false, fmt.Errorf("decode GitHub release data: %w", err)
	}
	for _, link := range response.Header.Values("Link") {
		if strings.Contains(link, `rel="next"`) {
			return true, nil
		}
	}
	return false, nil
}

func (r repository) get(ctx context.Context, address, accept string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("Accept-Encoding", "identity")
	response, err := r.client.Do(request)
	if err != nil {
		// A redirected download URL can contain a temporary access token.
		var transfer *url.Error
		if errors.As(err, &transfer) {
			return nil, transfer.Err
		}
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close() // reason: the HTTP error is what matters
		return nil, fmt.Errorf("GitHub returned %s", response.Status)
	}
	return response, nil
}

func (r release) archive(platform string) (releaseAsset, error) {
	name := "beech-" + r.Tag + "-" + platform + ".tar.gz"
	var found releaseAsset
	for _, asset := range r.Assets {
		if asset.Name != name {
			continue
		}
		if found.Name != "" {
			return releaseAsset{}, fmt.Errorf("GitHub lists more than one asset named %s", name)
		}
		found = asset
	}
	if found.State != "uploaded" || found.Size <= 0 || found.Size > maxDownload {
		return releaseAsset{}, fmt.Errorf("GitHub has no complete archive named %s", name)
	}
	return found, nil
}

func (r repository) download(ctx context.Context, selected release, platform string, dest io.Writer) error {
	asset, err := selected.archive(platform)
	if err != nil {
		return err
	}
	sum, prefixed := strings.CutPrefix(asset.Digest, "sha256:")
	expected, err := hex.DecodeString(sum)
	if !prefixed || err != nil || len(expected) != sha256.Size {
		return fmt.Errorf("GitHub has no valid SHA-256 digest for %s", asset.Name)
	}
	address := r.downloads + "/" + url.PathEscape(selected.Tag) + "/" + url.PathEscape(asset.Name)
	response, err := r.get(ctx, address, "application/octet-stream")
	if err != nil {
		return fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer func() { _ = response.Body.Close() }() // reason: it is only read
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dest, hash), io.LimitReader(response.Body, asset.Size+1))
	if err != nil {
		return fmt.Errorf("save %s: %w", asset.Name, err)
	}
	if n != asset.Size || !bytes.Equal(hash.Sum(nil), expected) {
		return fmt.Errorf("size or SHA-256 digest does not match for %s", asset.Name)
	}
	return nil
}
