package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

func runSecret(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("secret "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var scripts, asJSON bool
	var expires *string
	want := 2
	switch args[0] {
	case "set":
		flags.BoolVar(&scripts, "scripts", false, "")
		flags.Func("expires", "", func(value string) error {
			expires = &value
			return nil
		})
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "remove":
		flags.BoolVar(&scripts, "scripts", false, "")
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listSecrets(os.Stdout, asJSON)
	}
	name, server := values[0], ""
	if !scripts {
		if name, server, err = serverTarget(values[0]); err != nil {
			return err
		}
	}
	if args[0] == "remove" {
		return removeSecret(ctx, name, server, values[1])
	}
	date := ""
	if expires != nil {
		if _, err := time.Parse(time.DateOnly, *expires); err != nil {
			return fmt.Errorf("--expires %q is not a date <YYYY-MM-DD>", *expires)
		}
		date = *expires
	}
	return setSecret(ctx, name, server, values[1], date)
}

// serverTarget reads "<package>:<server>", or the name of a server that a person added, whose package is empty.
func serverTarget(given string) (pkg, server string, err error) {
	pkg, server, found := strings.Cut(given, ":")
	if found && pkg != "" && server != "" {
		return pkg, server, nil
	}
	refused := fmt.Errorf("%q is not <package>:<server> or the name of a server that you added: for the programs of a "+
		"package, give --scripts", given)
	if found {
		return "", "", refused
	}
	home, err := store.Open()
	if err != nil {
		return "", "", err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return "", "", err
	}
	if _, ok := settings.OwnServers[given]; ok {
		return "", given, nil
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return "", "", err
	}
	if slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Own() && e.Server == given }) {
		return "", given, nil
	}
	return "", "", refused
}

func setSecret(ctx context.Context, name, server, variable, expires string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	target := manage.SecretTarget{Package: name, Server: server, Variable: variable}
	change, err := m.SetSecret(ctx, target, expires)
	if err != nil {
		return err
	}
	printLines(os.Stdout, change.Lines)
	var answer manage.Answer
	if answer.Value, err = readHidden(ctx, "Value (the input is hidden): "); err != nil {
		return err
	}
	if answer.Value == "" {
		if err := confirm(ctx, change.Offer); err != nil {
			return err
		}
		answer.Yes = true
	}
	return tell(change.Apply(ctx, answer))
}

func removeSecret(ctx context.Context, name, server, variable string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) {
		return m.RemoveSecret(ctx, manage.SecretTarget{Package: name, Server: server, Variable: variable})
	})
}

type listedValue struct {
	secrets.Binding
	// Marketplaces are the added ones that have the source.
	Marketplaces []string  `json:"marketplaces"`
	Set          time.Time `json:"set"`
	Expires      string    `json:"expires,omitempty"`
	Expired      bool      `json:"expired"`
	// Used means that the active version still gets the value.
	Used bool `json:"used"`
}

type listedLogin struct {
	secrets.Binding
	Marketplaces []string `json:"marketplaces"`
	// Service is the origin of the login service.
	Service string    `json:"service"`
	Set     time.Time `json:"set"`
	Used    bool      `json:"used"`
}

type secretList struct {
	// Store is "keychain" or "file".
	Store    string         `json:"store"`
	Values   []listedValue  `json:"values"`
	Logins   []listedLogin  `json:"logins"`
	Missing  []missingValue `json:"missing"`
	Problems []string       `json:"problems"`
}

func (l *secretList) add(entry secrets.Entry, markets []string, used bool) {
	if entry.Login {
		l.Logins = append(l.Logins, listedLogin{
			Binding: entry.Binding, Marketplaces: markets, Service: entry.Service,
			Set: entry.Set.Truncate(time.Second), Used: used,
		})
		return
	}
	l.Values = append(l.Values, listedValue{
		Binding: entry.Binding, Marketplaces: markets, Set: entry.Set, Expires: entry.Expires,
		Expired: entry.Expired(), Used: used,
	})
}

