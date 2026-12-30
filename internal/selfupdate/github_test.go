package selfupdate

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLatestRelease(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		var data any
		switch {
		case req.URL.Path == "/latest":
			data = release{Tag: "v1.8.0"}
		case req.URL.Query().Get("page") == "1":
			out.Header().Set("Link", `<https://unexpected.example/releases?page=2>; rel="next"`)
			data = []release{
				{Tag: "v1.9.9", Draft: true}, {Tag: "v1.8.0"},
				{Tag: "v1.9.0-rc.2", Prerelease: true}, {Tag: "nightly"},
			}
		case req.URL.Query().Get("page") == "2":
			data = []release{{Tag: "v1.9.0-rc.10", Prerelease: true}}
		default:
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := json.NewEncoder(out).Encode(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	repo := repository{client: server.Client(), api: server.URL}
	for _, test := range []struct {
		prerelease bool
		want       string
	}{{false, "v1.8.0"}, {true, "v1.9.0-rc.10"}} {
		got, err := repo.latest(t.Context(), test.prerelease)
		if err != nil || got.Tag != test.want {
			t.Errorf("prerelease %t: got %s, %v, want %s", test.prerelease, got.Tag, err, test.want)
		}
	}
}

func TestStableSkipsNonVersionRelease(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		var data any = []release{{Tag: "v2.0.0", Prerelease: true}, {Tag: "v1.8.0"}, {Tag: "nightly"}}
		if req.URL.Path == "/latest" {
			data = release{Tag: "nightly"}
		}
		if err := json.NewEncoder(out).Encode(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	repo := repository{client: server.Client(), api: server.URL}
	if got, err := repo.latest(t.Context(), false); err != nil || got.Tag != "v1.8.0" {
		t.Fatalf("stable release: %+v, %v", got, err)
	}
}

func TestReleaseEligibility(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		release
		prerelease bool
		want       bool
	}{
		{release{Tag: "v1.2.3"}, false, true},
		{release{Tag: "v1.2.3", Prerelease: true}, false, false},
		{release{Tag: "v1.2.3", Prerelease: true}, true, true},
		{release{Tag: "v1.2.3-rc.1"}, false, false},
		{release{Tag: "v1.2.3-rc.1"}, true, true},
		{release{Tag: "v1.2.3", Draft: true}, true, false},
		{release{Tag: "1.2.3"}, true, false},
		{release{Tag: "v1.2"}, true, false},
	} {
		if got := test.eligible(test.prerelease) != nil; got != test.want {
			t.Errorf("%+v: eligible = %t", test, got)
		}
	}
}

func TestDownloadVerifiesAsset(t *testing.T) {
	t.Parallel()
	const platform = "linux-arm64"
	const name = "beech-v1.2.3-linux-arm64.tar.gz"
	data := []byte("Beech bundle")
	asset := releaseAsset{Name: name, State: "uploaded", Size: int64(len(data)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/v1.2.3/"+name {
			t.Errorf("wrong archive path: %s", req.URL.Path)
		}
		if _, err := out.Write(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	repo := repository{client: server.Client(), downloads: server.URL}
	for _, test := range []struct {
		name   string
		assets []releaseAsset
	}{
		{"verified", []releaseAsset{asset}},
		{"missing", nil},
		{"duplicate", []releaseAsset{asset, asset}},
		{"digest missing", []releaseAsset{{Name: name, State: "uploaded", Size: asset.Size}}},
		{"digest mismatch", []releaseAsset{{Name: name, State: "uploaded", Size: asset.Size, Digest: "sha256:" + strings.Repeat("0", 64)}}},
		{"size mismatch", []releaseAsset{{Name: name, State: "uploaded", Size: asset.Size - 1, Digest: asset.Digest}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			err := repo.download(t.Context(), release{Tag: "v1.2.3", Assets: test.assets}, platform, &out)
			if test.name == "verified" {
				if err != nil || !bytes.Equal(out.Bytes(), data) {
					t.Fatalf("got %q, %v", out.Bytes(), err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid asset")
			}
		})
	}
}

func TestGitHubRedirect(t *testing.T) {
	t.Parallel()
	for address, want := range map[string]bool{
		"https://release-assets.githubusercontent.com/file": true,
		"http://release-assets.githubusercontent.com/file":  false,
		"https://github.com.evil.example/file":              false,
		"https://github.com:1234/file":                      false,
		"https://token@github.com/file":                     false,
	} {
		req, err := http.NewRequest(http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := githubRedirect(req, nil) == nil; got != want {
			t.Errorf("%s: allowed = %t", address, got)
		}
	}
}
