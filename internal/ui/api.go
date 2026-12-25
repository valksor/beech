package ui

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path"
	"path/filepath"
)

// opened is what index.html gets. The token is empty without a used link.
type opened struct{ Token, Page, Target string }

func (s *Server) newRoutes() *http.ServeMux {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { s.show(w, opened{}) })
	routes.HandleFunc("GET /{file}", serveAsset)
	routes.HandleFunc("GET /open", s.openLink)
	s.api(routes, "GET /api/state", s.state)
	s.api(routes, "GET /api/directory", s.directory)
	s.api(routes, "POST /api/preview/{action}", s.preview)
	s.api(routes, "POST /api/apply", s.apply)
	s.api(routes, "POST /api/check", s.check)
	s.api(routes, "POST /api/close", s.close)
	return routes
}

// serveAsset gives a script, the style sheet or the icon of the page. index.html is a template, and is none of them.
func serveAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if kind := path.Ext(name); kind != ".js" && kind != ".css" && kind != ".svg" {
		http.NotFound(w, r)
		return
	}
	http.ServeFileFS(w, r, assets, "assets/"+name)
}

func (s *Server) show(w http.ResponseWriter, data opened) {
	var out bytes.Buffer
	if err := index.Execute(&out, data); err != nil {
		refuse(w, http.StatusInternalServerError, "Beech cannot make the page")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(out.Bytes()) // reason: a browser that is gone cannot get an error either
}

// openLink gives the browser of a link the cookie and the token.
func (s *Server) openLink(w http.ResponseWriter, r *http.Request) {
	found := s.take(r.URL.Query().Get("t"))
	if found == nil {
		refuse(w, http.StatusForbidden, "this link was used or is too old: open the page again with \"beech ui\"")
		return
	}
	// Not Secure, because the address is http on this computer.
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName, Value: s.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	s.show(w, opened{Token: s.token, Page: found.page, Target: found.target})
}

func (s *Server) state(ctx context.Context, _ *http.Request) (any, error) {
	state, err := s.config.State(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": state, "logins": s.loginStates()}, nil
}

func (s *Server) directory(ctx context.Context, r *http.Request) (any, error) {
	query := r.URL.Query()
	directory := query.Get("dir")
	if !filepath.IsAbs(directory) {
		return nil, errors.New(`"dir" must be an absolute path`)
	}
	var role *string
	if query.Has("role") {
		given := query.Get("role")
		role = &given
	}
	return s.config.Directory(ctx, directory, role)
}

// close ends the server after the answer: the end waits for the running requests.
func (s *Server) close(context.Context, *http.Request) (any, error) {
	s.stop()
	return map[string]bool{"closed": true}, nil
}
