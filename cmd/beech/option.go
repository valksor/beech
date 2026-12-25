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

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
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

// setOption shows what asks for the value, and then reads it.
func setOption(ctx context.Context, name, key string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	change, err := m.SetOption(ctx, name, key)
	if err != nil {
		return err
	}
	printLines(os.Stdout, change.Lines)
	var value string
	if change.Input == manage.InputSecret {
		value, err = readHidden(ctx, "Value (the input is hidden): ")
	} else if value, err = ask(ctx, "Value: "); err == nil {
		value, err = manage.CheckValue(value)
	}
	if err != nil {
		return err
	}
	return tell(change.Apply(ctx, manage.Answer{Value: value}))
}

func removeOption(ctx context.Context, name, key string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RemoveOption(ctx, name, key) })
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

// readOptions is all that "option list" says. It has no sensitive value.
func readOptions(home store.Store) (optionList, error) {
	list := optionList{Options: []listedOption{}, Problems: []string{}}
	settings, err := config.Load(home.Dir())
	if err != nil {
		list.Problems = append(list.Problems, err.Error())
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return list, err
	}
	packages, problems := installedIn(home)
	for _, err := range problems {
		list.Problems = append(list.Problems, err.Error())
	}
	list.Options = append(list.Options, optionsOf(packages, settings, entries)...)
	return list, nil
}

// listOptions needs no terminal, because it shows no sensitive value.
func listOptions(out io.Writer, asJSON bool) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	list, err := readOptions(home)
	if err != nil {
		return err
	}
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
		values := settings.OptionsOf(found.Key(), found.Source)
		for _, option := range pkgformat.Options(found.Pkg) {
			listed := listedOption{
				Package: found.Key(), Source: found.Source, Key: option.Key, Type: option.Type, Title: option.Title,
				Required: option.Required, Sensitive: option.Sensitive, State: "not set",
			}
			value, stored := values[option.Key]
			if option.Sensitive {
				binding := optionBinding(found.Source, found.Pkg.Name, option.Key)
				stored = slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Binding == binding })
				asked[binding] = true
			} else {
				plain[[2]string{found.Key(), option.Key}] = true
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
				return p.Key() == key && p.Source == stored.Source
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
