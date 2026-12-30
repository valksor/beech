package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
var transport http.RoundTripper = guarded{}

// guarded keeps a marketplace from using Beech to reach this computer and the metadata service of a cloud. A private
// network stays reachable, because a company can have its registry there.
type guarded struct{}

// direct connects without a proxy, and looks at the address that a name really has.
var direct = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		return checkHost(host)
	}}).DialContext
	return transport
}()

func (guarded) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := checkHost(request.URL.Hostname()); err != nil {
		return nil, err
	}
	if _, restricted := restrictedFetch(request.Context()); !restricted {
		if proxy, err := http.ProxyFromEnvironment(request); err != nil || proxy != nil {
			return http.DefaultTransport.RoundTrip(request)
		}
	}
	return direct.RoundTrip(request)
}

// checkHost refuses a name or an address of this computer or of its link.
func checkHost(host string) error {
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	address, err := netip.ParseAddr(name)
	address = address.Unmap()
	local := err == nil && (address.IsLoopback() || address.IsUnspecified() || address.IsLinkLocalUnicast() ||
		address.IsMulticast() || address == metadataAddress)
	if local || name == "localhost" || strings.HasSuffix(name, ".localhost") || name == "metadata.google.internal" {
		return fmt.Errorf("%q is an address of this computer or of a cloud service, which no download can use", host)
	}
	return nil
}

// metadataAddress is that of a cloud over IPv6. The one of IPv4 is link-local.
var metadataAddress = netip.MustParseAddr("fd00:ec2::254")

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
	if err := requireDestination(ctx, address, DownloadDestination); err != nil {
		return "", err
	}
	if err := checkDownload(address); err != nil {
		return "", err
	}
	limited, cancel := context.WithTimeout(ctx, downloadLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(limited, http.MethodGet, address, nil)
	if err != nil {
		return "", fmt.Errorf("download %q: %w", address, err)
	}
	// Else Go unpacks what a server marks as packed, and the SHA-256 is not the one of the file.
	request.Header.Set("Accept-Encoding", "identity")
	client := http.Client{Transport: transport, CheckRedirect: func(next *http.Request, before []*http.Request) error {
		if _, restricted := restrictedFetch(ctx); restricted {
			return errors.New("project restore does not follow redirects")
		}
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
