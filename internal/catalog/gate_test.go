package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
)

func TestInterpreter(t *testing.T) {
	for first, want := range map[string]string{
		"#!/bin/sh":                          "/bin/sh",
		"#!/usr/bin/env node":                "node",
		"#!/usr/bin/env -S bun run":          "bun",
		"#! /usr/bin/env A=1 python3 -u":     "python3",
		"#!/usr/bin/env":                     "",
		"#!":                                 "",
		"# node":                             "",
		"#!" + strings.Repeat(" ", 600) + "": "",
	} {
		file := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(file, []byte(first+"\nrest\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Interpreter(file); got != want || err != nil {
			t.Errorf("%q: %q %v, want %q", first, got, err, want)
		}
	}
}

// A declared program is in config.json, so an update of a source loses it only with its package.
func TestASnapshotHasAProgramWithItsPackage(t *testing.T) {
	market := pkgformat.Marketplace{Name: "m", Packages: []pkgformat.Package{{Name: "a"}}}
	ref := config.Ref{Package: "a", Marketplace: "m", Kind: config.KindProgram, Name: "p"}
	gone := ref
	gone.Package = "b"
	if offers := Offers(market); !Has(market.Packages[0], ref) || !offers(ref) || offers(gone) {
		t.Errorf("has %v, offers %v, offers the gone one %v", Has(market.Packages[0], ref), offers(ref), offers(gone))
	}
}
