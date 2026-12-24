package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/transfer"
)

// runExport needs no terminal, because it shows nothing secret.
func runExport(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	values, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(values) > 1 {
		return fmt.Errorf("export takes one file, not %d\n%s", len(values), usage)
	}
	file, notes, err := exported()
	if err != nil {
		return err
	}
	data, err := file.Encode()
	if err != nil {
		return err
	}
	// On standard error, so that standard output is the file alone.
	for _, note := range notes {
		line(os.Stderr, "%s", note)
	}
	if len(file.OwnServers) > 0 {
		line(os.Stderr, "Beech cannot recognize each secret in the arguments and the address of a server: "+
			"read \"own_servers\" before you give the file to another person.")
	}
	if len(values) == 0 {
		if _, err := fmt.Fprintln(os.Stdout, escapeLines(strings.TrimSuffix(string(data), "\n"))); err != nil {
			return fmt.Errorf("print the file: %w", err)
		}
		return nil
	}
	return writeExport(ctx, values[0], data)
}

func exported() (transfer.File, []string, error) {
	var none transfer.File
	home, err := store.Open()
	if err != nil {
		return none, nil, err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return none, nil, err
	}
	sources, err := home.Sources()
	if err != nil {
		return none, nil, err
	}
	snapshots := map[string]store.Snapshot{}
	for name, source := range sources {
		if snapshots[name], err = home.Snapshot(name, source); err != nil {
			return none, nil, fmt.Errorf("the marketplace %s: %w", name, err)
		}
	}
	file, notes := transfer.From(settings, sources, snapshots)
	return file, notes, nil
}

func writeExport(ctx context.Context, name string, data []byte) error {
	switch info, err := os.Lstat(name); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("find %s: %w", name, err)
	case info.IsDir():
		return fmt.Errorf("%s is a folder", name)
	default:
		if err := requireTerminal(); err != nil {
			return fmt.Errorf("%s exists, and is replaced only after a question: %w", name, err)
		}
		if err := confirm(ctx, escape(fmt.Sprintf("Type yes to replace %s: ", name))); err != nil {
			return err
		}
	}
	if err := store.WriteFile(name, data); err != nil {
		return err
	}
	line(os.Stderr, "Wrote %s. It has no secrets and no logins.", name)
	return nil
}
