package upstream

import (
	"net/http"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/servers"
)

// webTransport is Streamable HTTP, or the older SSE, with the same headers, login, address checks and time limits.
func (s *Session) webTransport(filled servers.Definition) (mcp.Transport, error) {
	client := &http.Client{Transport: s.web, CheckRedirect: s.web.redirect}
	if filled.Transport != servers.SSE {
		return &mcp.StreamableClientTransport{
			Endpoint: filled.URL, HTTPClient: client, MaxRetries: 1, DisableStandaloneSSE: true,
		}, nil
	}
	address, err := url.Parse(filled.URL)
	if err != nil {
		// The error would repeat the filled-in address.
		return nil, s.fail(Failed, "has a URL that cannot be read")
	}
	s.web.only, s.web.ended = address, func() { s.broken.Store(true) }
	return &mcp.SSEClientTransport{Endpoint: filled.URL, HTTPClient: client}, nil
}
