package store

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// scpAddress is user@host:path. A host or user that starts with "-" would be read as an ssh option.
var scpAddress = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*@[A-Za-z0-9._][A-Za-z0-9._-]*:[^:-]`)

// checkAddress accepts https, ssh, user@host:path and an absolute path to a local repository.
func checkAddress(address string) error {
	switch {
	case address == "":
		return errors.New("the address is empty")
	case !utf8.ValidString(address) || strings.ContainsFunc(address, unicode.IsControl):
		return errors.New("the address has control characters")
	case strings.HasPrefix(address, "-"):
		return errors.New("the address starts with \"-\"")
	case strings.HasPrefix(address, "/"):
		if info, err := os.Stat(address); err != nil || !info.IsDir() {
			return fmt.Errorf("%q is not a folder with a Git repository", address)
		}
		return nil
	case strings.HasPrefix(address, "https://"), strings.HasPrefix(address, "ssh://"):
		parsed, err := url.Parse(address)
		if err != nil {
			return errors.New("the address is not a valid URL") // reason: the URL error would repeat a password
		}
		if _, ok := parsed.User.Password(); ok {
			return errors.New("the address has a password: use a Git credential helper or an SSH key")
		}
		// Beech stores and prints the address, and a token is often given as the user name or in the query.
		if parsed.Scheme == "https" && parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return errors.New("the address has a user name, a query or a fragment: remove it, and use a Git credential helper")
		}
		host, user := parsed.Hostname(), parsed.User.Username()
		if host == "" || strings.HasPrefix(host, "-") || strings.HasPrefix(user, "-") {
			return fmt.Errorf("%q has no valid host", address)
		}
		return nil
	case scpAddress.MatchString(address):
		return nil
	}
	return fmt.Errorf("%q is not supported: use https://, ssh://, user@host:path or an absolute path", address)
}

// checkRef refuses a ref that Git would read as an option, a pattern or a place to write to.
func checkRef(ref string) error {
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "+") || strings.ContainsAny(ref, ":*") ||
		strings.ContainsFunc(ref, unicode.IsControl) {
		return fmt.Errorf("%q is not a valid ref", ref)
	}
	return nil
}
