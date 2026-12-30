package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/projectlock"
	"github.com/valksor/beech/internal/store"
)

func runProjectSetup(ctx context.Context, action string, args []string) error {
	flags := flag.NewFlagSet("project "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("file", "beech.lock.json", "")
	var maps []string
	var jsonPreview bool
	if action == "preview" || action == "apply" {
		repeated(flags, "map", &maps)
	}
	if action == "preview" {
		flags.BoolVar(&jsonPreview, "json", false, "")
	}
	positions, err := parse(flags, args)
	if err != nil {
		return err
	}
	dir := "."
	switch len(positions) {
	case 0:
	case 1:
		dir = positions[0]
	default:
		return errors.New("select at most one project directory")
	}
	root, err := projectlock.Root(dir)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(*file) {
		*file = filepath.Join(root, *file)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	current, err := projectlock.Read(home)
	if err != nil {
		return err
	}
	if action == "lock" {
		return writeProjectLock(current, root, *file)
	}
	fileLock, err := readProjectLock(*file)
	if err != nil {
		return err
	}
	if action == "check" {
		if err := projectlock.Check(current, root, fileLock); err != nil {
			return err
		}
		line(os.Stdout, "The project matches the frozen lock.")
		return nil
	}
	mapping, err := projectSourceMappings(maps)
	if err != nil {
		return err
	}
	restore, err := projectlock.PlanRestore(current, root, fileLock, mapping)
	if err != nil {
		return err
	}
	if action == "apply" {
		return applyProject(ctx, home, restore)
	}
	if jsonPreview {
		return printJSON(os.Stdout, restore.Preview)
	}
	printProjectPreview(restore.Preview)
	return nil
}

func readProjectLock(path string) (projectlock.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return projectlock.File{}, err
	}
	if !info.Mode().IsRegular() {
		return projectlock.File{}, errors.New("the project lock is not a regular file")
	}
	input, err := os.Open(path)
	if err != nil {
		return projectlock.File{}, err
	}
	defer func() { _ = input.Close() }()
	data, err := io.ReadAll(io.LimitReader(input, projectlock.MaxSize+1))
	if err != nil {
		return projectlock.File{}, err
	}
	return projectlock.Decode(data)
}

func writeProjectLock(state projectlock.State, root, path string) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("the lock output is not a regular file")
		}
		if _, err := readProjectLock(path); err != nil {
			return fmt.Errorf("cannot replace the existing lock: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	locked, err := projectlock.Capture(state, root, nil)
	if err != nil {
		return err
	}
	data, err := locked.Encode()
	if err != nil {
		return err
	}
	if err := store.WriteFile(path, data); err != nil {
		return err
	}
	line(os.Stdout, "Wrote project lock %s", path)
	return nil
}

func projectSourceMappings(mappings []string) (map[string]string, error) {
	found := map[string]string{}
	for _, mapping := range mappings {
		label, dir, ok := strings.Cut(mapping, "=")
		if !ok || label == "" || dir == "" || found[label] != "" {
			return nil, errors.New("give one --map <source>=<directory> for each local source")
		}
		found[label] = dir
	}
	return found, nil
}

func printProjectPreview(preview projectlock.Preview) {
	for _, change := range preview.Changes {
		line(os.Stdout, "Change  %s", change)
	}
	for _, conflict := range preview.Conflicts {
		line(os.Stdout, "Conflict  %s", conflict)
	}
	for _, destination := range preview.Destinations {
		line(os.Stdout, "Fetch  %s  %s", destination.Transport, destination.Address)
	}
	for _, change := range preview.Grants {
		if change.BeforeUnrepresentable {
			line(os.Stdout, "Grant %s has an existing path outside the portable format", change.Package)
		}
		line(os.Stdout, "Grant %s  Before %s  After %s", change.Package, projectGrantText(change.Before), projectGrantText(change.After))
	}
	printProjectRoles(preview.Roles)
}

func printProjectRoles(roles []projectlock.RoleChange) {
	for _, role := range roles {
		line(os.Stdout, "Directory %s  Role %s", role.Directory, role.Role)
		if role.Pending {
			line(os.Stdout, "  Review effective access after staging the pinned sources.")
		}
		if role.Write != "" {
			line(os.Stdout, "  Write %s", role.Write)
		}
		for _, name := range role.Enable {
			line(os.Stdout, "  Enable %s", name)
		}
		for _, name := range role.Disable {
			line(os.Stdout, "  Disable %s", name)
		}
		for _, name := range role.Confine {
			line(os.Stdout, "  Confine %s", name)
		}
		for _, name := range role.Unconfine {
			line(os.Stdout, "  Remove confinement for %s", name)
		}
	}
}

func projectGrantText(grant *projectlock.Grant) string {
	if grant == nil {
		return "(none)"
	}
	return (config.Grant{Git: grant.Git, Read: grant.Read, Write: grant.Write, Programs: grant.Programs,
		Network: config.Network{All: grant.AllNetwork, Origins: grant.Network},
		Decide:  grant.Decide, HereDocuments: grant.HereDocuments}).Flags()
}

func applyProject(ctx context.Context, home store.Store, restore *projectlock.Restore) (err error) {
	defer func() { err = errors.Join(err, restore.Close()) }()
	printProjectPreview(restore.Preview)
	if len(restore.Conflicts) != 0 {
		return errors.New("resolve the project preview conflicts before applying")
	}
	if err := requireTerminal(); err != nil {
		return err
	}
	started := time.Now()
	if len(restore.Destinations) != 0 {
		if err := confirm(ctx, "Type yes to fetch from the listed destinations: "); err != nil {
			if errors.Is(err, errNotApproved) {
				home.RecordActivity(store.SourceApproval, store.ActivityDeclined, started)
			}
			return err
		}
	}
	snapshots, err := restore.Stage(reading(ctx))
	if err != nil {
		return err
	}
	for _, snapshot := range snapshots {
		show(os.Stdout, func(output *manage.Lines) { manage.Describe(output, snapshot) })
	}
	if len(snapshots) > 0 {
		printProjectRoles(restore.Roles)
	}
	if err := confirm(ctx, "Type yes to approve the exact content and apply the project lock: "); err != nil {
		if len(snapshots) > 0 && errors.Is(err, errNotApproved) {
			home.RecordActivity(store.SourceApproval, store.ActivityDeclined, started)
		}
		return err
	}
	err = restore.Apply(ctx)
	if len(snapshots) > 0 {
		home.RecordActivity(store.SourceApproval, store.ActivityResult(err), started)
	}
	if err == nil {
		line(os.Stdout, "Applied the project lock. The project matches the frozen check.")
	}
	return err
}
