package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// change is one edit of config.json. A nil old or new value means that there is none.
type change struct {
	title    string
	old, new any
	// notes are lines that a person reads before the question.
	notes []string
}

// repeated collects each value of a flag that can be given more than once.
func repeated(flags *flag.FlagSet, name string, into *[]string) {
	flags.Func(name, "", func(value string) error {
		*into = append(*into, value)
		return nil
	})
}

func runRule(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("rule "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var rule config.Rule
	var dir string
	var env, required, programs, explicit []string
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		flags.StringVar(&dir, "dir", "", "")
		flags.BoolVar(&rule.Global, "global", false, "")
		repeated(flags, "package", &rule.Packages)
		repeated(flags, "item", &rule.Items)
		repeated(flags, "off", &rule.Off)
		repeated(flags, "env", &env)
		repeated(flags, "required", &required)
		repeated(flags, "required-program", &programs)
		repeated(flags, "required-explicit", &explicit)
		repeated(flags, "sandbox", &rule.Sandbox)
	case "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listRules(os.Stdout, asJSON)
	}
	rule.Name = values[0]
	if rule.Env, err = pairs("--env", "=", env, nil); err != nil {
		return err
	}
	if dir != "" {
		if rule.Directory, err = filepath.Abs(dir); err != nil {
			return fmt.Errorf("make %s absolute: %w", dir, err)
		}
	}
	var notes []string
	if args[0] == "set" {
		view := installedView()
		if rule.Required, err = requiredHooks(view, required, programs, explicit); err != nil {
			return err
		}
		notes = ruleNotes(view, rule)
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "rule " + rule.Name, notes: notes}
		index := slices.IndexFunc(settings.Rules, func(r config.Rule) bool { return r.Name == rule.Name })
		if index >= 0 {
			result.old = settings.Rules[index]
		}
		switch {
		case args[0] == "set" && index >= 0:
			settings.Rules[index], result.new = rule, rule
		case args[0] == "set":
			settings.Rules, result.new = append(settings.Rules, rule), rule
		case index >= 0:
			settings.Rules = slices.Delete(settings.Rules, index, index+1)
		default:
			return result, fmt.Errorf("no rule has the name %q: \"beech rule list\" shows the names", rule.Name)
		}
		return result, nil
	}, nil)
}

func runRole(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("role "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var role config.Role
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		flags.BoolVar(&role.All, "all", false, "")
		flags.BoolVar(&role.Write, "write", false, "")
		repeated(flags, "package", &role.Packages)
		repeated(flags, "item", &role.Items)
	case "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listRoles(os.Stdout, asJSON)
	}
	return setRole(ctx, args[0] == "set", values[0], role)
}

// setRole makes or removes a role. The first role other than "default" asks what a caller with no role gets.
func setRole(ctx context.Context, set bool, name string, role config.Role) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	var change *manage.Change
	if set {
		change, err = m.SetRole(ctx, name, role)
	} else {
		change, err = m.RemoveRole(ctx, name)
	}
	if err != nil {
		return err
	}
	printLines(os.Stdout, change.Lines)
	if err := confirm(ctx, change.Question); err != nil {
		return err
	}
	var answer manage.Answer
	if change.Offer != "" {
		switch err := confirm(ctx, change.Offer); {
		case err == nil:
			answer.Yes = true
		case errors.Is(err, errNotApproved) && ctx.Err() == nil:
			line(os.Stdout, "A caller with no role keeps all that the directory rules allow.")
		default:
			return err
		}
	}
	return tell(change.Apply(ctx, answer))
}

// apply shows the old and the new form, asks, and writes. also is not used since the roles and own servers moved
// to manage. It stays until the rules, projects and grants move too, so that their files change only once.
func apply(
	ctx context.Context, edit func(*config.Config) (change, error), _ func(*config.Config) error,
) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) {
		return m.Config(ctx, func(settings *config.Config) (manage.Edit, error) {
			edited, err := edit(settings)
			return manage.Edit{Title: edited.title, Old: edited.old, New: edited.new, Notes: edited.notes}, err
		})
	})
}

// current reads config.json for a list. A broken file is an error here and not an old copy.
func current() (config.Config, error) {
	home, err := store.Open()
	if err != nil {
		return config.Config{}, err
	}
	settings, _, err := config.Read(home.Dir())
	return settings, err
}

func listRules(out io.Writer, asJSON bool) error {
	settings, err := current()
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, append([]config.Rule{}, settings.Rules...))
	}
	if len(settings.Rules) == 0 {
		line(out, "There is no rule.")
		return nil
	}
	view := installedView()
	for _, rule := range settings.Rules {
		where := rule.Directory
		if rule.Global {
			where = "everywhere"
		}
		var env []string
		for _, name := range slices.Sorted(maps.Keys(rule.Env)) {
			env = append(env, name+"="+rule.Env[name])
		}
		var required []string
		for _, entry := range rule.Required {
			required = append(required, requiredText(entry))
		}
		line(out, "%s  %s%s%s%s%s%s%s", rule.Name, where, listText("packages", rule.Packages),
			listText("items", rule.Items), listText("off", rule.Off), listText("env", env), listText("required", required),
			listText("sandbox", rule.Sandbox))
		for _, text := range hookLines(view, rule) {
			line(out, "%s", text)
		}
	}
	return nil
}

func listRoles(out io.Writer, asJSON bool) error {
	settings, err := current()
	if err != nil {
		return err
	}
	if asJSON {
		roles := settings.Roles
		if roles == nil {
			roles = map[string]config.Role{}
		}
		return printJSON(out, roles)
	}
	if _, ok := settings.Roles[scope.DefaultRole]; !ok {
		line(out, "default  not defined: a caller with no role gets all that the rules allow")
	}
	for _, name := range slices.Sorted(maps.Keys(settings.Roles)) {
		role := settings.Roles[name]
		access := listText("packages", role.Packages) + listText("items", role.Items)
		switch {
		case role.All:
			access = "  all"
		case access == "":
			access = "  nothing"
		}
		if role.Write {
			access += "  write"
		}
		line(out, "%s%s", name, access)
	}
	return nil
}

func listText(label string, values []string) string {
	if len(values) == 0 {
		return ""
	}
	return "  " + label + ": " + strings.Join(values, ", ")
}
