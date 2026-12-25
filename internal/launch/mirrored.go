package launch

import (
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/mirror"
)

// mirrored is the mirrored home that a program is to get.
type mirrored struct {
	beech string
	home  mirror.Home
}

// mirrorHome notes the mirrored home of a package or of the hooks of a project. makeFolders builds it, because it
// links what is in the Claude-shaped folder.
func (c *Command) mirrorHome(view catalog.View, pkg catalog.Package, paths Paths, client []string) {
	if pkg.Key == "" {
		return
	}
	spec, on := view.MirrorHome(pkg.Key)
	owner := "package " + pkg.Key
	if pkg.Key == config.ProjectKey {
		// reason: the view has reported a broken file, and the last valid copy applies here too
		settings, _ := config.Load(view.Home)
		entry, _ := settings.Project(view.Directory, view.MainDirectory)
		if on = entry.Home != nil; on {
			spec = *entry.Home
		}
		owner = "project " + view.Directory
	}
	if !on {
		return
	}
	if c.limits != nil {
		c.Warnings = append(c.Warnings, "the sandbox has its own home, so there is no mirrored home for "+owner)
		return
	}
	for _, entry := range client {
		if name, value, _ := cutEntry(entry); name == "HOME" {
			c.mirrored = &mirrored{view.Home, mirror.Home{Owner: owner, Real: value, Claude: paths.Config, Link: spec.Link}}
			return
		}
	}
}

// useMirror builds the mirrored home and makes it HOME. Without it, HOME stays the real one.
func (c *Command) useMirror() {
	if c.mirrored == nil {
		return
	}
	path, reports, err := c.mirrored.home.Make(c.mirrored.beech)
	if err != nil {
		c.Warnings = append(c.Warnings, "cannot make the mirrored home, so HOME is the real one: "+err.Error())
		return
	}
	c.Warnings = append(c.Warnings, reports...)
	// Only the HOME of the client: one that a server declares stays.
	if i := slices.Index(c.Env, "HOME="+c.mirrored.home.Real); i >= 0 {
		c.Env = slices.Clone(c.Env)
		c.Env[i] = "HOME=" + path
	}
}
