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

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

func runOption(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("option "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var asJSON bool
	want := 2
	switch args[0] {
	case "set", "remove":
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	switch args[0] {
	case "set":
		return setOption(ctx, values[0], values[1])
	case "remove":
		return removeOption(ctx, values[0], values[1])
	}
	return listOptions(os.Stdout, asJSON)
}

func optionBinding(source, pkg, key string) secrets.Binding {
	return secrets.Binding{Source: source, Package: pkg, Variable: key, Option: true}
}

func declaredOption(found installedPackage, key string) (pkgformat.Option, error) {
	var keys []string
	for _, option := range pkgformat.Options(found.pkg) {
		if option.Key == key {
			if option.Broken != "" {
				return option, fmt.Errorf("the option %s of %s cannot be set: %s", key, found.key(), option.Broken)
			}
			return option, nil
		}
		keys = append(keys, option.Key)
	}
	has := "none"
	if len(keys) > 0 {
		has = strings.Join(keys, ", ")
	}
	return pkgformat.Option{}, fmt.Errorf("%s has no option %q. Its options: %s", found.key(), key, has)
}

// setOption shows what asks for the value, and then reads it. A sensitive value goes to the credential store.
func setOption(ctx context.Context, name, key string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	found, err := findPackage(home, name)
	if err != nil {
		return err
	}
	option, err := declaredOption(found, key)
	if err != nil {
		return err
	}
	line(os.Stdout, "The option %s of %s, source %s", key, found.key(), found.source)
	for _, text := range []string{option.Title, option.Description} {
		if text != "" {
			line(os.Stdout, "  %s", text)
		}
	}
	read := func() (string, error) {
		value, err := ask(ctx, "Value: ")
		if err != nil {
			return "", err
		}
		return checkedLine(value)
	}
	if option.Sensitive {
		line(os.Stdout, "  The servers, hooks and programs of this package get the value, and no text does.")
		read = func() (string, error) { return readHidden(ctx, "Value (the input is hidden): ") }
	} else {
		line(os.Stdout, "  The texts, servers, hooks and programs of this package get the value.")
	}
	value, err := read()
	if err != nil {
		return err
	}
	if err := option.Check(value); err != nil {
		return err
	}
	// The other place of a value is emptied, for an option that changed from or to sensitive.
	values := secrets.Open(home, settings.SecretStore)
	binding := optionBinding(found.source, found.pkg.Name, key)
	plain := &value
	if option.Sensitive {
		if err := values.Set(ctx, binding, value, ""); err != nil {
			return err
		}
		plain = nil
	} else if err := values.Remove(ctx, func(b secrets.Binding) bool { return b == binding }); err != nil {
		return err
	}
	if plain != nil || settings.OptionsOf(found.key(), found.source) != nil {
		if err := config.Write(ctx, home, before, settings.WithOption(found.key(), found.source, key, plain)); err != nil {
			return err
		}
	}
	line(os.Stdout, "Set the option %s.", key)
	return nil
}

// removeOption also removes a value that the package does not ask for any more.
func removeOption(ctx context.Context, name, key string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	stored := secrets.Open(home, "")
	entries, err := stored.Entries()
	if err != nil {
		return err
	}
	pkg, market, qualified := strings.Cut(name, "@")
	address := ""
	if qualified {
		source, err := home.Source(market)
		if err != nil {
			return err
		}
		address = source.Address
	}
	var plain []string
	sources := map[string]bool{}
	for _, text := range slices.Sorted(maps.Keys(settings.Options)) {
		ref, err := config.ParseRef(text)
		if err != nil || ref.Package != pkg || qualified && ref.Marketplace != market {
			continue
		}
		if _, ok := settings.Options[text].Values[key]; ok {
			plain = append(plain, text)
			sources[settings.Options[text].Source] = true
		}
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return !e.Option || e.Package != pkg || e.Variable != key || qualified && e.Source != address
	})
	for _, entry := range entries {
		sources[entry.Source] = true
	}
	switch {
	case len(sources) == 0:
		return fmt.Errorf("no value of the option %q is stored for that: \"beech option list\" shows the values", key)
	case len(sources) > 1:
		return fmt.Errorf("the packages of %s all have such a value. Give <package>@<marketplace>",
			strings.Join(slices.Sorted(maps.Keys(sources)), " and "))
	}
	line(os.Stdout, "The option %s of %s, source %s", key, name, slices.Collect(maps.Keys(sources))[0])
	if err := confirm(ctx, "Type yes to remove the stored value: "); err != nil {
		return err
	}
	if len(plain) > 0 {
		next := settings
		for _, text := range plain {
			next = next.WithOption(text, next.Options[text].Source, key, nil)
		}
		if err := config.Write(ctx, home, before, next); err != nil {
			return err
		}
	}
	if err := removeValues(ctx, home, entries); err != nil {
		return err
	}
	line(os.Stdout, "Removed the value of the option %s.", key)
	return nil
}

type listedOption struct {
	Package string `json:"package"`
	Source  string `json:"source"`
	Key     string `json:"key"`
	// State is "set", "default", "missing", "not set" or "not used".
	State     string `json:"state"`
	Type      string `json:"type,omitempty"`
	Title     string `json:"title,omitempty"`
	Required  bool   `json:"required"`
	Sensitive bool   `json:"sensitive"`
	// Value is that of an option that is not sensitive.
	Value string `json:"value,omitempty"`
}

type optionList struct {
	Options  []listedOption `json:"options"`
	Problems []string       `json:"problems"`
}

// listOptions needs no terminal, because it shows no sensitive value.
func listOptions(out io.Writer, asJSON bool) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	list := optionList{Options: []listedOption{}, Problems: []string{}}
	settings, err := config.Load(home.Dir())
	if err != nil {
		list.Problems = append(list.Problems, err.Error())
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return err
	}
	packages, problems := installedIn(home)
	for _, err := range problems {
		list.Problems = append(list.Problems, err.Error())
	}
	list.Options = append(list.Options, optionsOf(packages, settings, entries)...)
	if asJSON {
		return printJSON(out, list)
	}
	for _, problem := range list.Problems {
		line(out, "problem: %s", problem)
	}
	if len(list.Options) == 0 {
		line(out, "No installed package has an option.")
	}
	for _, option := range list.Options {
		text := fmt.Sprintf("%s %s: %s", option.Package, option.Key, option.State)
		if option.Value != "" {
			text += ", value " + option.Value
		}
		if option.Sensitive {
			text += " (sensitive)"
		}
		if option.State == "missing" {
			text += ": run: beech option set " + option.Package + " " + option.Key
		}
		line(out, "%s", text)
	}
	return nil
}

