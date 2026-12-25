package catalog

import (
	"slices"

	"github.com/valksor/beech/internal/config"
)

// MirrorHome is the mirrored home that the matching rules give the programs of a package. A later rule wins.
func (v View) MirrorHome(key string) (result config.Mirror, on bool) {
	for _, rule := range v.rules {
		if found, ok := rule.Home[key]; ok {
			result, on = found, true
		}
	}
	return result, on
}

// ProjectPackage stands for the hooks of the project itself in place of a package, so that the sandbox acts on them as
// on one. Its grant is that of the entry of the project.
func (v View) ProjectPackage() Package {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(v.Home)
	entry, _ := settings.Project(v.Directory, v.MainDirectory)
	result := Package{Key: config.ProjectKey, SessionID: v.Session.ID, Confined: entry.Sandbox}
	if entry.Grant != nil {
		result.Grant = *entry.Grant
		result.Grant.Programs = slices.Clone(entry.Grant.Programs)
	}
	return v.Confine(result)
}
