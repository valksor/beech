package manage

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
)

// variableForm is the form of a name that no definition gives.
var variableForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// EmptyValue is what a terminal asks before it stores an empty value.
const EmptyValue = "The value is empty. Type yes to store an empty value: "

// CheckValue refuses what a key such as an arrow adds, and what the file cannot keep. Its error has no part of it.
func CheckValue(value string) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsFunc(value, func(c rune) bool { return c != '\t' && unicode.IsControl(c) }) {
		return "", errors.New("the value has a control character or is not UTF-8: nothing changed")
	}
	return value, nil
}

// basisKey keeps the ID of a preview, which the page gets, from being a test for a guessed value.
var basisKey = []byte(rand.Text())

// entryBasis changes when a stored value changes. The set time alone has only whole seconds.
func entryBasis(entries []secrets.Entry) []string {
	var basis []string
	for _, entry := range entries {
		mac := hmac.New(sha256.New, basisKey)
		mac.Write(entry.Sealed)
		if entry.Value != nil {
			mac.Write([]byte(*entry.Value))
		}
		basis = append(basis, fmt.Sprintf("%q %q %q %q %q %s %x", entry.Source, entry.Package, entry.Server,
			entry.Origin, entry.Variable, entry.Set.Format(time.RFC3339Nano), mac.Sum(nil)))
	}
	return basis
}

// SecretTarget names who gets a stored value. Package is empty for a server that a person added, and Server for the
// programs of the package.
type SecretTarget struct {
	Package  string `json:"package"`
	Server   string `json:"server"`
	Variable string `json:"variable"`
}

// SetSecret shows where a value goes. The answer has the value.
func (m Manager) SetSecret(ctx context.Context, target SecretTarget, expires string) (*Change, error) {
	if err := secrets.CheckName(target.Variable); err != nil {
		return nil, err
	}
	if target.Package == "" && target.Server == "" {
		return nil, errors.New("name a package or a server that you added")
	}
	if expires != "" {
		if _, err := time.Parse(time.DateOnly, expires); err != nil {
			return nil, fmt.Errorf("%q is not a date <YYYY-MM-DD>", expires)
		}
	}
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.secret(target, expires) })
}

func (m Manager) secret(target SecretTarget, expires string) (*Change, error) {
	home := m.Home
	name, server, variable := target.Package, target.Server, target.Variable
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return nil, err
	}
	var found Installed
	binding := secrets.Binding{Server: server, Variable: variable}
	if name != "" {
		if found, err = FindPackage(home, name); err != nil {
			return nil, err
		}
		binding.Source, binding.Package = found.Source, found.Pkg.Name
	}
	var definition servers.Definition
	declared := false
	if server != "" {
		if name == "" {
			definition, err = OwnDefinition(settings, server)
		} else {
			definition, err = DefinitionOf(found, server)
		}
		if err != nil {
			return nil, err
		}
		binding.Origin = definition.Origin()
		declared = slices.Contains(definition.Variables, variable)
		if !declared && !definition.ReadsUndeclared() {
			names := "no variable"
			if len(definition.Variables) > 0 {
				names = strings.Join(definition.Variables, ", ")
			}
			return nil, fmt.Errorf("the definition of the server %q does not name %q. It names %s", server, variable, names)
		}
	}
	if !declared && !variableForm.MatchString(variable) {
		return nil, fmt.Errorf("%q is not a variable name: use letters, digits and '_', and no digit first", variable)
	}

	var lines Lines
	line(&lines, "The value of %s goes to:", variable)
	shownName := server
	if name == "" {
		shownName += " that you added"
	} else {
		line(&lines, "  source: %s", found.Source)
		line(&lines, "  package: %s", found.Key())
	}
	switch {
	case server == "":
		line(&lines, "  each program of this package that \"beech run\" starts")
	case definition.Transport == servers.Stdio:
		words := []string{catalog.ShellWord(definition.Command)}
		for _, argument := range definition.Args {
			words = append(words, catalog.ShellWord(argument))
		}
		line(&lines, "  server: %s, started as: %s", shownName, strings.Join(words, " "))
	default:
		line(&lines, "  server: %s, at %s", shownName, binding.Origin)
		if definition.HeadersHelper != "" {
			line(&lines, "  and its headersHelper: %s", definition.HeadersHelper)
		}
	}
	if server != "" && !declared {
		line(&lines, "note: the definition does not name %s. The server can still read it.", variable)
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool { return e.Binding != binding })

	return &Change{
		Preview: Preview{Lines: lines, Input: InputSecret, Offer: EmptyValue},
		basis:   append(entryBasis(entries), expires, binding.Source, binding.Origin),
		apply: func(ctx context.Context, answer Answer) (Report, error) {
			var done Report
			value, err := CheckValue(answer.Value)
			if err != nil {
				return done, err
			}
			if value == "" && !answer.Yes {
				return done, errors.New("the value is empty: nothing changed")
			}
			if err := secrets.Open(home, settings.SecretStore).Set(ctx, binding, value, expires); err != nil {
				return done, err
			}
			line(&done.Lines, "Stored the value of %s.", variable)
			return done, nil
		},
	}, nil
}

// RemoveSecret removes a stored value. The package need not be installed any more.
func (m Manager) RemoveSecret(ctx context.Context, target SecretTarget) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		home, variable := m.Home, target.Variable
		values := secrets.Open(home, "")
		entries, err := values.Entries()
		if err != nil {
			return nil, err
		}
		// Only a named marketplace is looked up.
		pkg, market, qualified := strings.Cut(target.Package, "@")
		address := ""
		if qualified {
			source, err := home.Source(market)
			if err != nil {
				return nil, err
			}
			address = source.Address
		}
		entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
			return e.Login || e.Option || e.Package != pkg || e.Server != target.Server || e.Variable != variable ||
				(qualified && e.Source != address)
		})
		if len(entries) == 0 {
			return nil, fmt.Errorf("no value of %q is stored for that: \"beech secret list\" shows the values", variable)
		}
		var addresses []string
		for _, entry := range entries {
			if !slices.Contains(addresses, entry.Source) {
				addresses = append(addresses, entry.Source)
			}
		}
		if len(addresses) > 1 {
			return nil, fmt.Errorf("the packages of %s all have such a value. Give <package>@<marketplace>",
				strings.Join(addresses, " and "))
		}
		return m.removingValues(entries, "Type yes to remove the stored value: ", nil,
			fmt.Sprintf("Removed the value of %s.", variable)), nil
	})
}

// removingValues removes the entries, with a note before the question.
func (m Manager) removingValues(entries []secrets.Entry, question string, notes Lines, done string) *Change {
	var lines Lines
	PrintValues(&lines, entries)
	return &Change{
		Preview: Preview{Lines: append(lines, notes...), Question: question},
		basis:   entryBasis(entries),
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			if err := RemoveValues(ctx, m.Home, entries); err != nil {
				return Report{}, err
			}
			return Report{Lines: Lines{done}}, nil
		},
	}
}
