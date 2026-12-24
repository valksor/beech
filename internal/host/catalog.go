package host

import (
	"context"
	"encoding/json/jsontext"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// caller is what the client of the session is, as far as a host knows it.
func caller(handle string, content session.Session) catalog.Caller {
	return catalog.Caller{
		Dir: content.Directory, Role: scope.DefaultRole,
		Session: func() catalog.Session { return session.Read(handle, content.Directory) },
	}
}

func (c *connection) catalog(_ context.Context, params jsontext.Value) (any, error) {
	var in struct {
		Handle string `json:"handle"`
		Key    string `json:"key"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	_, content, err := c.open(home, in.Handle, in.Key)
	if err != nil {
		return nil, err
	}
	view := catalog.Resolve(caller(in.Handle, content))
	entries, problems := server.Entries(view)
	return struct {
		Items    []server.Entry `json:"items"`
		Problems []string       `json:"problems"`
	}{entries, append([]string{}, slices.Concat(view.Problems, problems, aboveProblems(view))...)}, nil
}
