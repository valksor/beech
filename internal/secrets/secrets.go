// Package secrets keeps the values that a person stored for packages, in credentials.json of the Beech home.
// No error of this package has a value in it.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

const (
	fileName = "credentials.json"
	version  = 1
)

// Binding is who gets a value. Nothing else gets it.
type Binding struct {
	// Source is the address of the source of the package. It and Package are empty for a server that a person added.
	Source  string `json:"source"`
	Package string `json:"package"`
	// Server is empty for the scripts of the package, and Origin too, as for a stdio server.
	Server   string `json:"server,omitempty"`
	Origin   string `json:"origin,omitempty"`
	Variable string `json:"variable,omitempty"`
	// Login marks the login to the server, which has no variable and is never given as a value.
	Login bool `json:"login,omitzero"`
	// Option marks a sensitive userConfig value of a package, whose variable is the key of the option.
	Option bool `json:"option,omitzero"`
}

// Own reports whether the value is for a server that a person added.
func (b Binding) Own() bool { return b.Package == "" }

// whole reports that the binding names a package with its source, or a server that a person added.
func (b Binding) whole() bool {
	if b.Own() {
		return b.Source == "" && b.Server != ""
	}
	return b.Source != ""
}

// Entry is one stored value. It has Value in the plain file store, and Sealed with the keychain.
type Entry struct {
	Binding
	Set time.Time `json:"set"`
	// Expires is a date, or empty.
	Expires string `json:"expires,omitempty"`
	// Service is the origin of the login service of a login.
	Service string  `json:"service,omitempty"`
	Value   *string `json:"value,omitzero"`
	Sealed  []byte  `json:"sealed,omitempty"`
}

// Expired reports whether the date of the entry is over.
func (e Entry) Expired() bool { return e.Expires != "" && time.Now().Format(time.DateOnly) > e.Expires }

type content struct {
	Version int     `json:"version"`
	Values  []Entry `json:"values"`
}

// Store is the stored values of one home folder.
type Store struct {
	home  store.Store
	plain bool
}

// Open takes "secret_store" of config.json. Only macOS has a keychain.
func Open(home store.Store, setting string) Store {
	return Store{home, setting == "file" || runtime.GOOS != "darwin"}
}

// Plain reports whether the values are plain in the file, and not encrypted with a key of the keychain.
func (s Store) Plain() bool { return s.plain }

func (s Store) file() string { return filepath.Join(s.home.Dir(), fileName) }

// Entries reads the file. It needs no key.
func (s Store) Entries() ([]Entry, error) {
	file := s.file()
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the stored values: %w", err)
	}
	var read content
	if err := store.DecodeJSON(file, data, &read); err != nil {
		// The message of the decoder can quote the file, which holds values, so only the place is kept.
		var syntax *jsontext.SyntacticError
		var semantic *json.SemanticError
		var offset int64
		switch {
		case errors.As(err, &syntax):
			offset = syntax.ByteOffset
		case errors.As(err, &semantic):
			offset = semantic.ByteOffset
		}
		return nil, fmt.Errorf("%s: not a valid file of stored values, near byte %d", file, offset)
	}
	if read.Version != version {
		return nil, fmt.Errorf("%s: \"version\" is %d, and this Beech reads %d", file, read.Version, version)
	}
	seen := map[Binding]bool{}
	for i, entry := range read.Values {
		named := CheckName(entry.Variable) == nil
		if entry.Option {
			named = pkgformat.ValidOptionKey(entry.Variable) && !entry.Own() && !entry.Login &&
				entry.Server == "" && entry.Origin == ""
		}
		if entry.Login {
			named = entry.Variable == "" && entry.Server != "" && entry.Origin != ""
		}
		if !entry.whole() || !named ||
			(entry.Value == nil) == (entry.Sealed == nil) || seen[entry.Binding] {
			return nil, fmt.Errorf("%s: entry %d is incomplete, has a refused name, or is there twice", file, i)
		}
		seen[entry.Binding] = true
	}
	return read.Values, nil
}

// Mismatch says why the entries do not fit the store that is set.
func (s Store) Mismatch(entries []Entry) error {
	for _, entry := range entries {
		switch {
		case s.plain && entry.Value == nil:
			return fmt.Errorf("%s holds encrypted values, and the store is the plain file. "+
				"Remove each value with \"beech secret remove\" or \"beech server logout\", and set it again", s.file())
		case !s.plain && entry.Value != nil:
			return fmt.Errorf("%s holds plain values, and the store is the keychain. Remove each value with "+
				"\"beech secret remove\" or \"beech server logout\" and set it again, or set \"secret_store\": \"file\" "+
				"in config.json", s.file())
		}
	}
	return nil
}

