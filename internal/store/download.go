package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	// downloadLimit is how long one download can take.
	downloadLimit = 5 * time.Minute
	maxRedirects  = 5
)

// download is one file from an address. Its SHA-256 is its identity, as a commit is that of a repository.
type download struct {
	file, sum string
	err       error
}

// transport is what a download uses. A test replaces it.
var transport http.RoundTripper = http.DefaultTransport

// get downloads each address once, so that the second build at the approval uses what a person saw.
func (r *remotes) get(ctx context.Context, address string) (file, sum string, err error) {
	found, ok := r.downloads[address]
	if !ok {
		found.file = filepath.Join(r.dir, fmt.Sprintf("download-%d", len(r.downloads)+1))
		found.sum, found.err = save(ctx, address, found.file)
		if ctx.Err() != nil {
			return "", "", fmt.Errorf("download %q: %w", address, ctx.Err())
		}
		if r.downloads == nil {
			r.downloads = map[string]download{}
		}
		r.downloads[address] = found
	}
	return found.file, found.sum, found.err
}

func checkDownload(address string) error {
	if len(address) < 8 || address[:8] != "https://" {
		return fmt.Errorf("%q is not an https:// address", address)
	}
	return checkAddress(address)
}

// save writes what an address gives to a new file. No request has a login.
func save(ctx context.Context, address, name string) (sum string, err error) {
	if err := checkDownload(address); err != nil {
		return "", err
	}
	limited, cancel := context.WithTimeout(ctx, downloadLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(limited, http.MethodGet, address, nil)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", address, err)
	}
	client := http.Client{Transport: transport, CheckRedirect: func(next *http.Request, before []*http.Request) error {
		switch {
		case next.URL.Scheme != "https":
			return errors.New("it redirects to an address without https")
		case len(before) > maxRedirects:
			return errors.New("it redirects too often")
		}
		return nil
	}}
	answer, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", address, err)
	}
	defer func() { _ = answer.Body.Close() }() // reason: the body was only read
	if answer.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %q: the server answers %s", address, answer.Status)
	}
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", address, err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(answer.Body, maxTotalBytes+1))
	switch {
	case err != nil:
		return "", fmt.Errorf("download %q: %w", address, err)
	case size > maxTotalBytes:
		return "", fmt.Errorf("download %q: it is larger than %d MB", address, maxTotalBytes>>20)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
