package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

func runMigrate(args []string) error {
	if len(args) == 0 || args[0] != "preview" {
		return errors.New("use beech migrate preview <claude-code|codex|opencode>")
	}
	flags := flag.NewFlagSet("migrate preview", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	profileDir := flags.String("profile", "", "")
	projectDir := flags.String("project", ".", "")
	asJSON := flags.Bool("json", false, "")
	values, err := parseWant(flags, args[1:], 1)
	if err != nil {
		return err
	}
	if !slices.Contains(config.Clients(), values[0]) {
		return errors.New("choose claude-code, codex, or opencode")
	}
	dir := *profileDir
	if dir == "" {
		dir, err = connect.DefaultDir(values[0])
	}
	if err == nil {
		dir, err = filepath.Abs(dir)
	}
	if err != nil {
		return errors.New("cannot locate the client profile")
	}
	project, err := scope.Locate(*projectDir)
	if err != nil {
		return errors.New("cannot locate the project")
	}
	profile := config.Profile{Client: values[0], Directory: dir}
	result, err := connect.InspectMigration(profile, project.Dir, migrationNames(project.Dir))
	if err != nil {
		return errors.New("cannot inspect the client configuration")
	}
	if *asJSON {
		return printJSON(os.Stdout, result)
	}
	printMigration(result)
	return nil
}

func printMigration(result connect.Migration) {
	for _, file := range result.Files {
		line(os.Stdout, "%s  %s", file.Status, file.Path)
	}
	for _, entry := range result.Entries {
		line(os.Stdout, "%s  %s  %s", entry.Kind, entry.Name, entry.Status)
		if entry.Scope != "" {
			line(os.Stdout, "  Scope %s", entry.Scope)
		}
		if entry.Transport != "" {
			line(os.Stdout, "  Transport %s", entry.Transport)
		}
		if len(entry.Fields) != 0 {
			line(os.Stdout, "  Fields %s", strings.Join(entry.Fields, ", "))
		}
		if len(entry.Unsupported) != 0 {
			line(os.Stdout, "  Review %s", strings.Join(entry.Unsupported, ", "))
		}
		if entry.Collision {
			line(os.Stdout, "  This name already appears in the inventory or in Beech.")
		}
		line(os.Stdout, "  %s", entry.Next)
	}
}

func migrationNames(directory string) map[string]bool {
	result := map[string]bool{"server/beech": true}
	home, err := store.Open()
	if err != nil {
		return result
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return result
	}
	for name := range settings.OwnServers {
		result["server/"+name] = true
	}
	sources, names, err := home.Installed()
	if err != nil {
		return result
	}
	for name := range names {
		result["server/"+name] = true
	}
	view := catalog.ResolveFiles(catalog.Caller{Dir: directory, Role: scope.DefaultRole},
		catalog.Files{Home: home, Config: settings, Sources: sources, Names: names})
	for _, item := range view.Items {
		if item.Info.Kind == "skill" {
			result["skill/"+item.Info.Name] = true
		}
	}
	return result
}
