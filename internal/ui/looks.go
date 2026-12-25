package ui

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
)

// look makes the preview of one action from the body of its request. The string is the server of a login.
type look func(context.Context, *Server, *http.Request) (*manage.Change, string, error)

// from reads the body of a preview as In.
func from[In any](run func(context.Context, manage.Manager, In) (*manage.Change, error)) look {
	return func(ctx context.Context, s *Server, r *http.Request) (*manage.Change, string, error) {
		var in In
		if err := decode(r, &in); err != nil {
			return nil, "", err
		}
		change, err := run(ctx, s.manager(), in)
		return change, "", err
	}
}

type (
	named struct {
		Name string `json:"name"`
	}
	rule struct {
		Rule config.Rule `json:"rule"`
		// What is required, as the three flags of "beech rule set" say it. Its events come from the hooks of now.
		Required         []string `json:"required"`
		RequiredPrograms []string `json:"required_programs"`
		RequiredExplicit []string `json:"required_explicit"`
	}
	grant struct {
		Package string       `json:"package"`
		Grant   config.Grant `json:"grant"`
	}
	directory struct {
		Directory string `json:"directory"`
	}
	projectSet struct {
		Directory string         `json:"directory"`
		Hooks     string         `json:"hooks"`
		Home      *config.Mirror `json:"home"`
		Sandbox   bool           `json:"sandbox"`
		Grant     config.Grant   `json:"grant"`
	}
	source struct {
		Source string `json:"source"`
	}
	follow struct {
		Source string `json:"source"`
		Follow bool   `json:"follow"`
	}
	role struct {
		Name string      `json:"name"`
		Role config.Role `json:"role"`
	}
	option struct {
		Package string `json:"package"`
		Key     string `json:"key"`
	}
	program struct {
		Name        string   `json:"name"`
		Package     string   `json:"package"`
		Command     []string `json:"command"`
		Arguments   bool     `json:"arguments"`
		Description string   `json:"description"`
	}
	ownServer struct {
		Name        string         `json:"name"`
		Declaration jsontext.Value `json:"declaration"`
	}
	server struct {
		Server string `json:"server"`
	}
	secretValue struct {
		manage.SecretTarget
		Expires string `json:"expires"`
	}
	loginRequest struct {
		Server       string   `json:"server"`
		ClientID     string   `json:"client_id"`
		ClientSecret string   `json:"client_secret"`
		Scopes       []string `json:"scopes"`
	}
)

