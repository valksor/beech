package main

import (
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/store"
)

// uiRule is a rule, and the hooks that it turns on as "beech rule list" shows them.
type uiRule struct {
	config.Rule
	HookLines []string `json:"hook_lines,omitzero"`
}

// uiProject is an entry, and what waits for an approval of a "pinned" one.
type uiProject struct {
	config.Project
	Waiting  []string `json:"waiting,omitzero"`
	Problems []string `json:"problems,omitzero"`
}

// uiGrant is a grant, and whether it counts.
type uiGrant struct {
	config.Grant
	OtherSource bool `json:"other_source,omitzero"`
}

// readChoices adds the rules, the projects and the grants of config.json.
func (s *uiState) readChoices(settings config.Config, sources map[string]store.Source) {
	view := installedView()
	for _, rule := range settings.Rules {
		entry := uiRule{Rule: rule}
		for _, text := range hookLines(view, rule) {
			entry.HookLines = append(entry.HookLines, strings.TrimSpace(text))
		}
		s.Rules = append(s.Rules, entry)
	}
	for _, p := range settings.Projects {
		entry := uiProject{Project: p}
		if project, err := loadProject(settings, p.Directory); err != nil {
			entry.Problems = []string{err.Error()}
		} else {
			entry.Problems = project.Problems
			if p.Hooks == config.HooksPinned {
				entry.Waiting = projecthooks.Differences(p.Pinned, manage.Supported(project))
			}
		}
		s.Projects = append(s.Projects, entry)
	}
	for key, grant := range settings.Grants {
		s.Grants[key] = uiGrant{Grant: grant, OtherSource: forOtherSource(sources, key, grant)}
	}
}
