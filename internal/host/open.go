package host

import (
	"context"
	"encoding/json/jsontext"
	"slices"

	"github.com/valksor/beech/internal/ui"
)

// targetLimit is the longest "target" of "open".
const targetLimit = 200

// pageNames are the pages that a host can ask for.
var pageNames = []string{"sources", "packages", "rules", "roles", "approval"}

// showPage answers "open": it shows a page of Beech to the person at this computer. The answer has no address: the page approves what the
// person says in it, and nothing that the host says.
func (c *connection) showPage(_ context.Context, params jsontext.Value) (any, error) {
	var in struct {
		Page   string `json:"page"`
		Target string `json:"target"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if !slices.Contains(pageNames, in.Page) {
		return nil, refused(codeBadRequest, `"page" must be sources, packages, rules, roles or approval`)
	}
	if len(in.Target) > targetLimit {
		return nil, refused(codeBadRequest, `"target" is longer than %d bytes`, targetLimit)
	}
	server, err := c.dashboard()
	if err == nil {
		err = server.Open(in.Page, in.Target)
	}
	if err != nil {
		return nil, refused(codeOpenFailed, "%s", c.clean(err.Error()))
	}
	return map[string]bool{"opened": true}, nil
}

// dashboard is the server of the pages that runs, or a new one. It ends with the connection.
func (c *connection) dashboard() (*ui.Server, error) {
	c.showing.Lock()
	defer c.showing.Unlock()
	if c.server != nil {
		select {
		case <-c.server.Done():
		default:
			return c.server, nil
		}
	}
	server, err := ui.Start(c.life, c.pages)
	if err != nil {
		return nil, err
	}
	c.server = server
	return server, nil
}
