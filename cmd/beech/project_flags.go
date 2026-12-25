package main

import (
	"flag"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
)

// mirrorFlag is "--mirror-home", which can stand alone or with names behind "=".
type mirrorFlag struct{ home *config.Mirror }

func (f *mirrorFlag) String() string   { return "" }
func (f *mirrorFlag) IsBoolFlag() bool { return true }

func (f *mirrorFlag) Set(value string) error {
	f.home = &config.Mirror{}
	// The flag package gives "true" for a flag that stands alone.
	if value != "true" {
		f.home.Link = strings.Split(value, ",")
	}
	return nil
}

// mirrorRules reads each "--mirror-home <package>[=<name>,<name>]" of a rule.
func mirrorRules(values []string) map[string]config.Mirror {
	if len(values) == 0 {
		return nil
	}
	result := map[string]config.Mirror{}
	for _, value := range values {
		key, names, given := strings.Cut(value, "=")
		var home config.Mirror
		if given {
			home.Link = strings.Split(names, ",")
		}
		result[key] = home
	}
	return result
}

// projectChoice is what "beech project set" takes beside the directory.
type projectChoice struct {
	manage.ProjectChoice
	mirror mirrorFlag
}

func (c *projectChoice) register(flags *flag.FlagSet) {
	flags.StringVar(&c.Hooks, "hooks", "", "")
	flags.Var(&c.mirror, "mirror-home", "")
	flags.BoolVar(&c.Sandbox, "sandbox", false, "")
	grantFlags(flags, &c.Grant, &c.Network)
}
