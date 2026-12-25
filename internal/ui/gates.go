package ui

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"time"
)

const (
	// tokenHeader has the token that only the page got. A cookie counts for each port of this computer, so it is not
	// enough alone.
	tokenHeader = "Beech-Token"
	// bodyLimit is the largest request.
	bodyLimit = 256 << 10
	// workLimit is the longest time of one request.
	workLimit = 10 * time.Minute

	policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
)

// ServeHTTP adds the headers of each answer, and refuses a request for another address.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Content-Security-Policy", policy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cache-Control", "no-store")
	// A name that another page points to this computer must get nothing.
	if r.Host != s.host {
		refuse(w, http.StatusForbidden, "this is not the address of Beech")
		return
	}
	if !s.enter() {
		refuse(w, http.StatusServiceUnavailable, "the page of Beech has ended")
		return
	}
	defer s.requests.Done()
	s.routes.ServeHTTP(w, r)
}

// authorized reports that the request is of the page that a link opened.
func (s *Server) authorized(r *http.Request) bool {
	cookie, err := r.Cookie(s.cookieName)
	return err == nil && same(cookie.Value, s.cookie) && same(r.Header.Get(tokenHeader), s.token)
}

// fromPage reports that a write comes from a script of the page, and not from a form or from another page.
func (s *Server) fromPage(r *http.Request) bool {
	return r.Header.Get("Content-Type") == "application/json" && r.Header.Get("Origin") == "http://"+s.host
}

// api serves one method of the JSON interface. The pattern has the method: each one that is no GET is a POST.
func (s *Server) api(routes *http.ServeMux, pattern string, run func(context.Context, *http.Request) (any, error)) {
	routes.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			refuse(w, http.StatusForbidden, "open the page again with \"beech ui\"")
			return
		}
		if r.Method != http.MethodGet && !s.fromPage(r) {
			refuse(w, http.StatusForbidden, "this request is not from the page of Beech")
			return
		}
		defer s.used()()
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		ctx, cancel := context.WithTimeout(r.Context(), workLimit)
		defer cancel()
		result, err := run(ctx, r)
		var large *http.MaxBytesError
		switch {
		case errors.As(err, &large):
			refuse(w, http.StatusRequestEntityTooLarge, "the request is too large")
		case err != nil:
			refuse(w, http.StatusUnprocessableEntity, err.Error())
		default:
			answer(w, http.StatusOK, result)
		}
	})
}

// decode reads the body strictly. No error quotes a value of it.
func decode(r *http.Request, into any) error {
	err := json.UnmarshalRead(r.Body, into, json.RejectUnknownMembers(true))
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return large
	}
	if err != nil {
		return errors.New("the request cannot be read")
	}
	return nil
}

func refuse(w http.ResponseWriter, status int, message string) {
	answer(w, status, map[string]string{"error": message})
}

func answer(w http.ResponseWriter, status int, value any) {
	// Text of a package can have bytes that are no UTF-8.
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		status, data = http.StatusInternalServerError, []byte(`{"error":"Beech cannot write the answer"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data) // reason: a browser that is gone cannot get an error either
}
