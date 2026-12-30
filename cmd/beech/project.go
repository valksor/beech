package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
)

const hooksOff = "off"

func runProject(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	switch args[0] {
	case "lock", "check", "preview", "apply":
		return runProjectSetup(ctx, args[0], args[1:])
	}
	flags := flag.NewFlagSet("project "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var choice projectChoice
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		choice.register(flags)
	case "approve", "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		return listProjects(os.Stdout, asJSON)
	case "remove":
		return removeProject(ctx, values[0])
	}
	if err := requireTerminal(); err != nil {
		return err
	}
	directory, err := manage.ProjectDirectory(values[0])
	if err != nil {
		return err
	}
	if args[0] == "approve" {
		return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.ApproveProject(ctx, directory) })
	}
	switch choice.Hooks {
	case hooksOff:
		if flags.NFlag() > 1 {
			return errors.New("--hooks off removes the entry, so it takes no other flag")
		}
		return removeProject(ctx, directory)
	case config.HooksOn, config.HooksPinned:
		choice.Home = choice.mirror.home
		return decide(ctx, func(m manage.Manager) (*manage.Change, error) {
			return m.SetProject(ctx, directory, choice.ProjectChoice)
		})
	}
	return fmt.Errorf("give --hooks %s, %s or %s", config.HooksOn, hooksOff, config.HooksPinned)
}

func removeProject(ctx context.Context, name string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RemoveProject(ctx, name) })
}

func listProjects(out io.Writer, asJSON bool) error {
	settings, err := current()
	if err != nil {
		return err
	}
	list := []shownProject{}
	for _, p := range settings.Projects {
		list = append(list, manage.ShownProjectOf(p))
	}
	if asJSON {
		return printJSON(out, list)
	}
	if len(list) == 0 {
		line(out, "There is no project whose hooks Beech runs.")
	}
	for _, p := range list {
		text := p.Directory + "  hooks: " + p.Hooks
		if p.Hooks == config.HooksPinned {
			text += fmt.Sprintf(" (%d approved)", p.Approved)
		}
		line(out, "%s", text)
	}
	return nil
}
