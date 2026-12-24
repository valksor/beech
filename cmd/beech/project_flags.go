package main

import (
	"errors"
	"flag"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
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

// mirrorNote says what a mirrored home holds, for a person who turns it on.
func mirrorNote(owner string, home config.Mirror) string {
	note := "Mirrored home: " + owner + " get as HOME a folder that links your home folder. Of \".claude\" it has " +
		"the folder of Beech"
	if len(home.Link) > 0 {
		names := slices.Clone(home.Link)
		slices.Sort(names)
		note += " and your " + strings.Join(names, ", ") + ", which they can change"
	}
	return note + ". It confines nothing."
}

// projectChoice is what "beech project set" takes beside the directory.
type projectChoice struct {
	hooks   string
	mirror  mirrorFlag
	sandbox bool
	grant   config.Grant
	network []string
}

func (c *projectChoice) register(flags *flag.FlagSet) {
	flags.StringVar(&c.hooks, "hooks", "", "")
	flags.Var(&c.mirror, "mirror-home", "")
	flags.BoolVar(&c.sandbox, "sandbox", false, "")
	grantFlags(flags, &c.grant, &c.network)
}

// entry is the entry of the directory, without the approval of "pinned".
func (c *projectChoice) entry(directory, beech string) (config.Project, error) {
	result := config.Project{Directory: directory, Hooks: c.hooks, Home: c.mirror.home, Sandbox: c.sandbox}
	granted := grantText(c.grant) != "nothing" || len(c.network) > 0
	if !granted {
		return result, nil
	}
	if !c.sandbox {
		return config.Project{}, errors.New("a grant is for the hooks in the sandbox: give --sandbox too")
	}
	grant, err := checkedGrant(c.grant, c.network, beech)
	result.Grant = &grant
	return result, err
}