// readSecrets is all that "secret list" says. It has no value.
func readSecrets(home store.Store, caller catalog.Caller) (secretList, error) {
	list := secretList{
		Store: "keychain", Values: []listedValue{}, Logins: []listedLogin{}, Missing: []missingValue{}, Problems: []string{},
	}
	problem := func(err error) {
		if err != nil {
			list.Problems = append(list.Problems, err.Error())
		}
	}
	settings, err := config.Load(home.Dir())
	problem(err)
	values := secrets.Open(home, settings.SecretStore)
	if values.Plain() {
		list.Store = "file"
	}
	entries, err := values.Entries()
	if err != nil {
		return list, err
	}
	problem(values.Mismatch(entries))
	packages, problems := installedIn(home)
	for _, err := range problems {
		problem(err)
	}
	view := catalog.Resolve(caller)
	sources, err := home.Sources()
	problem(err)
	for _, entry := range entries {
		markets := []string{}
		for _, market := range slices.Sorted(maps.Keys(sources)) {
			if sources[market].Address == entry.Source {
				markets = append(markets, market)
			}
		}
		list.add(entry, markets, used(packages, settings, entry.Binding))
	}
	missing, problems := missingValues(packages, entries, view)
	added, broken := addedMissing(view, entries)
	list.Missing = append(append(list.Missing, missing...), added...)
	for _, err := range append(problems, broken...) {
		problem(err)
	}
	return list, nil
}

// listSecrets needs no terminal, because it shows no value.
func listSecrets(out io.Writer, asJSON bool) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	list, err := readSecrets(home, callerFrom(nil))
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, list)
	}
	printSecrets(out, list)
	return nil
}

func printSecrets(out io.Writer, list secretList) {
	if list.Store == "file" {
		line(out, "store: the values are plain in credentials.json")
	} else {
		line(out, "store: the values are encrypted in credentials.json, with a key in the login keychain")
	}
	for _, problem := range list.Problems {
		line(out, "problem: %s", problem)
	}
	if len(list.Values) == 0 {
		line(out, "No value is stored.")
	} else {
		line(out, "stored:")
	}
	for _, value := range list.Values {
		text := fmt.Sprintf("  %s for %s%s", value.Variable, holder(value.Package, value.Binding), sourceText(value.Binding))
		text += ": set " + value.Set.Format(time.DateOnly)
		if value.Expires != "" {
			text += ", expires " + value.Expires
		}
		if value.Expired {
			text += " (expired)"
		}
		if !value.Used {
			text += ", not used by the active version"
		}
		line(out, "%s", text)
	}
	if len(list.Logins) > 0 {
		line(out, "logins:")
	}
	for _, found := range list.Logins {
		text := fmt.Sprintf("  %s%s: at %s, made %s", holder(found.Package, found.Binding), sourceText(found.Binding),
			found.Service, found.Set.Format(time.DateOnly))
		if !found.Used {
			text += ", not used by the active version"
		}
		line(out, "%s", text)
	}
	printMissingValues(out, list.Missing)
}

// used reports whether an active package or a server that a person added still gets the value of the binding.
func used(packages []installedPackage, settings config.Config, binding secrets.Binding) bool {
	if binding.Option {
		return slices.ContainsFunc(packages, func(p installedPackage) bool {
			return p.Source == binding.Source && p.Pkg.Name == binding.Package &&
				slices.ContainsFunc(pkgformat.Options(p.Pkg), func(o pkgformat.Option) bool {
					return o.Sensitive && o.Key == binding.Variable
				})
		})
	}
	reads := func(definition servers.Definition, err error) bool {
		// reason: a server that cannot be read gets nothing, and the list of problems says why
		if err != nil || definition.Origin() != binding.Origin {
			return false
		}
		if binding.Login {
			return definition.Transport == servers.HTTP && !definition.DeclaresAuthorization()
		}
		return definition.ReadsUndeclared() || slices.Contains(definition.Variables, binding.Variable)
	}
	if binding.Own() {
		return reads(ownDefinition(settings, binding.Server))
	}
	return slices.ContainsFunc(packages, func(p installedPackage) bool {
		if p.Source != binding.Source || p.Pkg.Name != binding.Package {
			return false
		}
		if binding.Server == "" {
			return true
		}
		return reads(definitionOf(p, binding.Server))
	})
}