var looks = map[string]look{
	"source-add": from(func(ctx context.Context, m manage.Manager, in manage.NewSource) (*manage.Change, error) {
		return m.AddSource(ctx, in, nil)
	}),
	"source-update": from(func(ctx context.Context, m manage.Manager, in source) (*manage.Change, error) {
		return m.UpdateSource(ctx, in.Source)
	}),
	"source-follow": from(func(ctx context.Context, m manage.Manager, in follow) (*manage.Change, error) {
		return m.FollowSource(ctx, in.Source, in.Follow)
	}),
	"source-rollback": from(func(ctx context.Context, m manage.Manager, in source) (*manage.Change, error) {
		return m.RollbackSource(ctx, in.Source)
	}),
	"source-remove": from(func(ctx context.Context, m manage.Manager, in source) (*manage.Change, error) {
		return m.RemoveSource(ctx, in.Source)
	}),
	"role-set": from(func(ctx context.Context, m manage.Manager, in role) (*manage.Change, error) {
		return m.SetRole(ctx, in.Name, in.Role)
	}),
	"role-remove": from(func(ctx context.Context, m manage.Manager, in named) (*manage.Change, error) {
		return m.RemoveRole(ctx, in.Name)
	}),
	"option-set": from(func(ctx context.Context, m manage.Manager, in option) (*manage.Change, error) {
		return m.SetOption(ctx, in.Package, in.Key)
	}),
	"option-remove": from(func(ctx context.Context, m manage.Manager, in option) (*manage.Change, error) {
		return m.RemoveOption(ctx, in.Package, in.Key)
	}),
	"program-add": from(func(ctx context.Context, m manage.Manager, in program) (*manage.Change, error) {
		if len(in.Command) == 0 {
			return nil, errors.New("a program needs a command")
		}
		return m.AddProgram(ctx, in.Name, in.Package,
			config.Program{Command: in.Command, Arguments: in.Arguments, Description: in.Description})
	}),
	"program-remove": from(func(ctx context.Context, m manage.Manager, in named) (*manage.Change, error) {
		return m.RemoveProgram(ctx, in.Name)
	}),
	"server-add": from(func(ctx context.Context, m manage.Manager, in ownServer) (*manage.Change, error) {
		return m.AddServer(ctx, in.Name, in.Declaration)
	}),
	"server-remove": from(func(ctx context.Context, m manage.Manager, in named) (*manage.Change, error) {
		return m.RemoveServer(ctx, in.Name)
	}),
	"server-approve": from(func(ctx context.Context, m manage.Manager, in server) (*manage.Change, error) {
		return m.ApproveMarks(ctx, in.Server)
	}),
	"secret-set": from(func(ctx context.Context, m manage.Manager, in secretValue) (*manage.Change, error) {
		return m.SetSecret(ctx, in.SecretTarget, in.Expires)
	}),
	"secret-remove": from(func(ctx context.Context, m manage.Manager, in manage.SecretTarget) (*manage.Change, error) {
		return m.RemoveSecret(ctx, in)
	}),
	"logout": from(func(ctx context.Context, m manage.Manager, in server) (*manage.Change, error) {
		return m.Logout(ctx, in.Server)
	}),
	"login": startLogin,
	"rule-set": from(func(ctx context.Context, m manage.Manager, in rule) (*manage.Change, error) {
		required := manage.Requirement{Hooks: in.Required, Programs: in.RequiredPrograms, Explicit: in.RequiredExplicit}
		return m.SetRule(ctx, in.Rule, required)
	}),
	"rule-remove": from(func(ctx context.Context, m manage.Manager, in named) (*manage.Change, error) {
		return m.RemoveRule(ctx, in.Name)
	}),
	"grant-set": from(func(ctx context.Context, m manage.Manager, in grant) (*manage.Change, error) {
		return m.SetGrant(ctx, in.Package, in.Grant, nil)
	}),
	"grant-remove": from(func(ctx context.Context, m manage.Manager, in grant) (*manage.Change, error) {
		return m.RemoveGrant(ctx, in.Package)
	}),
	"project-set": from(func(ctx context.Context, m manage.Manager, in projectSet) (*manage.Change, error) {
		if err := absolute(in.Directory); err != nil {
			return nil, err
		}
		return m.SetProject(ctx, in.Directory, manage.ProjectChoice{
			Hooks: in.Hooks, Home: in.Home, Sandbox: in.Sandbox, Grant: in.Grant,
		})
	}),
	"project-approve": from(func(ctx context.Context, m manage.Manager, in directory) (*manage.Change, error) {
		if err := absolute(in.Directory); err != nil {
			return nil, err
		}
		return m.ApproveProject(ctx, in.Directory)
	}),
	"project-remove": from(func(ctx context.Context, m manage.Manager, in directory) (*manage.Change, error) {
		if err := absolute(in.Directory); err != nil {
			return nil, err
		}
		return m.RemoveProject(ctx, in.Directory)
	}),
}

// absolute refuses a path that would mean one below the folder of the server, which the page does not know.
func absolute(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("give the directory as an absolute path")
	}
	return nil
}

// startLogin starts an attempt, which lives as long as the server and not only as long as its request.
func startLogin(_ context.Context, s *Server, r *http.Request) (*manage.Change, string, error) {
	var in loginRequest
	if err := decode(r, &in); err != nil {
		return nil, "", err
	}
	options := manage.LoginOptions{ClientID: in.ClientID, Scopes: in.Scopes}
	if in.ClientSecret != "" {
		if in.ClientID == "" {
			return nil, "", errors.New("a client secret needs the ID of its client")
		}
		options.Secret = func() (string, error) { return in.ClientSecret, nil }
	}
	started, err := s.manager().Login(s.base, catalog.Resolve(s.config.Caller), in.Server, options)
	if err != nil {
		return nil, "", err
	}
	return started.Change, started.Server.Name, nil
}