// reserved are names that change how a program starts, or that Beech or a client sets.
var reserved = []string{"CLAUDE_", "PLUGIN_", "BEECH_", "LD_", "DYLD_"}

// CheckName refuses a name that no value can be stored for.
func CheckName(name string) error {
	if name == "" || strings.ContainsFunc(name, func(c rune) bool { return c == '=' || unicode.IsControl(c) }) {
		return fmt.Errorf("%q is not a variable name", name)
	}
	if name == "PATH" || name == "HOME" ||
		slices.ContainsFunc(reserved, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
		return fmt.Errorf("no value can be stored for %q: the names PATH, HOME and those that start with %s "+
			"are refused", name, strings.Join(reserved, ", "))
	}
	return nil
}

// Set stores a value, and replaces the one of the same binding. A new key is made only here and by SetLogin.
func (s Store) Set(ctx context.Context, binding Binding, value, expires string) error {
	switch {
	case !binding.Option:
		if err := CheckName(binding.Variable); err != nil {
			return err
		}
	// An option is no variable of an environment, so no name of it is reserved.
	case !pkgformat.ValidOptionKey(binding.Variable):
		return fmt.Errorf("%q is not the key of an option", binding.Variable)
	}
	return s.put(ctx, Entry{Binding: binding, Set: time.Now().UTC().Truncate(time.Second), Expires: expires}, value)
}

// SetLogin stores the login to one server. service is the origin of the login service, which is no secret.
func (s Store) SetLogin(ctx context.Context, binding Binding, service, value string) error {
	binding.Variable, binding.Login = "", true
	// The full time, because a connection is opened again when it changes.
	return s.put(ctx, Entry{Binding: binding, Set: time.Now().UTC(), Service: service}, value)
}

func (s Store) put(ctx context.Context, entry Entry, value string) (err error) {
	unlock, err := s.home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	entries, err := s.Entries()
	if err != nil {
		return err
	}
	if err := s.Mismatch(entries); err != nil {
		return err
	}
	if s.plain {
		entry.Value = &value
	} else {
		key, err := s.readKey(ctx)
		// A new key cannot open what an old one sealed.
		if errors.Is(err, errNoKey) && len(entries) == 0 {
			key, err = s.makeKey(ctx)
		}
		if err != nil {
			return err
		}
		if entry.Sealed, err = seal(key, entry.Binding, value); err != nil {
			return err
		}
	}
	if i := slices.IndexFunc(entries, func(e Entry) bool { return e.Binding == entry.Binding }); i >= 0 {
		entries[i] = entry
	} else {
		entries = append(entries, entry)
	}
	return store.WriteJSON(s.file(), content{version, entries})
}

// Login reads the login to one server. found is false without one, and then the keychain is not touched.
func (s Store) Login(ctx context.Context, of Binding) (entry Entry, value string, found bool, err error) {
	of.Variable, of.Login = "", true
	entries, err := s.Entries()
	if err != nil {
		return Entry{}, "", false, err
	}
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.Binding == of })
	if i < 0 {
		return Entry{}, "", false, nil
	}
	entry = entries[i]
	if err := s.Mismatch(entries[i : i+1]); err != nil {
		return Entry{}, "", false, err
	}
	if s.plain {
		return entry, *entry.Value, true, nil
	}
	key, err := s.readKey(ctx)
	if err != nil {
		return Entry{}, "", false, err
	}
	if value, err = open(key, entry); err != nil {
		return Entry{}, "", false, err
	}
	return entry, value, true, nil
}

// Renew replaces the content of a login that Login gave. It does nothing when a person removed the login or logged in
// again since, so that a refresh never brings a login back.
func (s Store) Renew(ctx context.Context, old Entry, value string) error {
	return s.changeLogin(ctx, old, func(entry *Entry) error {
		// A login that works again has not ended.
		entry.Expires = ""
		if s.plain {
			entry.Value = &value
			return nil
		}
		key, err := s.readKey(ctx)
		if err != nil {
			return err
		}
		entry.Sealed, err = seal(key, old.Binding, value)
		return err
	})
}

// End marks a login that its service refuses, with a date that is over. It does nothing when the login changed since.
func (s Store) End(ctx context.Context, old Entry) error {
	return s.changeLogin(ctx, old, func(entry *Entry) error {
		entry.Expires = time.Now().AddDate(0, 0, -1).Format(time.DateOnly)
		return nil
	})
}

