package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

const serverKind = "mcp-server"

// variableForm is the form of a name that no definition gives.
var variableForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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
		var found bool
		if name, server, found = strings.Cut(name, ":"); !found || server == "" {
			return fmt.Errorf("%q is not <package>:<server>: for the programs of a package, give --scripts", values[0])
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

type installedPackage struct {
	market, source string
	pkg            pkgformat.Package
}

func (p installedPackage) key() string { return p.pkg.Name + "@" + p.market }

// installedIn lists the packages of each added marketplace that can be read.
func installedIn(home store.Store) ([]installedPackage, []error) {
	sources, err := home.Sources()
	if err != nil {
		return nil, []error{err}
	}
	var result []installedPackage
	var problems []error
	for _, market := range slices.Sorted(maps.Keys(sources)) {
		snapshot, err := home.Snapshot(market, sources[market])
		if err != nil {
			problems = append(problems, err)
			continue
		}
		result = append(result, packagesOf(market, sources[market], snapshot)...)
	}
	return result, problems
}

// packagesOf are the packages of one marketplace that are available.
func packagesOf(market string, source store.Source, snapshot store.Snapshot) []installedPackage {
	var result []installedPackage
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Unavailable == "" {
			result = append(result, installedPackage{market, source.Address, pkg})
		}
	}
	return result
}

// findPackage returns the one installed package that "<package>" or "<package>@<marketplace>" names.
func findPackage(home store.Store, name string) (installedPackage, error) {
	packages, problems := installedIn(home)
	packages = slices.DeleteFunc(packages, func(p installedPackage) bool { return name != p.pkg.Name && name != p.key() })
	switch len(packages) {
	case 1:
		return packages[0], nil
	case 0:
		return installedPackage{}, errors.Join(append(problems, fmt.Errorf("no package %q is installed", name))...)
	}
	var keys []string
	for _, p := range packages {
		keys = append(keys, p.key())
	}
	return installedPackage{}, fmt.Errorf("%q fits more than one package: %s. Give the full name", name, strings.Join(keys, ", "))
}

func definitionOf(found installedPackage, server string) (servers.Definition, error) {
	var names []string
	for _, component := range found.pkg.Components {
		if component.Kind != serverKind {
			continue
		}
		if component.Name == server {
			return servers.Read(component, found.pkg.Layout)
		}
		names = append(names, component.Name)
	}
	has := "none"
	if len(names) > 0 {
		has = strings.Join(names, ", ")
	}
	return servers.Definition{}, fmt.Errorf("%s has no MCP server %q. Its servers: %s", found.key(), server, has)
}

// setSecret shows where the value goes, and then reads it. server is empty for the programs of the package.
func setSecret(ctx context.Context, name, server, variable, expires string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	if err := secrets.CheckName(variable); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	found, err := findPackage(home, name)
	if err != nil {
		return err
	}
	binding := secrets.Binding{Source: found.source, Package: found.pkg.Name, Server: server, Variable: variable}
	var definition servers.Definition
	declared := false
	if server != "" {
		if definition, err = definitionOf(found, server); err != nil {
			return err
		}
		binding.Origin = definition.Origin()
		declared = slices.Contains(definition.Variables, variable)
		if !declared && !definition.ReadsUndeclared() {
			names := "no variable"
			if len(definition.Variables) > 0 {
				names = strings.Join(definition.Variables, ", ")
			}
			return fmt.Errorf("the definition of the server %q does not name %q. It names %s", server, variable, names)
		}
	}
	if !declared && !variableForm.MatchString(variable) {
		return fmt.Errorf("%q is not a variable name: use letters, digits and '_', and no digit first", variable)
	}

	line(os.Stdout, "The value of %s goes to:", variable)
	line(os.Stdout, "  source: %s", found.source)
	line(os.Stdout, "  package: %s", found.key())
	switch {
	case server == "":
		line(os.Stdout, "  each program of this package that \"beech run\" starts")
	case definition.Transport == servers.Stdio:
		words := []string{catalog.ShellWord(definition.Command)}
		for _, argument := range definition.Args {
			words = append(words, catalog.ShellWord(argument))
		}
		line(os.Stdout, "  server: %s, started as: %s", server, strings.Join(words, " "))
	default:
		line(os.Stdout, "  server: %s, at %s", server, binding.Origin)
		if definition.HeadersHelper != "" {
			line(os.Stdout, "  and its headersHelper: %s", definition.HeadersHelper)
		}
	}
	if server != "" && !declared {
		line(os.Stdout, "note: the definition does not name %s. The server can still read it.", variable)
	}

	value, err := readHidden(ctx, "Value (the input is hidden): ")
	if err != nil {
		return err
	}
	if value == "" {
		if err := confirm(ctx, "The value is empty. Type yes to store an empty value: "); err != nil {
			return err
		}
	}
	if err := secrets.Open(home, settings.SecretStore).Set(ctx, binding, value, expires); err != nil {
		return err
	}
	line(os.Stdout, "Stored the value of %s.", variable)
	return nil
}

