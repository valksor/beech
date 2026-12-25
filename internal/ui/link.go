package ui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// linkLife is how long a link works.
const linkLife = time.Minute

// OpenAddress starts the program of the system that opens an address or a file, without a shell. A test replaces it.
var OpenAddress = func(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "/usr/bin/open"
	}
	command := exec.Command(program, address)
	if err := command.Start(); err != nil {
		return fmt.Errorf("start %s: %w", program, err)
	}
	go func() { _ = command.Wait() }() // reason: a failed program shows no page, and a person opens it again
	return nil
}

// link opens the page once. page and target say what the page shows first.
type link struct {
	token, file  string
	page, target string
	expires      time.Time
}

// secret is 256 random bits as text.
func secret() string {
	bytes := make([]byte, 32)
	// It never fails: the program ends instead.
	_, _ = rand.Read(bytes)
	return base64.RawURLEncoding.EncodeToString(bytes)
}

// same compares in constant time, and nothing is the same as an empty secret.
func same(given, secret string) bool {
	return secret != "" && subtle.ConstantTimeCompare([]byte(given), []byte(secret)) == 1
}

// Open shows the page in the browser, with a new link that replaces the one before. The link is never printed or
// returned: another program can read the command line of the browser, so the browser gets a file that goes on to it.
func (s *Server) Open(shown, target string) error {
	if err := os.MkdirAll(s.home.Dir(), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", s.home.Dir(), err)
	}
	next := &link{token: secret(), page: shown, target: target}
	file, err := os.CreateTemp(s.home.Dir(), "ui-open-*.html") // mode 0600
	if err != nil {
		return fmt.Errorf("make the file for the browser: %w", err)
	}
	next.file = file.Name()
	address := "http://" + s.host + "/open?t=" + next.token
	_, err = fmt.Fprintf(file, "<!doctype html><meta charset=\"utf-8\"><title>Beech</title>"+
		"<meta http-equiv=\"refresh\" content=\"0;url=%s\"><a href=\"%s\">Open Beech</a>\n", address, address)
	if err := errors.Join(err, file.Close()); err != nil {
		return errors.Join(fmt.Errorf("write the file for the browser: %w", err), remove(next.file))
	}

	s.lock.Lock()
	if s.ended {
		s.lock.Unlock()
		return errors.Join(errors.New("the page of Beech has ended"), remove(next.file))
	}
	s.dropLink()
	next.expires, s.last = now().Add(linkLife), now()
	s.link = next
	s.lock.Unlock()

	if err := OpenAddress(next.file); err != nil {
		s.lock.Lock()
		defer s.lock.Unlock()
		if s.link == next {
			s.dropLink()
		}
		return fmt.Errorf("open the browser: %w", err)
	}
	return nil
}

// take uses the link with the token, once. It gives nil for another token and for an old link.
func (s *Server) take(token string) *link {
	s.lock.Lock()
	defer s.lock.Unlock()
	found := s.link
	if found == nil || !same(token, found.token) || !now().Before(found.expires) {
		return nil
	}
	s.dropLink()
	s.last = now()
	return found
}

// dropLink ends the link and removes its file. The caller holds s.lock.
func (s *Server) dropLink() {
	if s.link == nil {
		return
	}
	// reason: a file that stays has a link that does not work any more
	_ = remove(s.link.file)
	s.link = nil
}

func remove(file string) error {
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", file, err)
	}
	return nil
}