// changeLogin changes the stored entry of a login, if it is still the one that Login gave.
func (s Store) changeLogin(ctx context.Context, old Entry, change func(*Entry) error) (err error) {
	unlock, err := s.home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	entries, err := s.Entries()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.Binding == old.Binding && e.Set.Equal(old.Set) })
	if i < 0 {
		return nil
	}
	if err := change(&entries[i]); err != nil {
		return err
	}
	return store.WriteJSON(s.file(), content{version, entries})
}

// Rename gives values another binding. next has the new binding for each old one that changes. A value is sealed again,
// because its binding is part of the encryption. Nothing changes when a value has a new binding already.
func (s Store) Rename(ctx context.Context, next map[Binding]Binding) (err error) {
	unlock, err := s.home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	entries, err := s.Entries()
	if err != nil {
		return err
	}
	there := map[Binding]bool{}
	for _, entry := range entries {
		there[entry.Binding] = true
	}
	var key []byte
	changed := false
	for i, entry := range entries {
		binding, ok := next[entry.Binding]
		if !ok {
			continue
		}
		if there[binding] {
			return fmt.Errorf("%s has a value %s already", binding.Package, binding.Variable)
		}
		if entry.Sealed != nil {
			if key == nil {
				if key, err = s.readKey(ctx); err != nil {
					return err
				}
			}
			value, err := open(key, entry)
			if err != nil {
				return err
			}
			if entry.Sealed, err = seal(key, binding, value); err != nil {
				return err
			}
		}
		entry.Binding, changed = binding, true
		entries[i], there[binding] = entry, true
	}
	if !changed {
		return nil
	}
	return store.WriteJSON(s.file(), content{version, entries})
}

// Remove deletes each value whose binding fits. It needs no key, so it also works for a wrong store.
func (s Store) Remove(ctx context.Context, fits func(Binding) bool) (err error) {
	unlock, err := s.home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	entries, err := s.Entries()
	if err != nil {
		return err
	}
	count := len(entries)
	entries = slices.DeleteFunc(entries, func(e Entry) bool { return fits(e.Binding) })
	if len(entries) == count {
		return nil
	}
	return store.WriteJSON(s.file(), content{version, entries})
}

// Values are the values by variable for one source, package, server and origin. The variable of "of" is not
// used. Without a stored value the keychain is not touched.
func (s Store) Values(ctx context.Context, of Binding) (map[string]string, error) {
	entries, err := s.Entries()
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e Entry) bool {
		of.Variable = e.Variable
		return e.Binding != of
	})
	if len(entries) == 0 {
		return nil, nil
	}
	if err := s.Mismatch(entries); err != nil {
		return nil, err
	}
	var key []byte
	if !s.plain {
		if key, err = s.readKey(ctx); err != nil {
			return nil, err
		}
	}
	values := map[string]string{}
	for _, entry := range entries {
		if s.plain {
			values[entry.Variable] = *entry.Value
		} else if values[entry.Variable], err = open(key, entry); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// sealer encrypts with AES-256-GCM. The binding is the additional data, so an entry cannot move to another one.
func sealer(key []byte, binding Binding) (cipher.AEAD, []byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("use the key of the stored values: %w", err)
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, nil, fmt.Errorf("use the key of the stored values: %w", err)
	}
	data, err := json.Marshal(binding, json.Deterministic(true))
	if err != nil {
		return nil, nil, fmt.Errorf("encode the binding of %q: %w", binding.Variable, err)
	}
	return gcm, data, nil
}

func seal(key []byte, binding Binding, value string) ([]byte, error) {
	gcm, data, err := sealer(key, binding)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, nil, []byte(value), data), nil
}

func open(key []byte, entry Entry) (string, error) {
	gcm, data, err := sealer(key, entry.Binding)
	if err != nil {
		return "", err
	}
	value, err := gcm.Open(nil, nil, entry.Sealed, data)
	if err != nil {
		what, way := fmt.Sprintf("the stored value of %q", entry.Variable), `Remove it with "beech secret remove", and set it again`
		if entry.Login {
			what, way = fmt.Sprintf("the stored login of the server %q", entry.Server), `Remove it with "beech server logout", and log in again`
		}
		return "", fmt.Errorf("%s cannot be decrypted, because the entry was changed or moved, or the key is another one. "+
			"%s: %w", what, way, err)
	}
	return string(value), nil
}