func removeSecret(ctx context.Context, name, server, variable string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	values := secrets.Open(home, "")
	entries, err := values.Entries()
	if err != nil {
		return err
	}
	// The package need not be installed any more, so only a named marketplace is looked up.
	pkg, market, qualified := strings.Cut(name, "@")
	address := ""
	if qualified {
		source, err := home.Source(market)
		if err != nil {
			return err
		}
		address = source.Address
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return e.Package != pkg || e.Server != server || e.Variable != variable || (qualified && e.Source != address)
	})
	if len(entries) == 0 {
		return fmt.Errorf("no value of %q is stored for that: \"beech secret list\" shows the values", variable)
	}
	var addresses []string
	for _, entry := range entries {
		if !slices.Contains(addresses, entry.Source) {
			addresses = append(addresses, entry.Source)
		}
	}
	if len(addresses) > 1 {
		return fmt.Errorf("the packages of %s all have such a value. Give <package>@<marketplace>",
			strings.Join(addresses, " and "))
	}
	printValues(os.Stdout, entries)
	if err := confirm(ctx, "Type yes to remove the stored value: "); err != nil {
		return err
	}
	if err := removeValues(ctx, home, entries); err != nil {
		return err
	}
	line(os.Stdout, "Removed the value of %s.", variable)
	return nil
}

func printValues(out io.Writer, entries []secrets.Entry) {
	for _, entry := range entries {
		line(out, "  stored value %s for %s, source %s", entry.Variable, holder(entry.Package, entry.Binding), entry.Source)
	}
}

// holder names the part of a package that gets a value.
func holder(pkg string, binding secrets.Binding) string {
	switch {
	case binding.Server == "":
		return pkg + ", scripts"
	case binding.Origin == "":
		return pkg + ", server " + binding.Server
	}
	return pkg + ", server " + binding.Server + " at " + binding.Origin
}

// goneValues are the stored values that go with a marketplace, or with its package pkg. A value stays when another
// added marketplace with the same address has its package.
func goneValues(home store.Store, sources map[string]store.Source, market, pkg string) ([]secrets.Entry, error) {
	source, added := sources[market]
	entries, err := secrets.Open(home, "").Entries()
	if err != nil || !added {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return e.Source != source.Address || (pkg != "" && e.Package != pkg)
	})
	for other, shared := range sources {
		if len(entries) == 0 || other == market || shared.Address != source.Address {
			continue
		}
		snapshot, err := home.Snapshot(other, shared)
		if err != nil {
			return nil, fmt.Errorf("the marketplace %s has the same address, and it cannot be read: %w", other, err)
		}
		entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
			return slices.ContainsFunc(snapshot.Marketplace.Packages, func(p pkgformat.Package) bool {
				return p.Name == e.Package
			})
		})
	}
	return entries, nil
}

