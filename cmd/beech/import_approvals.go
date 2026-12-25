package main

import (
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/transfer"
)

// keepApprovals keeps of the approvals of the file those of a hook that the project here has now, and those that this
// computer has approved before. Each pin that stays is one of this computer, so no text of the file is shown or kept:
// a file could name another command than the one that it approves.
func (in *imported) keepApprovals() {
	for i, project := range in.file.Projects {
		if project.Pinned == nil {
			continue
		}
		directory := transfer.Local(project.Directory)
		holds := func(approval *config.Approval, pin projecthooks.Pin) bool {
			return projecthooks.Approved(approval, projecthooks.Hook{Pin: pin})
		}
		kept := &config.Approval{}
		at := slices.IndexFunc(in.settings.Projects, func(p config.Project) bool {
			return p.Directory == directory || scope.SameDir(p.Directory, directory)
		})
		if at >= 0 && in.settings.Projects[at].Pinned != nil {
			for _, pin := range in.settings.Projects[at].Pinned.Hooks {
				if holds(project.Pinned, pin) {
					kept.Hooks = append(kept.Hooks, pin)
				}
			}
		}
		here, err := loadProject(in.settings, directory)
		if err != nil {
			in.left = append(in.left, fmt.Sprintf("The hooks of %s cannot be read: %v", project.Directory, err))
		}
		for _, hook := range manage.Supported(here) {
			if projecthooks.Approved(project.Pinned, hook) && !projecthooks.Approved(kept, hook) {
				kept.Hooks = append(kept.Hooks, hook.Pin)
			}
		}
		dropped := 0
		for _, pin := range project.Pinned.Hooks {
			if !holds(kept, pin) {
				dropped++
			}
		}
		if dropped > 0 {
			in.left = append(in.left, fmt.Sprintf("Left out: approvals of hooks of %s: %d. The project has no such hook "+
				"now. To approve what it has: beech project approve %s", project.Directory, dropped,
				catalog.ShellWord(directory)))
		}
		in.file.Projects[i].Pinned = kept
	}
}
