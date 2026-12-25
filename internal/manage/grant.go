package manage

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
)

// CheckedGrant is the grant with its network, if each part of it can be granted. beech is the home folder of Beech.
func CheckedGrant(grant config.Grant, network []string, beech string) (_ config.Grant, err error) {
	if len(network) > 0 {
		if grant.Network, err = config.ParseNetwork(network); err != nil {
			return grant, err
		}
	}
	for _, origin := range grant.Network.Origins {
		if _, err := config.ParseOrigin(origin); err != nil {
			return grant, err
		}
	}
	for _, path := range slices.Concat(grant.Read, grant.Write) {
		if err := config.CheckGrantPath(path); err != nil {
			return grant, err
		}
		if err := sandbox.CheckPath(path, beech); err != nil {
			return grant, fmt.Errorf("%q cannot be granted: %w", path, err)
		}
	}
	return grant, nil
}

// GrantNotes say what each part of a grant lets the package do.
func GrantNotes(grant config.Grant) []string {
	notes := []string{"In the sandbox, the programs of the package also get:"}
	add := func(given bool, format string, args ...any) {
		if given {
			notes = append(notes, "  "+fmt.Sprintf(format, args...))
		}
	}
	add(grant.Git, "read the Git data of the project, with what its history and its settings hold")
	add(len(grant.Read) > 0, "read %s", strings.Join(grant.Read, ", "))
	add(len(grant.Write) > 0, "read and change %s", strings.Join(grant.Write, ", "))
	add(len(grant.Programs) > 0, "read the folders of the programs %s", strings.Join(grant.Programs, ", "))
	add(grant.Network.All, "the network: they can send away everything that they can read")
	add(len(grant.Network.Origins) > 0, "the network, only to %s: they can send these everything that they can read",
		strings.Join(grant.Network.Origins, ", "))
	// reason: no rule of sandbox-exec closes KERN_PROCARGS2, also not one that denies every sysctl and that call
	add(runtime.GOOS == "darwin" && (grant.Network.All || len(grant.Network.Origins) > 0), "on macOS, that includes "+
		"the environment and the command line of your other programs, which can hold passwords and keys")
	add(grant.Decide, "answer \"allow\" and change the input and the results of tools, so they can run any command "+
		"through the client")
	add(grant.HereDocuments, "write here-documents in /tmp on macOS: they can then read and change the "+
		"here-documents that shells outside the sandbox keep there, and so what those shells run")
	if len(notes) == 1 {
		return []string{"This grant gives nothing beyond what is always open."}
	}
	return notes
}

// IsInstalled refuses another spelling of a package, which some file systems would take for its data folder.
func IsInstalled(home store.Store, ref config.Ref) (bool, error) {
	sources, err := home.Sources()
	if err != nil {
		return false, err
	}
	for market, source := range sources {
		if !strings.EqualFold(market, ref.Marketplace) {
			continue
		}
		snapshot, err := home.Snapshot(market, source)
		if err != nil {
			return false, err
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			if !strings.EqualFold(pkg.Name, ref.Package) {
				continue
			}
			if pkg.Name != ref.Package || market != ref.Marketplace {
				return false, fmt.Errorf("%q is written %s@%s", ref.PackageRef(), pkg.Name, market)
			}
			return true, nil
		}
	}
	return false, nil
}

// SetGrant replaces what is approved for a package, so that a person sees all of it at once.
func (m Manager) SetGrant(ctx context.Context, key string, grant config.Grant, network []string) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		ref, err := config.ParseRef(key)
		if err != nil || ref.Own() || ref.Kind != "" {
			return Edit{}, fmt.Errorf("%q is not <package>@<marketplace>", key)
		}
		if installed, err := IsInstalled(m.Home, ref); err != nil {
			return Edit{}, err
		} else if !installed {
			return Edit{}, fmt.Errorf("no package %q is installed", key)
		}
		source, err := m.Home.Source(ref.Marketplace)
		if err != nil {
			return Edit{}, err
		}
		wanted := grant
		wanted.Source = source.Address
		if wanted, err = CheckedGrant(wanted, network, m.Home.Dir()); err != nil {
			return Edit{}, err
		}
		result := Edit{Title: "grant " + key, New: wanted, Notes: GrantNotes(wanted)}
		if old, ok := settings.Grants[key]; ok {
			result.Old = old
		}
		if settings.Grants == nil {
			settings.Grants = map[string]config.Grant{}
		}
		settings.Grants[key] = wanted
		return result, nil
	})
}

// RemoveGrant takes back what a package got.
func (m Manager) RemoveGrant(ctx context.Context, key string) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		old, ok := settings.Grants[key]
		if !ok {
			return Edit{}, fmt.Errorf("%q has no grant: \"beech grant list\" shows them", key)
		}
		delete(settings.Grants, key)
		return Edit{Title: "grant " + key, Old: old}, nil
	})
}