func removeValues(ctx context.Context, home store.Store, entries []secrets.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return secrets.Open(home, "").Remove(ctx, func(b secrets.Binding) bool {
		return slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Binding == b })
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

type missingValue struct {
	Package  string `json:"package"`
	Server   string `json:"server"`
	Variable string `json:"variable"`
	// Command sets the value. It is empty for a name that is refused.
	Command string `json:"command,omitempty"`
}

type secretList struct {
	// Store is "keychain" or "file".
	Store    string         `json:"store"`
	Values   []listedValue  `json:"values"`
	Missing  []missingValue `json:"missing"`
	Problems []string       `json:"problems"`
}

// listSecrets needs no terminal, because it shows no value.
func listSecrets(out io.Writer, asJSON bool) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	list := secretList{Store: "keychain", Values: []listedValue{}, Missing: []missingValue{}, Problems: []string{}}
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
		return err
	}
	problem(values.Mismatch(entries))
	packages, problems := installedIn(home)
	for _, err := range problems {
		problem(err)
	}
	sources, err := home.Sources()
	problem(err)
	for _, entry := range entries {
		listed := listedValue{
			Binding: entry.Binding, Marketplaces: []string{}, Set: entry.Set, Expires: entry.Expires,
			Expired: entry.Expired(), Used: used(packages, entry.Binding),
		}
		for _, market := range slices.Sorted(maps.Keys(sources)) {
			if sources[market].Address == entry.Source {
				listed.Marketplaces = append(listed.Marketplaces, market)
			}
		}
		list.Values = append(list.Values, listed)
	}
	missing, problems := missingValues(packages, entries)
	list.Missing = append(list.Missing, missing...)
	for _, err := range problems {
		problem(err)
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
		text := fmt.Sprintf("  %s for %s, source %s", value.Variable, holder(value.Package, value.Binding), value.Source)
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
	printMissingValues(out, list.Missing)
}

func printMissingValues(out io.Writer, missing []missingValue) {
	if len(missing) == 0 {
		return
	}
	line(out, "missing:")
	for _, value := range missing {
		how := value.Command
		if how == "" {
			how = "Beech does not fill this name, and no value can be stored for it"
		}
		line(out, "  %s for %s, server %s: %s", value.Variable, value.Package, value.Server, how)
	}
}

// used reports whether an active package still gets the value of the binding.
func used(packages []installedPackage, binding secrets.Binding) bool {
	return slices.ContainsFunc(packages, func(p installedPackage) bool {
		if p.source != binding.Source || p.pkg.Name != binding.Package {
			return false
		}
		if binding.Server == "" {
			return true
		}
		definition, err := definitionOf(p, binding.Server)
		// reason: a server that cannot be read gets nothing, and the list of problems says why
		return err == nil && definition.Origin() == binding.Origin &&
			(definition.ReadsUndeclared() || slices.Contains(definition.Variables, binding.Variable))
	})
}

// missingValues are the values that the servers of the packages need and that are not stored.
func missingValues(packages []installedPackage, entries []secrets.Entry) (missing []missingValue, problems []error) {
	stored := map[secrets.Binding]bool{}
	for _, entry := range entries {
		stored[entry.Binding] = true
	}
	for _, p := range packages {
		for _, component := range p.pkg.Components {
			if component.Kind != serverKind {
				continue
			}
			definition, err := servers.Read(component, p.pkg.Layout)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", p.key(), err))
				continue
			}
			binding := secrets.Binding{
				Source: p.source, Package: p.pkg.Name, Server: component.Name, Origin: definition.Origin(),
			}
			for _, name := range definition.Missing(func(name string) bool {
				binding.Variable = name
				return stored[binding]
			}) {
				value := missingValue{Package: p.key(), Server: component.Name, Variable: name}
				if secrets.CheckName(name) == nil {
					value.Command = "beech secret set " + catalog.ShellWord(p.key()+":"+component.Name) + " " +
						catalog.ShellWord(name)
				}
				missing = append(missing, value)
			}
		}
	}
	return missing, problems
}

// printMissing ends the change of a marketplace with what its servers still need.
func printMissing(out io.Writer, home store.Store, market string) {
	source, err := home.Source(market)
	var snapshot store.Snapshot
	var entries []secrets.Entry
	if err == nil {
		snapshot, err = home.Snapshot(market, source)
	}
	if err == nil {
		entries, err = secrets.Open(home, "").Entries()
	}
	// The change is made, so this is only a report.
	if err != nil {
		line(out, "problem: the missing values cannot be listed: %v", err)
		return
	}
	missing, problems := missingValues(packagesOf(market, source, snapshot), entries)
	for _, err := range problems {
		line(out, "problem: %v", err)
	}
	printMissingValues(out, missing)
}
