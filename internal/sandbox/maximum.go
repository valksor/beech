package sandbox

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
)

// Above is what the approved grant of a package has beyond the largest one that the host of the session accepts. It is
// empty without such a limit. project is the folder of "./".
func Above(pkg catalog.Package, project string) config.Grant {
	if pkg.Maximum == nil {
		return config.Grant{}
	}
	granted, most := pkg.Grant, *pkg.Maximum
	above := config.Grant{
		Git:           granted.Git && !most.Git,
		Decide:        granted.Decide && !most.Decide,
		HereDocuments: granted.HereDocuments && !most.HereDocuments,
	}
	writable := leading(most.Write, project)
	above.Write = beyond(granted.Write, writable, project)
	// reason: what a program can write, it can also read
	above.Read = beyond(granted.Read, slices.Concat(leading(most.Read, project), writable), project)
	for _, program := range granted.Programs {
		if !slices.Contains(most.Programs, program) {
			above.Programs = append(above.Programs, program)
		}
	}
	above.Network = beyondNetwork(granted.Network, most.Network)
	return above
}

// beyondNetwork is the network that granted has and most does not. "all" fits only "all".
func beyondNetwork(granted, most config.Network) config.Network {
	switch {
	case most.All:
		return config.Network{}
	case granted.All:
		return config.Network{All: true}
	}
	accepted := map[config.Origin]bool{}
	for _, text := range most.Origins {
		if origin, err := config.ParseOrigin(text); err == nil { // reason: one that cannot be read accepts nothing
			accepted[origin] = true
		}
	}
	var above config.Network
	for _, text := range granted.Origins {
		if origin, err := config.ParseOrigin(text); err != nil || !accepted[origin] {
			above.Origins = append(above.Origins, text)
		}
	}
	return above
}

// reach is where a written path leads, also one that is not there yet. ok is false when that cannot be told.
func reach(written, project string) (followed, bool) {
	full, err := expand(written, project)
	if err != nil {
		return followed{}, false
	}
	found, err := follow(full)
	switch {
	case err == nil:
		return found, true
	// reason: ".." behind a part that is not there can lead anywhere once it is
	case !missing(err) || slices.Contains(found.left, ".."):
		return followed{}, false
	}
	found.path = filepath.Join(append([]string{found.path}, found.left...)...)
	return found, true
}

// leading are where the paths of a maximum lead. A link that an agent can make in the project must not widen it.
func leading(paths []string, project string) []string {
	var result []string
	for _, written := range paths {
		found, ok := reach(written, project)
		if !ok || project != "" && !catalog.Contains(project, found.path) &&
			slices.ContainsFunc(found.links, func(link string) bool { return catalog.Contains(project, link) }) {
			continue
		}
		result = append(result, found.path)
	}
	return result
}

// beyond are the paths that lead out of each folder of within.
func beyond(paths, within []string, project string) []string {
	var result []string
	for _, written := range paths {
		found, ok := reach(written, project)
		inside := func(folder string) bool {
			// The text counts for a path that is not there, and the files for one in another letter case.
			return found.path == folder || strings.HasPrefix(found.path, folder+string(filepath.Separator)) ||
				catalog.Contains(folder, found.path)
		}
		if !ok || !slices.ContainsFunc(within, inside) {
			result = append(result, written)
		}
	}
	return result
}
