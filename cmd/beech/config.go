package main

import (
	"context"
	"encoding/json/v2"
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
	var env, required, programs, explicit, mirrored []string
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
		repeated(flags, "mirror-home", &mirrored)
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
	rule.Name, rule.Home = values[0], mirrorRules(mirrored)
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
	name := values[0]
	var narrow bool
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "role " + name}
		old, exists := settings.Roles[name]
		if exists {
			result.old = old
		}
		switch {
		case args[0] == "set":
			// Without a default role, no role other than "default" means an empty list.
			narrow = name != scope.DefaultRole && len(settings.Roles) == 0
			if settings.Roles == nil {
				settings.Roles = map[string]config.Role{}
			}
			settings.Roles[name], result.new = role, role
		case exists:
			delete(settings.Roles, name)
			if name == scope.DefaultRole {
				result.notes = []string{"Without a default role, a caller with no role gets all that the rules allow."}
			}
		default:
			return result, fmt.Errorf("no role has the name %q: \"beech role list\" shows the names", name)
		}
		return result, nil
	}, func(settings *config.Config) error {
		if !narrow {
			return nil
		}
		err := confirm(ctx, "A caller with no role now gets all that the directory rules allow.\n"+
			"Type yes to give it nothing: this adds a role \"default\" with no entries: ")
		switch {
		case err == nil:
			settings.Roles[scope.DefaultRole] = config.Role{}
		case errors.Is(err, errNotApproved) && ctx.Err() == nil:
			line(os.Stdout, "A caller with no role keeps all that the directory rules allow.")
		default:
			return err
		}
		return nil
	})
}

// apply shows the old and the new form, asks, and writes. also can ask one more question after the yes.
func apply(
	ctx context.Context, edit func(*config.Config) (change, error), also func(*config.Config) error,
) error {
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
	edited, err := edit(&settings)
	if err != nil {
		return err
	}
	if err := settings.Validate(); err != nil {
		return err
	}
	line(os.Stdout, "%s", edited.title)
	for _, side := range []struct {
		label string
		value any
	}{{"old", edited.old}, {"new", edited.new}} {
		text := []byte("(none)")
		if side.value != nil {
			if text, err = json.Marshal(side.value, json.Deterministic(true)); err != nil {
				return fmt.Errorf("encode the %s form: %w", side.label, err)
			}
		}
		line(os.Stdout, "  %s: %s", side.label, text)
	}
	for _, note := range edited.notes {
		line(os.Stdout, "%s", note)
	}
	if err := confirm(ctx, "Type yes to make this change: "); err != nil {
		return err
	}
	if also != nil {
		if err := also(&settings); err != nil {
			return err
		}
	}
	if err := config.Write(ctx, home, before, settings); err != nil {
		return err
	}
	line(os.Stdout, "Changed config.json.")
	return nil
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
		line(out, "%s  %s%s%s%s%s%s%s%s", rule.Name, where, listText("packages", rule.Packages),
			listText("items", rule.Items), listText("off", rule.Off), listText("env", env), listText("required", required),
			listText("sandbox", rule.Sandbox), listText("mirror-home", slices.Sorted(maps.Keys(rule.Home))))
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
