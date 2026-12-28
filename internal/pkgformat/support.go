package pkgformat

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Since has what Beech learned to run after its first releases, with the support level that brought it: "event <name>"
// and "type <name>" of a hook, and what else decides if something runs. What is not here has level 0. Each addition
// takes the next level, so that nobody gets something that they approved as "not supported". Only tests change it.
//
// Handlers looks at the hooks, and Approve at the servers of bundles, the options and the language servers. Whatever
// else Beech learns to run needs a key and a check of its own: a kind or a form of an MCP server, a shell of a hook, or a place where the parser did not find
// hooks before.
var Since = map[string]int{
	replacing:     1,
	"event Setup": 2, "event InstructionsLoaded": 2, "event PermissionDenied": 2, "event Interrupt": 2,
	"event PostToolBatch": 2, "event TaskCreated": 2, "event TaskCompleted": 2, "event TeammateIdle": 2,
	"event ConfigChange": 2, "event PreModelSwitch": 2, "event Elicitation": 2, "event ElicitationResult": 2,
	"type " + typeHTTP: 3,
	"type " + typeTool: 4,
	itemHooks:          5,
	bundles:            6,
	multiple:           7,
	languages:          8,
}

// replacing is the rule that hooks of the marketplace entry replace those of the package.
const replacing = "entry hooks replace"

// multiple is a userConfig option with several values. What needs one was off before.
const multiple = "several values of an option"

// languages are the language servers.
const languages = "language servers"

// Support is the level of all that this Beech can run.
func Support() int { return slices.Max(append(slices.Collect(maps.Values(Since)), 0)) }

// Approval says what a person saw when they approved a package.
type Approval struct {
	// Support is the level of the Beech that showed it.
	Support int
	// Market is the marketplace to approve again.
	Market string
}

// Approve gives each package of the marketplace the level of its approval.
func (m Marketplace) Approve(support int) {
	for i := range m.Packages {
		m.Packages[i].Approval = Approval{support, m.Name}
		for c := range m.Packages[i].Components {
			component := &m.Packages[i].Components[c]
			switch component.Kind {
			case KindServer:
				component.Waits = support < Since[bundles] && strings.HasPrefix(component.File, BundlesFolder+"/")
			case KindOption:
				component.Waits = support < Since[multiple] && hasSeveral(component.Declaration)
			case KindLanguage:
				component.Waits = support < Since[languages]
			}
		}
	}
}

// Only is the package with one of its components, to read that one as Handlers does.
func (p Package) Only(component Component) Package {
	return Package{Name: p.Name, Layout: p.Layout, Approval: p.Approval, Components: []Component{component}}
}

// SameDeclaration reports whether both are the same declaration in the same place.
func (c Component) SameDeclaration(other Component) bool {
	return c.Kind == other.Kind && c.Name == other.Name && c.File == other.File &&
		bytes.Equal(c.Declaration, other.Declaration)
}

// replaced turns a hook off that the marketplace entry replaces. Before that rule both ran, so the hook stays on until a
// person approves its loss.
func (h Handler) replaced(approval Approval) Handler {
	switch {
	case h.Unsupported != "":
	case approval.Support < Since[replacing]:
		h.Waits = true
	default:
		h.Unsupported = "the marketplace entry has hooks of the same event, which replace it"
	}
	return h
}

// waits turns a handler off that this Beech can run, and that was not supported when a person approved it.
func (h Handler) waits(approval Approval) Handler {
	level := max(Since["event "+h.Event], Since["type "+h.Type])
	if h.Item != "" {
		level = max(level, Since[itemHooks])
	}
	if h.Unsupported == "" && level > approval.Support {
		h.Waits = true
		h.Unsupported = fmt.Sprintf("it was not supported when you approved it: run \"beech source update %s\"",
			approval.Market)
	}
	return h
}