// optionsOf lists the declared options of the packages, and then the stored values that no package asks for.
func optionsOf(packages []installedPackage, settings config.Config, entries []secrets.Entry) []listedOption {
	var result []listedOption
	asked := map[secrets.Binding]bool{}
	plain := map[[2]string]bool{} // by package and key
	for _, found := range packages {
		values := settings.OptionsOf(found.key(), found.source)
		for _, option := range pkgformat.Options(found.pkg) {
			listed := listedOption{
				Package: found.key(), Source: found.source, Key: option.Key, Type: option.Type, Title: option.Title,
				Required: option.Required, Sensitive: option.Sensitive, State: "not set",
			}
			value, stored := values[option.Key]
			if option.Sensitive {
				binding := optionBinding(found.source, found.pkg.Name, option.Key)
				stored = slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Binding == binding })
				asked[binding] = true
			} else {
				plain[[2]string{found.key(), option.Key}] = true
			}
			switch {
			case stored:
				listed.State = "set"
			case option.HasDefault:
				listed.State, value = "default", option.Default
			case option.Required:
				listed.State = "missing"
			}
			if !option.Sensitive {
				listed.Value = value
			}
			result = append(result, listed)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(settings.Options)) {
		stored := settings.Options[key]
		for _, option := range slices.Sorted(maps.Keys(stored.Values)) {
			current := slices.ContainsFunc(packages, func(p installedPackage) bool {
				return p.key() == key && p.source == stored.Source
			})
			if !current || !plain[[2]string{key, option}] {
				result = append(result, listedOption{Package: key, Source: stored.Source, Key: option, State: "not used"})
			}
		}
	}
	for _, entry := range entries {
		if entry.Option && !asked[entry.Binding] {
			result = append(result, listedOption{
				Package: entry.Package, Source: entry.Source, Key: entry.Variable, State: "not used", Sensitive: true,
			})
		}
	}
	return result
}

// optionLine is one readable line of a declared option.
func optionLine(component pkgformat.Component) string {
	option := pkgformat.Options(pkgformat.Package{Components: []pkgformat.Component{component}})[0]
	marks := []string{option.Type}
	if option.Required {
		marks = append(marks, "required")
	}
	if option.Sensitive {
		marks = append(marks, "sensitive")
	}
	if option.HasDefault {
		marks = append(marks, "default "+option.Default)
	}
	text := fmt.Sprintf("option %s (%s)", option.Key, strings.Join(marks, ", "))
	for _, part := range []string{option.Title, option.Description} {
		if part != "" {
			text += ": " + part
		}
	}
	if option.Broken != "" {
		return "not supported: " + text + " (" + option.Broken + ")"
	}
	return text
}
