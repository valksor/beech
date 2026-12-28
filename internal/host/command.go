package host

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// command runs a command or a skill that a person typed in the host.
func (c *connection) command(ctx context.Context, params jsontext.Value) (any, error) {
	var in struct {
		Handle    string `json:"handle"`
		Key       string `json:"key"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, refused(codeBadRequest, `"name" is missing`)
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	folder, content, err := c.open(home, in.Handle, in.Key)
	if err != nil {
		return nil, err
	}
	// The privacy rule counts on it: a person can start these commands only where the session says so.
	if !content.Commands {
		return nil, refused(codeNotAllowed, `the session was made without "commands": true`)
	}
	tools := server.NewHookTools()
	// reason: the hooks have answered, and a server that does not end well changes nothing
	defer func() { _ = tools.Close() }()
	answer, err := hooks.Command(ctx, hooks.CommandRequest{
		Caller: caller(in.Handle, content), Env: c.env, Clean: c.clean, Call: tools.Call, Name: in.Name, Arguments: in.Arguments,
	})
	var unknown *hooks.NoCommandError
	switch {
	case errors.As(err, &unknown):
		return nil, refused(codeUnknownItem, "%s", c.clean(err.Error()))
	case err != nil:
		return nil, refused(codeInternal, "%s", c.clean(err.Error()))
	}
	if answer.Status == hooks.CommandPrompt {
		// reason: a sandbox can keep the folder read-only, and the command works without the record
		_ = session.Record(context.WithoutCancel(ctx), folder, answer.Ref)
	}
	return answer, nil
}
